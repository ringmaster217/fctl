// Package auth finds the tokens a run uses and checks them before the run
// starts: the Claude Code setup-token (chosen by harness.auth), the GitHub
// token, and the worker's secrets. fctl auth check runs the same preflight
// as the first step of every run.
package auth

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/ringmaster217/fctl/pkg/fault"
	"github.com/ringmaster217/fctl/pkg/forge"
	"github.com/ringmaster217/fctl/pkg/harness/claudecode"
	"github.com/ringmaster217/fctl/pkg/llm"
	"github.com/ringmaster217/fctl/pkg/resolve"
	"github.com/ringmaster217/fctl/pkg/secrets"
	"github.com/ringmaster217/fctl/pkg/workspace"
)

// Claude Code setup-tokens last a year; fctl warns in the last 30 days.
const (
	TokenLifetime = 365 * 24 * time.Hour
	WarnWithin    = 30 * 24 * time.Hour
)

// ClaudeEnv is the host variable harness.auth {source: environment} reads.
const ClaudeEnv = "CLAUDE_CODE_OAUTH_TOKEN"

// harness.auth sources.
const (
	AuthStored      = ""            // harness.auth absent: the token from fctl auth login
	AuthEnvironment = "environment" // the host's CLAUDE_CODE_OAUTH_TOKEN
	AuthSecret      = "secret"      // the value of harness.auth.secretName
)

// ErrNoToken is wrapped when the token a run needs is missing.
var ErrNoToken = errors.New("no token")

// Token is a Claude Code token and where it came from.
type Token struct {
	Value    string
	Source   string    // such as "fctl auth login (file ~/.fctl/secrets.yaml)" or "$CLAUDE_CODE_OAUTH_TOKEN"
	StoredAt time.Time // zero when unknown (environment variables)
}

// Expires returns when the token expires, when fctl knows when it was
// stored.
func (t Token) Expires() (time.Time, bool) {
	if t.StoredAt.IsZero() {
		return time.Time{}, false
	}
	return t.StoredAt.Add(TokenLifetime), true
}

// Expiry states.
const (
	ExpiryUnknown = "unknown"
	ExpiryOK      = "ok"
	ExpirySoon    = "soon"
	ExpiryPast    = "expired"
)

// ExpiryState says whether t is near or past its expiry at now, and how
// many days are left (negative when past).
func (t Token) ExpiryState(now time.Time) (state string, days int) {
	exp, ok := t.Expires()
	if !ok {
		return ExpiryUnknown, 0
	}
	left := exp.Sub(now)
	days = int(left.Hours() / 24)
	switch {
	case left <= 0:
		return ExpiryPast, days
	case left <= WarnWithin:
		return ExpirySoon, days
	}
	return ExpiryOK, days
}

// ClaudeToken returns the token harness.auth selects: absent means the token
// stored by fctl auth login; {source: environment} the host's
// CLAUDE_CODE_OAUTH_TOKEN; {source: secret, secretName: X} the secret X.
func ClaudeToken(a resolve.HarnessAuth, p secrets.Provider, getenv func(string) string) (Token, error) {
	switch a.Source {
	case AuthStored:
		s, ok, err := p.Get(secrets.ClaudeCodeToken)
		if err != nil {
			return Token{}, err
		}
		if !ok {
			return Token{}, fmt.Errorf("%w: no Claude Code token is stored; run `claude setup-token`, then `fctl auth login`", ErrNoToken)
		}
		return Token{Value: s.Value, Source: "fctl auth login (" + s.Source + ")", StoredAt: s.StoredAt}, nil
	case AuthEnvironment:
		v := getenv(ClaudeEnv)
		if v == "" {
			return Token{}, fmt.Errorf("%w: harness.auth reads the token from the environment, but %s is not set", ErrNoToken, ClaudeEnv)
		}
		return Token{Value: v, Source: "$" + ClaudeEnv}, nil
	case AuthSecret:
		if a.SecretName == "" {
			return Token{}, fmt.Errorf("%w: harness.auth has source secret but no secretName", ErrNoToken)
		}
		s, ok, err := p.Get(a.SecretName)
		if err != nil {
			return Token{}, err
		}
		if !ok {
			return Token{}, fmt.Errorf("%w: harness.auth names secret %s, which has no value; set it with `fctl secrets set %s`", ErrNoToken, a.SecretName, a.SecretName)
		}
		return Token{Value: s.Value, Source: "secret " + a.SecretName + " (" + s.Source + ")", StoredAt: s.StoredAt}, nil
	}
	return Token{}, fmt.Errorf("harness.auth source %q is not one fctl reads (environment or secret)", a.Source)
}

