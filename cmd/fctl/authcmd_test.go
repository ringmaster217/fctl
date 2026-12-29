package main

import (
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ringmaster217/fctl/pkg/forge"
	forgefake "github.com/ringmaster217/fctl/pkg/forge/fake"
	hcc "github.com/ringmaster217/fctl/pkg/harness/claudecode"
	"github.com/ringmaster217/fctl/pkg/sandbox"
	"github.com/ringmaster217/fctl/pkg/secrets"
)

func useClock(t *testing.T, at time.Time) {
	t.Helper()
	old := now
	now = func() time.Time { return at }
	t.Cleanup(func() { now = old })
}

func useForge(t *testing.T, f forge.Forge) {
	t.Helper()
	old := newForge
	newForge = func(string) (forge.Forge, error) { return f, nil }
	t.Cleanup(func() { newForge = old })
}

func clearTokenEnv(t *testing.T) {
	for _, k := range []string{"GH_TOKEN", "GITHUB_TOKEN", "CLAUDE_CODE_OAUTH_TOKEN", "COPILOT_GITHUB_TOKEN",
		secrets.EnvName(secrets.ClaudeCodeToken), secrets.EnvName(secrets.CopilotToken), secrets.EnvName(secrets.GitHubToken)} {
		t.Setenv(k, "")
		_ = os.Unsetenv(k)
	}
}

func TestAuthLoginAndStatus(t *testing.T) {
	clearTokenEnv(t)
	state := t.TempDir()
	useClock(t, time.Date(2026, 12, 21, 10, 0, 0, 0, time.UTC))
	code, out, errs := runIn(t, "sk-ant-oat01-abc\n", "--state-dir", state, "auth", "login")
	if code != 0 || !strings.Contains(out, "expires around 2027-12-21") {
		t.Fatalf("%d %q %q", code, out, errs)
	}
	b, _ := os.ReadFile(filepath.Join(state, "secrets.yaml"))
	if !strings.Contains(string(b), "sk-ant-oat01-abc") || !strings.Contains(string(b), "storedAt: 2026-12-21T10:00:00Z") {
		t.Fatalf("file:\n%s", b)
	}
	code, out, errs = runIn(t, "", "--state-dir", state, "auth", "status")
	if code != 0 || !strings.Contains(out, "stored 2026-12-21, expires 2027-12-21") || strings.Contains(out, "sk-ant") || errs != "" {
		t.Fatalf("status: %d %q %q", code, out, errs)
	}
	if !strings.Contains(out, "GitHub token") || !strings.Contains(out, "not set") {
		t.Fatalf("status: %q", out)
	}
	// Within 30 days of expiry: a warning.
	useClock(t, time.Date(2027, 12, 1, 10, 0, 0, 0, time.UTC))
	code, out, errs = runIn(t, "", "--state-dir", state, "--output", "json", "auth", "status")
	if code != 0 || !strings.Contains(errs, "warning: the Claude Code token expires in 20 days") {
		t.Fatalf("soon: %d %q", code, errs)
	}
	var doc struct {
		Tokens []tokenStatus `json:"tokens"`
	}
	if err := json.Unmarshal([]byte(out), &doc); err != nil || doc.Tokens[0].Expiry != "soon" || *doc.Tokens[0].DaysLeft != 20 {
		t.Fatalf("json %s %v", out, err)
	}
	// Env and GitHub sources.
	t.Setenv("GH_TOKEN", "ghp_x")
	t.Setenv("CLAUDE_CODE_OAUTH_TOKEN", "x")
	_, out, _ = runIn(t, "", "--state-dir", state, "auth", "status")
	if !strings.Contains(out, "set ($GH_TOKEN)") || !strings.Contains(out, "$CLAUDE_CODE_OAUTH_TOKEN  set") {
		t.Fatalf("status: %q", out)
	}
	// A bad paste is refused.
	if code, _, errs := runIn(t, "sk-ant one two\n", "--state-dir", state, "auth", "login"); code != 2 || !strings.Contains(errs, "spaces") {
		t.Fatalf("%d %q", code, errs)
	}
}

func TestAuthGitHub(t *testing.T) {
	clearTokenEnv(t)
	dir := initFactory(t, nil)
	state := t.TempDir()
	f := forgefake.New()
	useForge(t, f)
	code, _, errs := runIn(t, "ghp_token\n", "--factory", dir, "--state-dir", state, "auth", "github")
	if code != 1 || !strings.Contains(errs, "cannot read acme/widget") || !strings.Contains(errs, "nothing was stored") {
		t.Fatalf("%d %q", code, errs)
	}
	if _, err := os.Stat(filepath.Join(state, "secrets.yaml")); err == nil {
		t.Fatal("stored anyway")
	}
	ro := forgefake.Repo("acme", "widget")
	ro.Permissions.Push = false
	f.AddRepo(ro)
	code, out, errs := runIn(t, "ghp_token\n", "--factory", dir, "--state-dir", state, "auth", "github")
	if code != 0 || !strings.Contains(out, "can read 1 repositories") || !strings.Contains(out, "cannot push to acme/widget") {
		t.Fatalf("%d %q %q", code, out, errs)
	}
	_, out, _ = runIn(t, "", "--state-dir", state, "auth", "status")
	if !strings.Contains(out, "set (file ") {
		t.Fatalf("status %q", out)
	}
}

