package auth

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	forgefake "github.com/ringmaster217/fctl/pkg/forge/fake"
	"github.com/ringmaster217/fctl/pkg/harness"
	"github.com/ringmaster217/fctl/pkg/llm"
	"github.com/ringmaster217/fctl/pkg/resolve"
	"github.com/ringmaster217/fctl/pkg/secrets"
	"github.com/ringmaster217/fctl/pkg/workspace"
)

var (
	ctx    = context.Background()
	now    = time.Date(2027, 6, 1, 12, 0, 0, 0, time.UTC)
	claude = harness.Builtin.DescribeOrDefault(harness.ClaudeCode)
	// other stands for a second harness, whose tokens have no known lifetime.
	other = harness.Descriptor{Type: "other", Name: "Other", APIName: "Other API", TokenSecret: "fctl.other-token", TokenEnv: "OTHER_TOKEN",
		LoginSteps: [2]string{"", "`fctl auth login --harness other`"}, Reserved: func(n string) bool { return strings.HasPrefix(n, "OTHER_") }}
)

// one is a request for one Claude Code token.
func one(tok Token, secretNames ...string) Request {
	return Request{Harnesses: []HarnessCheck{{Harness: claude, Token: tok, Secrets: secretNames}}, Secrets: secretNames}
}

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
			Model: func(context.Context, harness.Descriptor, string) (llm.Completer, error) {
				return closingModel{model{err: err, calls: &calls}, &closed}, nil
			}}
		p.Run(ctx, one(Token{Value: "t", Source: "s"}))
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

func TestHarnessToken(t *testing.T) {
	fp := store(t, now, secrets.ClaudeCodeToken, "stored-tok", "MY_TOKEN", "secret-tok")
	tok, err := HarnessToken(claude, resolve.HarnessAuth{}, fp, noenv)
	if err != nil || tok.Value != "stored-tok" || !strings.HasPrefix(tok.Source, "fctl auth login") || !tok.StoredAt.Equal(now) {
		t.Fatalf("stored: %+v %v", tok, err)
	}
	tok, err = HarnessToken(claude, resolve.HarnessAuth{Source: "environment"}, fp, func(k string) string {
		if k == claude.TokenEnv {
			return "env-tok"
		}
		return ""
	})
	if err != nil || tok.Value != "env-tok" || tok.Source != "$CLAUDE_CODE_OAUTH_TOKEN" {
		t.Fatalf("env: %+v %v", tok, err)
	}
	tok, err = HarnessToken(claude, resolve.HarnessAuth{Source: "secret", SecretName: "MY_TOKEN"}, fp, noenv)
	if err != nil || tok.Value != "secret-tok" || !strings.HasPrefix(tok.Source, "secret MY_TOKEN") {
		t.Fatalf("secret: %+v %v", tok, err)
	}
	empty := store(t, now)
	for _, a := range []resolve.HarnessAuth{{}, {Source: "environment"}, {Source: "secret", SecretName: "NOPE"}, {Source: "secret"}} {
		if _, err := HarnessToken(claude, a, empty, noenv); !errors.Is(err, ErrNoToken) {
			t.Errorf("%+v: %v", a, err)
		}
	}
	if _, err := HarnessToken(claude, resolve.HarnessAuth{Source: "vault"}, empty, noenv); err == nil {
		t.Error("unknown source accepted")
	}

	// Each harness reads only its own token.
	for _, a := range []resolve.HarnessAuth{{}, {Source: "environment"}} {
		_, err := HarnessToken(other, a, fp, func(k string) string {
			if k == claude.TokenEnv {
				return "env-tok"
			}
			return ""
		})
		if !errors.Is(err, ErrNoToken) {
			t.Errorf("%+v: another harness's token was used: %v", a, err)
		}
	}
	_, err = HarnessToken(other, resolve.HarnessAuth{}, empty, noenv)
	if want := "no token: no Other token is stored; run `fctl auth login --harness other`"; err == nil || err.Error() != want {
		t.Errorf("got %v, want %s", err, want)
	}
}