// Check is one preflight result.
type Check struct {
	Name    string `json:"name"`
	OK      bool   `json:"ok"`
	Warning bool   `json:"warning,omitempty"` // OK, with something to look at
	Detail  string `json:"detail"`
	Hint    string `json:"hint,omitempty"`    // what to do about a failure or warning
	Docs    string `json:"docs,omitempty"`    // the docs/troubleshooting.md section
	Skipped bool   `json:"skipped,omitempty"` // not run (OK stays true)
}

// Fail records err as the check's failure, with its hint when it has one.
func (c *Check) Fail(err error) {
	c.OK = false
	c.Detail = fault.Clean(err.Error())
	if f, ok := fault.Of(err); ok {
		c.Hint, c.Docs = f.Hint, fault.Docs(f.Code)
	}
}

// Report is every check, in order.
type Report []Check

// Err returns nil when every check passed, or an error naming the failures.
func (r Report) Err() error {
	var bad []string
	for _, c := range r {
		if !c.OK {
			bad = append(bad, c.Name+": "+c.Detail)
		}
	}
	if len(bad) == 0 {
		return nil
	}
	return fmt.Errorf("preflight failed: %s", strings.Join(bad, "; "))
}

// Preflight checks a run's tokens and secrets.
type Preflight struct {
	// Forge reads repositories with the GitHub token; nil when there is no
	// token.
	Forge forge.Forge
	// Model returns a Completer that calls Claude Code with token. It is
	// called at most once per distinct token.
	Model   func(ctx context.Context, token string) (llm.Completer, error)
	Secrets secrets.Provider
	Now     func() time.Time
	// SkipCall, when set, says why the Claude token is not tried against
	// the API: the check then reports only whether a token was found and
	// when it expires.
	SkipCall string

	called map[string]error
}

// Request is what one run needs.
type Request struct {
	Claude    Token
	ClaudeErr error // from ClaudeToken
	GitHub    bool  // whether there is a GitHub token (Forge uses it)
	Repos     []workspace.Repo
	Push      bool     // the delivery mode pushes
	Secrets   []string // the worker's secrets
}

// Run runs every check and returns the report; it never stops early, so the
// user sees every problem at once.
func (p *Preflight) Run(ctx context.Context, req Request) Report {
	var r Report
	r = append(r, p.claude(ctx, req))
	r = append(r, p.github(ctx, req)...)
	if len(req.Secrets) > 0 {
		r = append(r, p.secrets(req.Secrets))
	}
	return r
}

func (p *Preflight) now() time.Time {
	if p.Now != nil {
		return p.Now()
	}
	return time.Now()
}

// probe is the minimal model call.
var probe = llm.Request{System: "You are a connectivity check. Reply with the single word ok.", Prompt: "ok?"}

