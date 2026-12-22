package auth

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	forgefake "github.com/ringmaster217/fctl/pkg/forge/fake"
	"github.com/ringmaster217/fctl/pkg/llm"
	"github.com/ringmaster217/fctl/pkg/resolve"
	"github.com/ringmaster217/fctl/pkg/secrets"
	"github.com/ringmaster217/fctl/pkg/workspace"
)

var (
	ctx = context.Background()
	now = time.Date(2027, 6, 1, 12, 0, 0, 0, time.UTC)
)

type model struct {
	err   error
	calls *int
}

func (m model) Complete(context.Context, llm.Request) (llm.Response, error) {
	*m.calls++
	return llm.Response{Text: "ok"}, m.err
}

// closingModel counts Close calls, like the container-backed completer.
type closingModel struct {
	model
	closed *int
}

func (m closingModel) Close(context.Context) error { *m.closed++; return nil }

func TestPreflightClosesModel(t *testing.T) {
	calls, closed := 0, 0
	for _, err := range []error{nil, llm.ErrAuth} {
		p := &Preflight{Secrets: store(t, now), Now: func() time.Time { return now },
			Model: func(context.Context, string) (llm.Completer, error) {
				return closingModel{model{err: err, calls: &calls}, &closed}, nil
			}}
		p.Run(ctx, Request{Claude: Token{Value: "t", Source: "s"}})
	}
	if calls != 2 || closed != 2 {
		t.Fatalf("calls %d, closed %d", calls, closed)
	}
}

func store(t *testing.T, at time.Time, kv ...string) secrets.FileProvider {
	t.Helper()
	fp := secrets.FileProvider{Path: filepath.Join(t.TempDir(), "secrets.yaml"), Now: func() time.Time { return at }}
	for i := 0; i < len(kv); i += 2 {
		if err := fp.Set(kv[i], kv[i+1]); err != nil {
			t.Fatal(err)
		}
	}
	return fp
}

func noenv(string) string { return "" }

func TestClaudeToken(t *testing.T) {
	fp := store(t, now, secrets.ClaudeCodeToken, "stored-tok", "MY_TOKEN", "secret-tok")
	tok, err := ClaudeToken(resolve.HarnessAuth{}, fp, noenv)
	if err != nil || tok.Value != "stored-tok" || !strings.HasPrefix(tok.Source, "fctl auth login") || !tok.StoredAt.Equal(now) {
		t.Fatalf("stored: %+v %v", tok, err)
	}
	tok, err = ClaudeToken(resolve.HarnessAuth{Source: "environment"}, fp, func(k string) string {
		if k == ClaudeEnv {
			return "env-tok"
		}
		return ""
	})
	if err != nil || tok.Value != "env-tok" || tok.Source != "$CLAUDE_CODE_OAUTH_TOKEN" {
		t.Fatalf("env: %+v %v", tok, err)
	}
	tok, err = ClaudeToken(resolve.HarnessAuth{Source: "secret", SecretName: "MY_TOKEN"}, fp, noenv)
	if err != nil || tok.Value != "secret-tok" || !strings.HasPrefix(tok.Source, "secret MY_TOKEN") {
		t.Fatalf("secret: %+v %v", tok, err)
	}
	empty := store(t, now)
	for _, a := range []resolve.HarnessAuth{{}, {Source: "environment"}, {Source: "secret", SecretName: "NOPE"}, {Source: "secret"}} {
		if _, err := ClaudeToken(a, empty, noenv); !errors.Is(err, ErrNoToken) {
			t.Errorf("%+v: %v", a, err)
		}
	}
	if _, err := ClaudeToken(resolve.HarnessAuth{Source: "vault"}, empty, noenv); err == nil {
		t.Error("unknown source accepted")
	}
}

func TestExpiry(t *testing.T) {
	for _, c := range []struct {
		stored time.Time
		state  string
	}{
		{time.Time{}, ExpiryUnknown},
		{now.AddDate(0, -1, 0), ExpiryOK},
		{now.Add(-TokenLifetime + 10*24*time.Hour), ExpirySoon},
		{now.Add(-TokenLifetime - time.Hour), ExpiryPast},
	} {
		if s, _ := (Token{StoredAt: c.stored}).ExpiryState(now); s != c.state {
			t.Errorf("stored %v: %s, want %s", c.stored, s, c.state)
		}
	}
}

func preflight(t *testing.T, m model, fp secrets.Provider) *Preflight {
	t.Helper()
	f := forgefake.New(forgefake.Repo("acme", "widget"))
	ro := forgefake.Repo("acme", "readonly")
	ro.Permissions.Push = false
	f.AddRepo(ro)
	return &Preflight{
		Forge:   f,
		Model:   func(context.Context, string) (llm.Completer, error) { return m, nil },
		Secrets: fp,
		Now:     func() time.Time { return now },
	}
}

func find(r Report, name string) Check {
	for _, c := range r {
		if c.Name == name {
			return c
		}
	}
	return Check{Name: "missing " + name}
}