func TestExpiry(t *testing.T) {
	for _, c := range []struct {
		stored time.Time
		state  string
	}{
		{time.Time{}, ExpiryUnknown},
		{now.AddDate(0, -1, 0), ExpiryOK},
		{now.Add(-claude.TokenLifetime + 10*24*time.Hour), ExpirySoon},
		{now.Add(-claude.TokenLifetime - time.Hour), ExpiryPast},
	} {
		if s, _ := (Token{StoredAt: c.stored, Lifetime: claude.TokenLifetime}).ExpiryState(now); s != c.state {
			t.Errorf("stored %v: %s, want %s", c.stored, s, c.state)
		}
	}
	if s, _ := (Token{StoredAt: now.AddDate(-5, 0, 0)}).ExpiryState(now); s != ExpiryUnknown {
		t.Errorf("no known lifetime: %s", s)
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
		Model:   func(context.Context, harness.Descriptor, string) (llm.Completer, error) { return m, nil },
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
	req := one(Token{Value: "t", Source: "s", StoredAt: now.AddDate(0, -2, 0), Lifetime: claude.TokenLifetime}, "API_KEY")
	req.GitHub, req.Repos, req.Push = true, []workspace.Repo{{Owner: "acme", Name: "widget"}}, true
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
	// base is rebuilt for each case: its cases change the token in place.
	base := func() Request {
		req := one(Token{Value: "t", Source: "s", Lifetime: claude.TokenLifetime})
		req.GitHub, req.Repos = true, []workspace.Repo{{Owner: "acme", Name: "widget"}}
		return req
	}
	secretsReq := func(names ...string) Request {
		req := base()
		req.Harnesses[0].Secrets, req.Secrets = names, names
		return req
	}

	// Missing token.
	r := preflight(t, model{calls: &calls}, fp).Run(ctx, Request{Harnesses: []HarnessCheck{{Harness: claude, Err: errors.New("no token stored")}}})
	if c := find(r, "Claude Code token"); c.OK || !strings.Contains(c.Detail, "no token stored") || r.Err() == nil {
		t.Fatalf("%+v", c)
	}
	// Expired token: no call made.
	req := base()
	req.Harnesses[0].Token.StoredAt = now.Add(-claude.TokenLifetime - 48*time.Hour)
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
		r = preflight(t, model{err: err, calls: &calls}, fp).Run(ctx, base())
		if c := find(r, "Claude Code token"); c.OK || !strings.Contains(c.Detail, want) {
			t.Errorf("%v: %+v", err, c)
		}
	}
	// Expiry warning.
	req = base()
	req.Harnesses[0].Token.StoredAt = now.Add(-claude.TokenLifetime + 5*24*time.Hour)
	r = preflight(t, model{calls: &calls}, fp).Run(ctx, req)
	if c := find(r, "Claude Code token"); !c.OK || !c.Warning || !strings.Contains(c.Detail, "expires in 5 days") || r.Err() != nil {
		t.Fatalf("%+v", c)
	}
	// No push permission.
	req = base()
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
	req = base()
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
	req = secretsReq("API_KEY", "OTHER")
	r = preflight(t, model{calls: &calls}, fp).Run(ctx, req)
	if c := find(r, "secrets"); c.OK || !strings.Contains(c.Detail, "API_KEY, OTHER") {
		t.Fatalf("%+v", c)
	}
	if err := r.Err(); err == nil || !strings.Contains(err.Error(), "secrets: no value") {
		t.Fatal(err)
	}
	// Reserved names fail before values are looked up.
	req = secretsReq("API_KEY", "ANTHROPIC_API_KEY", "CLAUDE_CONFIG_DIR")
	r = preflight(t, model{calls: &calls}, fp).Run(ctx, req)
	if c := find(r, "secrets"); c.OK || !strings.Contains(c.Detail, "ANTHROPIC_API_KEY, CLAUDE_CONFIG_DIR would override") {
		t.Fatalf("%+v", c)
	}
}

func TestPreflightTwoHarnesses(t *testing.T) {
	var called []string
	calls := 0
	p := preflight(t, model{calls: &calls}, store(t, now, "OTHER_KEY", "v", "ANTHROPIC_KEY_2", "v"))
	p.Model = func(_ context.Context, h harness.Descriptor, token string) (llm.Completer, error) {
		called = append(called, h.Type+" "+token)
		if h.Type == "other" {
			return model{err: llm.ErrAuth, calls: &calls}, nil
		}
		return model{calls: &calls}, nil
	}
	// The same value for two harnesses is still two checks, and a harness
	// reserves only the names of its own workers' secrets.
	r := p.Run(ctx, Request{Harnesses: []HarnessCheck{
		{Harness: claude, Token: Token{Value: "t", Source: "s"}, Secrets: []string{"OTHER_KEY"}},
		{Harness: other, Token: Token{Value: "t", Source: "s"}, Worker: "builder", Secrets: []string{"ANTHROPIC_KEY_2"}},
	}, Secrets: []string{"OTHER_KEY", "ANTHROPIC_KEY_2"}})
	if want := "claude-code t,other t"; strings.Join(called, ",") != want {
		t.Fatalf("called %v, want %s", called, want)
	}
	if c := find(r, "Claude Code token"); !c.OK {
		t.Fatalf("%+v", c)
	}
	if c := find(r, "Other token for worker builder"); c.OK || c.Detail != "Other refused the token from s; it may be expired or revoked: run `fctl auth login --harness other`" {
		t.Fatalf("%+v", c)
	}
	if c := find(r, "secrets"); !c.OK {
		t.Fatalf("%+v", c)
	}
}

// TestPreflightDeliveryToken: the GitHub token never enters a sandbox, so it
// cannot be a harness token.
func TestPreflightDeliveryToken(t *testing.T) {
	calls := 0
	p := preflight(t, model{calls: &calls}, store(t, now))
	p.Delivery = "ghp_delivery"
	r := p.Run(ctx, one(Token{Value: "ghp_delivery", Source: "s"}))
	if c := find(r, "Claude Code token"); c.OK || !strings.Contains(c.Detail, "must never reach a sandbox") || strings.Contains(c.Detail, "ghp_delivery") || calls != 0 {
		t.Fatalf("%+v, %d calls", c, calls)
	}
}
