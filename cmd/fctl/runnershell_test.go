package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ringmaster217/fctl/pkg/sandbox"
	"github.com/ringmaster217/fctl/pkg/sandbox/fake"
)

// initFactory writes fctl init's factory into a temp dir, then applies edits
// (file -> text appended).
func initFactory(t *testing.T, edits map[string]string) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "factory")
	if code, out, errs := runIn(t, "", "init", dir, "--repo", "acme/widget"); code != 0 {
		t.Fatalf("init: %d %s %s", code, out, errs)
	}
	for file, text := range edits {
		p := filepath.Join(dir, file)
		b, err := os.ReadFile(p)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, append(b, []byte(text)...), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func useFakeBackend(t *testing.T) *fake.Backend {
	t.Helper()
	b := fake.New(t.TempDir())
	old := newBackend
	newBackend = func() (sandbox.Backend, error) { return b, nil }
	t.Cleanup(func() { newBackend = old })
	return b
}

func TestRunnerShellCommand(t *testing.T) {
	b := useFakeBackend(t)
	dir := initFactory(t, map[string]string{
		"runners/linux.yaml": "setupCommands:\n  - echo setup-ran > /fctl/state/setup.txt\n",
	})
	code, out, errs := runIn(t, "", "--factory", dir, "--state-dir", t.TempDir(), "runner", "shell", "linux", "--no-clone", "--",
		"sh", "-c", `cat /fctl/state/setup.txt; echo "api=${API_KEY:-none}"; exit 3`)
	if code != 3 {
		t.Fatalf("exit %d\n%s\n%s", code, out, errs)
	}
	if out != "setup-ran\napi=none\n" {
		t.Fatalf("stdout %q", out)
	}
	if !strings.Contains(errs, "runner linux (node:24-trixie)") || !strings.Contains(errs, "running 1 setup command") || strings.Contains(errs, "exit status") {
		t.Fatalf("stderr %q", errs)
	}
	if b.Live() != 0 || len(b.Volumes()) != 0 {
		t.Fatalf("left behind: %d containers, volumes %v", b.Live(), b.Volumes())
	}
	var shell *fake.Call
	for _, c := range b.Calls() {
		if c.Op == "Start" && c.Spec.Role == sandbox.RoleShell {
			shell = &c
		}
	}
	if shell == nil || shell.Spec.Image != "node:24-trixie" || shell.Spec.WorkDir != "/workspace" || shell.Spec.Limits.PIDs != sandbox.DefaultPIDs {
		t.Fatalf("shell container %+v", shell)
	}
}

func TestRunnerShellWorkerSecrets(t *testing.T) {
	useFakeBackend(t)
	dir := initFactory(t, nil)
	// Give workerDefaults a secret.
	p := filepath.Join(dir, "factory.yaml")
	b, _ := os.ReadFile(p)
	if err := os.WriteFile(p, []byte(strings.Replace(string(b), "  runner: linux\n", "  runner: linux\n  secrets:\n    - API_KEY\n", 1)), 0o644); err != nil {
		t.Fatal(err)
	}
	state := t.TempDir()
	args := []string{"--factory", dir, "--state-dir", state, "runner", "shell", "--worker", "foreman", "--no-clone", "--", "sh", "-c", `echo "api=${API_KEY:-none}"`}
	if code, _, errs := runIn(t, "", args...); code != 1 || !strings.Contains(errs, "API_KEY") {
		t.Fatalf("missing secret: %d %s", code, errs)
	}
	t.Setenv("FCTL_SECRET_API_KEY", "value-123")
	code, out, errs := runIn(t, "", args...)
	if code != 0 || out != "api=value-123\n" {
		t.Fatalf("%d %q %s", code, out, errs)
	}
	// Without --worker no secret goes in.
	code, out, _ = runIn(t, "", "--factory", dir, "--state-dir", state, "runner", "shell", "linux", "--no-clone", "--", "sh", "-c", `echo "api=${API_KEY:-none}"`)
	if code != 0 || out != "api=none\n" {
		t.Fatalf("%d %q", code, out)
	}
}

func TestRunnerShellErrors(t *testing.T) {
	useFakeBackend(t)
	dir := initFactory(t, nil)
	for _, c := range []struct {
		args []string
		code int
		want string
	}{
		{[]string{"runner", "shell"}, 2, "name a runner (runners: linux) or pass --worker"},
		{[]string{"runner", "shell", "mac"}, 2, `no runner "mac" (runners: linux)`},
		{[]string{"runner", "shell", "a", "b"}, 2, "one runner name"},
		{[]string{"runner", "shell", "linux", "--repo", "acme/widget", "--no-clone"}, 2, "cannot be used together"},
		{[]string{"runner", "shell", "linux", "--shell", "zsh", "--", "ls"}, 2, "cannot be used together"},
		{[]string{"runner", "shell", "linux", "--repo", "acme/other"}, 2, "not one of the factory's repositories (acme/widget)"},
		{[]string{"runner", "shell", "--worker", "nobody"}, 2, `no worker "nobody" (workers: foreman)`},
		{[]string{"runner", "shell", "other", "--worker", "foreman"}, 2, "worker foreman uses runner linux, not other"},
	} {
		code, _, errs := runIn(t, "", append([]string{"--factory", dir, "--state-dir", t.TempDir()}, c.args...)...)
		if code != c.code || !strings.Contains(errs, c.want) {
			t.Errorf("%v: %d %q, want %d %q", c.args, code, errs, c.code, c.want)
		}
	}
	// An invalid factory is reported and exits 1.
	if err := os.WriteFile(filepath.Join(dir, "factory.yaml"), []byte("schemaVersion: 1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if code, _, errs := runIn(t, "", "--factory", dir, "runner", "shell", "linux"); code != 1 || !strings.Contains(errs, "fix the errors above") {
		t.Fatalf("invalid factory: %d %s", code, errs)
	}
}
