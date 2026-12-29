package main

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ringmaster217/fctl/internal/golden"
	"github.com/ringmaster217/fctl/pkg/harness"
	"github.com/ringmaster217/fctl/pkg/llm"
	"github.com/ringmaster217/fctl/pkg/sandbox"
	"github.com/ringmaster217/fctl/pkg/secrets"
	"github.com/ringmaster217/fctl/pkg/workspace"
)

const copilotTestToken = "github_pat_11copilot"

// replaceIn rewrites a file of a scaffolded factory.
func replaceIn(t *testing.T, path, old, repl string) {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(b), old) {
		t.Fatalf("%s lacks %q", path, old)
	}
	if err := os.WriteFile(path, []byte(strings.Replace(string(b), old, repl, 1)), 0o644); err != nil {
		t.Fatal(err)
	}
}

// copilotFactory is a scaffolded factory whose workers all run on Copilot
// CLI.
func copilotFactory(t *testing.T) string {
	dir := initFactory(t, nil)
	p := filepath.Join(dir, "factory.yaml")
	replaceIn(t, p, "type: claude-code", "type: copilot")
	replaceIn(t, p, "model: claude-sonnet-5-5", "model: claude-sonnet-5.5")
	return dir
}

// mixedFactory has a Claude Code foreman and a Copilot CLI builder.
func mixedFactory(t *testing.T) string {
	dir := initFactory(t, nil)
	p := filepath.Join(dir, "workers", "builder", "worker.md")
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	md := "---\nworkerRole: implement\nharness:\n  type: copilot\n  model: claude-haiku-5.5\n---\nYou build.\n"
	if err := os.WriteFile(p, []byte(md), 0o644); err != nil {
		t.Fatal(err)
	}
	return dir
}

// stubCopilotModel answers Copilot model calls without a container.
func stubCopilotModel(t *testing.T) {
	t.Helper()
	old := startModel
	startModel = func(ctx context.Context, b sandbox.Backend, ht string, rc workspace.Runner, runID, token string, chain secrets.Provider, eg *sandbox.Egress) (llm.Completer, error) {
		if ht == harness.Copilot {
			return okModel{}, nil
		}
		return old(ctx, b, ht, rc, runID, token, chain, eg)
	}
	t.Cleanup(func() { startModel = old })
}

func login(t *testing.T, state, harnessType, token string) {
	t.Helper()
	code, out, errs := runIn(t, token+"\n", "--state-dir", state, "auth", "login", "--harness", harnessType)
	if code != 0 || strings.Contains(out+errs, token) {
		t.Fatalf("login %s: %d %q %q", harnessType, code, out, errs)
	}
}

func TestDoctorCopilotFactory(t *testing.T) {
	doctorEnv(t, t.TempDir())
	stubCopilotModel(t)
	// Only a Copilot seat: no Claude Code token is stored.
	state := t.TempDir()
	login(t, state, harness.Copilot, copilotTestToken)
	dir := copilotFactory(t)
	doctorGolden(t, "copilot", dir, state, 0)
	// Without the token, the failure names the command that fixes it.
	doctorGolden(t, "copilot-no-token", dir, t.TempDir(), 1)
}

func TestDoctorMixedFactory(t *testing.T) {
	state := t.TempDir()
	doctorEnv(t, state)
	stubCopilotModel(t)
	login(t, state, harness.Copilot, copilotTestToken)
	doctorGolden(t, "mixed", mixedFactory(t), state, 0)
}

// TestDoctorOutsideFactoryCopilot: with only a Copilot token stored, the
// missing Claude Code token is not a failure.
func TestDoctorOutsideFactoryCopilot(t *testing.T) {
	doctorEnv(t, t.TempDir())
	state := t.TempDir()
	login(t, state, harness.Copilot, copilotTestToken)
	doctorGolden(t, "outside-factory-copilot", t.TempDir(), state, 0)
}