func (p *Preflight) claude(ctx context.Context, req Request) Check {
	c := Check{Name: "Claude Code token"}
	if req.ClaudeErr != nil {
		c.Detail = req.ClaudeErr.Error()
		return c
	}
	state, days := req.Claude.ExpiryState(p.now())
	if state == ExpiryPast {
		c.Detail = fmt.Sprintf("the token from %s expired %d days ago; run `claude setup-token`, then `fctl auth login`", req.Claude.Source, -days)
		return c
	}
	if p.SkipCall != "" {
		c.OK, c.Warning = true, true
		c.Detail = "found (" + req.Claude.Source + "); not tried against the Claude API: " + p.SkipCall
		if state == ExpirySoon {
			c.Detail += fmt.Sprintf("; it expires in %d days: run `claude setup-token` and `fctl auth login` soon", days)
		}
		return c
	}
	err := p.callOnce(ctx, req.Claude.Value)
	switch {
	case err == nil:
		c.OK = true
		c.Detail = "signed in (" + req.Claude.Source + ")"
	case errors.Is(err, llm.ErrAuth):
		c.Detail = "Claude Code refused the token from " + req.Claude.Source + "; it may be expired or revoked: run `claude setup-token`, then `fctl auth login`"
		return c
	case errors.Is(err, llm.ErrNetwork):
		c.Detail = "could not reach the Claude API (this is a network problem, not the token): " + err.Error()
		return c
	case errors.Is(err, llm.ErrRateLimit):
		c.Detail = "the token works, but the seat is rate limited: " + err.Error()
		return c
	default:
		c.Detail = "the check call failed: " + err.Error()
		return c
	}
	if state == ExpirySoon {
		c.Warning = true
		c.Detail += fmt.Sprintf("; it expires in %d days: run `claude setup-token` and `fctl auth login` soon", days)
	}
	return c
}

func (p *Preflight) callOnce(ctx context.Context, token string) error {
	if p.called == nil {
		p.called = map[string]error{}
	}
	if err, ok := p.called[token]; ok {
		return err
	}
	err := p.call(ctx, token)
	p.called[token] = err
	return err
}

func (p *Preflight) call(ctx context.Context, token string) error {
	if p.Model == nil {
		return errors.New("no model backend configured")
	}
	m, err := p.Model(ctx, token)
	if err != nil {
		return err
	}
	// A completer that holds a container gives it back now: the run's sweep
	// is skipped with --keep-sandbox, and auth check has no run at all.
	if c, ok := m.(interface{ Close(context.Context) error }); ok {
		defer func() { _ = c.Close(context.WithoutCancel(ctx)) }()
	}
	_, err = m.Complete(ctx, probe)
	return err
}

func (p *Preflight) github(ctx context.Context, req Request) []Check {
	if len(req.Repos) == 0 {
		return nil
	}
	if !req.GitHub || p.Forge == nil {
		c := Check{Name: "GitHub token", Hint: forge.TokenMissingHint, Docs: fault.Docs(fault.GitHubTokenMissing)}
		if req.Push {
			c.Detail = "no GitHub token, and this run's delivery mode pushes"
			return []Check{c}
		}
		c.OK, c.Warning = true, true
		c.Detail = "no GitHub token; cloning works only for public repositories"
		return []Check{c}
	}
	var out []Check
	for _, r := range req.Repos {
		c := Check{Name: "GitHub " + r.FullName()}
		repo, err := p.Forge.Repo(ctx, r.Owner, r.Name)
		if err != nil {
			c.Fail(err)
			out = append(out, c)
			continue
		}
		if err := forge.CheckAccess(repo, req.Push); err != nil {
			c.Fail(err)
			out = append(out, c)
			continue
		}
		c.OK = true
		c.Detail = "read"
		if req.Push {
			c.Detail = "read and push"
		}
		out = append(out, c)
	}
	return out
}

func (p *Preflight) secrets(names []string) Check {
	c := Check{Name: "secrets"}
	var missing, reserved []string
	for _, n := range names {
		if claudecode.ReservedEnv(n) {
			reserved = append(reserved, n)
		}
		_, ok, err := p.Secrets.Get(n)
		if err != nil {
			c.Detail = err.Error()
			return c
		}
		if !ok {
			missing = append(missing, n)
		}
	}
	if len(reserved) > 0 {
		c.Detail = strings.Join(reserved, ", ") + " would override Claude Code's sign-in or configuration; rename the secret (use harness.auth to choose the token)"
		return c
	}
	if len(missing) > 0 {
		c.Detail = "no value for " + strings.Join(missing, ", ") + "; set each with `fctl secrets set NAME` or FCTL_SECRET_NAME"
		return c
	}
	c.OK = true
	c.Detail = fmt.Sprintf("all %d have values", len(names))
	return c
}