// fakeClaude makes the fake backend's tools install succeed and answers
// every claude call with the recording name.
func fakeClaude(t *testing.T, recording string) *int {
	t.Helper()
	b := useFakeBackend(t)
	calls := 0
	data, err := os.ReadFile(filepath.Join("..", "..", "pkg", "llm", "claudecode", "testdata", hcc.Version, recording+".json"))
	if err != nil {
		t.Fatal(err)
	}
	b.BeforeRun = func(spec sandbox.Spec, cmd []string, s sandbox.Streams) (bool, int, error) {
		switch {
		case spec.Role == sandbox.RoleTools:
			return true, 0, nil
		case len(cmd) > 0 && cmd[0] == hcc.Binary:
			calls++
			_, _ = io.Copy(io.Discard, orEmpty(s.Stdin))
			_, _ = s.Stdout.Write(data)
			if strings.Contains(string(data), `"is_error": true`) {
				return true, 1, nil
			}
			return true, 0, nil
		}
		return false, 0, nil
	}
	return &calls
}

func orEmpty(r io.Reader) io.Reader {
	if r == nil {
		return strings.NewReader("")
	}
	return r
}

func TestAuthCheck(t *testing.T) {
	clearTokenEnv(t)
	dir := initFactory(t, nil)
	state := t.TempDir()
	useClock(t, time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC))
	f := forgefake.New(forgefake.Repo("acme", "widget"))
	useForge(t, f)

	// Nothing stored: the Claude token and the push check fail.
	fakeClaude(t, "plain")
	code, out, _ := runIn(t, "", "--factory", dir, "--state-dir", state, "auth", "check")
	if code != 1 || !hasCheck(out, "FAIL", "Claude Code token") || !strings.Contains(out, "fctl auth login") || !hasCheck(out, "FAIL", "GitHub token") {
		t.Fatalf("%d %q", code, out)
	}
	// A report run needs no push, so no GitHub token is only a warning.
	_, out, _ = runIn(t, "", "--factory", dir, "--state-dir", state, "auth", "check", "--deliver", "report")
	if !hasCheck(out, "warn", "GitHub token") {
		t.Fatalf("%q", out)
	}

	if code, _, _ := runIn(t, "sk-ant-oat01-abc\n", "--state-dir", state, "auth", "login"); code != 0 {
		t.Fatal("login")
	}
	t.Setenv("GH_TOKEN", "ghp_x")
	calls := fakeClaude(t, "plain")
	code, out, errs := runIn(t, "", "--factory", dir, "--state-dir", state, "auth", "check")
	if code != 0 || !hasCheck(out, "ok", "Claude Code token") || !hasCheck(out, "ok", "GitHub acme/widget") || !strings.Contains(out, "read and push") || *calls != 1 {
		t.Fatalf("%d %q %q (%d calls)", code, out, errs, *calls)
	}
	// A refused token.
	fakeClaude(t, "auth")
	code, out, _ = runIn(t, "", "--factory", dir, "--state-dir", state, "--output", "json", "auth", "check")
	if code != 1 || !strings.Contains(out, "refused the token") || !strings.Contains(out, `"ok": false`) {
		t.Fatalf("%d %q", code, out)
	}
	// A network failure.
	fakeClaude(t, "network")
	_, out, _ = runIn(t, "", "--factory", dir, "--state-dir", state, "auth", "check")
	if !strings.Contains(out, "network problem, not the token") {
		t.Fatalf("%q", out)
	}
	// update-pr flag rules apply.
	if code, _, errs := runIn(t, "", "--factory", dir, "--state-dir", state, "auth", "check", "--pr", "3"); code != 2 || !strings.Contains(errs, "--pr is only used with") {
		t.Fatalf("%d %q", code, errs)
	}
}

// hasCheck reports whether the check report has a line marked mark for name.
func hasCheck(out, mark, name string) bool {
	for _, l := range strings.Split(out, "\n") {
		if f := strings.Fields(l); len(f) > 1 && f[0] == mark && strings.HasPrefix(strings.TrimSpace(strings.TrimPrefix(l, mark)), name) {
			return true
		}
	}
	return false
}