func TestAuthStatusByFactory(t *testing.T) {
	clearTokenEnv(t)
	useClock(t, time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC))
	state := t.TempDir()
	login(t, state, harness.Copilot, copilotTestToken)
	dirs := map[string]string{"copilot": copilotFactory(t), "mixed": mixedFactory(t), "outside": t.TempDir()}
	for name, dir := range dirs {
		wd, err := os.Getwd()
		if err != nil {
			t.Fatal(err)
		}
		t.Chdir(dir)
		for _, ext := range []string{".txt", ".json"} {
			args := []string{"--state-dir", state, "auth", "status"}
			if ext == ".json" {
				args = append([]string{"--output", "json"}, args...)
			}
			code, out, errs := runIn(t, "", args...)
			if code != 0 || errs != "" || strings.Contains(out, copilotTestToken) {
				t.Fatalf("%s: %d %q %q", name, code, out, errs)
			}
			golden.Assert(t, filepath.Join(wd, "testdata", "auth", "status-"+name+ext), []byte(strings.ReplaceAll(out, state, "<state>")))
		}
		t.Chdir(wd)
	}
}

func TestAuthLoginCopilot(t *testing.T) {
	clearTokenEnv(t)
	state := t.TempDir()
	login(t, state, harness.Copilot, copilotTestToken)
	b, err := os.ReadFile(filepath.Join(state, "secrets.yaml"))
	if err != nil || !strings.Contains(string(b), secrets.CopilotToken) || strings.Contains(string(b), secrets.ClaudeCodeToken) {
		t.Fatalf("%v\n%s", err, b)
	}
	// Classic tokens do not work with Copilot CLI.
	code, _, errs := runIn(t, "ghp_classic\n", "--state-dir", state, "auth", "login", "--harness", "copilot")
	if code == 0 || !strings.Contains(errs, "fine-grained") {
		t.Errorf("classic: %d %q", code, errs)
	}
	// An OAuth token, which may be far broader than Copilot needs, is
	// stored with a warning.
	code, _, errs = runIn(t, "gho_oauth\n", "--state-dir", t.TempDir(), "auth", "login", "--harness", "copilot")
	if code != 0 || !strings.Contains(errs, "OAuth token") {
		t.Errorf("oauth: %d %q", code, errs)
	}
	// The delivery token never becomes a harness token.
	t.Setenv("GH_TOKEN", "github_pat_delivery")
	code, _, errs = runIn(t, "github_pat_delivery\n", "--state-dir", state, "auth", "login", "--harness", "copilot")
	if code == 0 || !strings.Contains(errs, "never reach a sandbox") || strings.Contains(errs, "github_pat_delivery") {
		t.Errorf("delivery token: %d %q", code, errs)
	}
	code, _, errs = runIn(t, "x\n", "--state-dir", state, "auth", "login", "--harness", "codex")
	if code != 2 || !strings.Contains(errs, "claude-code or copilot") {
		t.Errorf("unknown harness: %d %q", code, errs)
	}
}

// TestAuthCheckMixed: check tries each harness the factory uses, and only
// the named worker's with --worker.
func TestAuthCheckMixed(t *testing.T) {
	state := t.TempDir()
	doctorEnv(t, state)
	stubCopilotModel(t)
	dir := mixedFactory(t)
	code, out, errs := runIn(t, "", "--factory", dir, "--state-dir", state, "auth", "check", "--deliver", "report")
	if code != 1 || !strings.Contains(out, "Copilot CLI token for worker builder") || !strings.Contains(out, "fctl auth login --harness copilot") {
		t.Fatalf("missing: %d %s %s", code, out, errs)
	}
	code, out, errs = runIn(t, "", "--factory", dir, "--state-dir", state, "auth", "check", "--deliver", "report", "--worker", "foreman")
	if code != 0 || strings.Contains(out, "Copilot") {
		t.Fatalf("foreman only: %d %s %s", code, out, errs)
	}
	// The GitHub token as the Copilot token fails the check.
	t.Setenv(secrets.EnvName(secrets.CopilotToken), "ghp_x")
	code, out, _ = runIn(t, "", "--factory", dir, "--state-dir", state, "auth", "check", "--deliver", "report")
	if code != 1 || !strings.Contains(out, "must never reach a sandbox") || strings.Contains(out, "ghp_x") {
		t.Fatalf("delivery token: %d %s", code, out)
	}
}