func TestPreflightPasses(t *testing.T) {
	calls := 0
	fp := store(t, now, "API_KEY", "v")
	p := preflight(t, model{calls: &calls}, fp)
	req := Request{Claude: Token{Value: "t", Source: "s", StoredAt: now.AddDate(0, -2, 0)}, GitHub: true,
		Repos: []workspace.Repo{{Owner: "acme", Name: "widget"}}, Push: true, Secrets: []string{"API_KEY"}}
	r := p.Run(ctx, req)
	if err := r.Err(); err != nil {
		t.Fatal(err)
	}
	if c := find(r, "GitHub acme/widget"); c.Detail != "read and push" {
		t.Fatalf("%+v", c)
	}
	// One call per distinct token.
	p.Run(ctx, req)
	if calls != 1 {
		t.Fatalf("%d calls", calls)
	}
}

func TestPreflightFailures(t *testing.T) {
	calls := 0
	fp := store(t, now)
	base := Request{Claude: Token{Value: "t", Source: "s"}, GitHub: true, Repos: []workspace.Repo{{Owner: "acme", Name: "widget"}}}

	// Missing token.
	r := preflight(t, model{calls: &calls}, fp).Run(ctx, Request{ClaudeErr: errors.New("no token stored")})
	if c := find(r, "Claude Code token"); c.OK || !strings.Contains(c.Detail, "no token stored") || r.Err() == nil {
		t.Fatalf("%+v", c)
	}
	// Expired token: no call made.
	req := base
	req.Claude.StoredAt = now.Add(-TokenLifetime - 48*time.Hour)
	before := calls
	r = preflight(t, model{calls: &calls}, fp).Run(ctx, req)
	if c := find(r, "Claude Code token"); c.OK || !strings.Contains(c.Detail, "expired 2 days ago") || calls != before {
		t.Fatalf("%+v", c)
	}
	// Refused and unreachable.
	for err, want := range map[error]string{
		llm.ErrAuth:         "refused the token",
		llm.ErrNetwork:      "network problem, not the token",
		llm.ErrRateLimit:    "rate limited",
		errors.New("weird"): "check call failed",
	} {
		r = preflight(t, model{err: err, calls: &calls}, fp).Run(ctx, base)
		if c := find(r, "Claude Code token"); c.OK || !strings.Contains(c.Detail, want) {
			t.Errorf("%v: %+v", err, c)
		}
	}
	// Expiry warning.
	req = base
	req.Claude.StoredAt = now.Add(-TokenLifetime + 5*24*time.Hour)
	r = preflight(t, model{calls: &calls}, fp).Run(ctx, req)
	if c := find(r, "Claude Code token"); !c.OK || !c.Warning || !strings.Contains(c.Detail, "expires in 5 days") || r.Err() != nil {
		t.Fatalf("%+v", c)
	}
	// No push permission.
	req = base
	req.Repos = []workspace.Repo{{Owner: "acme", Name: "readonly"}, {Owner: "acme", Name: "gone"}}
	req.Push = true
	r = preflight(t, model{calls: &calls}, fp).Run(ctx, req)
	if c := find(r, "GitHub acme/readonly"); c.OK || !strings.Contains(c.Detail, "cannot push") {
		t.Fatalf("%+v", c)
	}
	if c := find(r, "GitHub acme/gone"); c.OK || !strings.Contains(c.Detail, "404") {
		t.Fatalf("%+v", c)
	}
	// Read-only is fine without push.
	req.Push = false
	req.Repos = req.Repos[:1]
	if err := preflight(t, model{calls: &calls}, fp).Run(ctx, req).Err(); err != nil {
		t.Fatal(err)
	}
	// No GitHub token: a warning for read, a failure for push.
	req = base
	req.GitHub = false
	r = preflight(t, model{calls: &calls}, fp).Run(ctx, req)
	if c := find(r, "GitHub token"); !c.OK || !c.Warning {
		t.Fatalf("%+v", c)
	}
	req.Push = true
	if c := find(preflight(t, model{calls: &calls}, fp).Run(ctx, req), "GitHub token"); c.OK {
		t.Fatalf("%+v", c)
	}
	// Missing secret.
	req = base
	req.Secrets = []string{"API_KEY", "OTHER"}
	r = preflight(t, model{calls: &calls}, fp).Run(ctx, req)
	if c := find(r, "secrets"); c.OK || !strings.Contains(c.Detail, "API_KEY, OTHER") {
		t.Fatalf("%+v", c)
	}
	if err := r.Err(); err == nil || !strings.Contains(err.Error(), "secrets: no value") {
		t.Fatal(err)
	}
	// Reserved names fail before values are looked up.
	req.Secrets = []string{"API_KEY", "ANTHROPIC_API_KEY", "CLAUDE_CONFIG_DIR"}
	r = preflight(t, model{calls: &calls}, fp).Run(ctx, req)
	if c := find(r, "secrets"); c.OK || !strings.Contains(c.Detail, "ANTHROPIC_API_KEY, CLAUDE_CONFIG_DIR would override") {
		t.Fatalf("%+v", c)
	}
}
