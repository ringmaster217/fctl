package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ringmaster217/fctl/internal/fsperm"
)

func runIn(t *testing.T, stdin string, args ...string) (code int, stdout, stderr string) {
	t.Helper()
	var out, errb bytes.Buffer
	code = run(args, strings.NewReader(stdin), &out, &errb)
	return code, out.String(), errb.String()
}

func TestSecretsSetListRm(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("FCTL_SECRET_FROM_ENV", "env-value-123")
	const val = "super-secret-value-xyz"
	if code, out, errs := runIn(t, val+"\n", "--state-dir", dir, "secrets", "set", "API_KEY"); code != 0 || !strings.Contains(out, "stored API_KEY") {
		t.Fatalf("set: %d %q %q", code, out, errs)
	}
	b, err := os.ReadFile(filepath.Join(dir, "secrets.yaml"))
	if err != nil || !strings.Contains(string(b), val) || strings.Contains(string(b), val+"\n\n") {
		t.Fatalf("file: %q %v", b, err)
	}
	for _, format := range []string{"text", "json"} {
		code, out, _ := runIn(t, "", "--state-dir", dir, "--output", format, "secrets", "list")
		if code != 0 {
			t.Fatalf("list %s: %d", format, code)
		}
		if strings.Contains(out, val) || strings.Contains(out, "env-value-123") {
			t.Errorf("list %s printed a value:\n%s", format, out)
		}
		for _, want := range []string{"API_KEY", "FROM_ENV", "FCTL_SECRET_FROM_ENV"} {
			if !strings.Contains(out, want) {
				t.Errorf("list %s missing %q:\n%s", format, want, out)
			}
		}
	}
	if code, out, _ := runIn(t, "", "--state-dir", dir, "secrets", "rm", "API_KEY"); code != 0 || !strings.Contains(out, "removed") {
		t.Errorf("rm: %d %q", code, out)
	}
	if code, _, errs := runIn(t, "", "--state-dir", dir, "secrets", "rm", "FROM_ENV"); code != 1 || !strings.Contains(errs, "FCTL_SECRET_FROM_ENV") {
		t.Errorf("rm env-only: %d %q", code, errs)
	}
}

func TestSecretsSetRefusals(t *testing.T) {
	dir := t.TempDir()
	for _, tc := range []struct{ name, stdin, want string }{
		{"github-token", "v", "invalid secret name"},
		{"fctl.github-token", "v", "reserved for fctl"},
		{"OK_NAME", "\n", "no value"},
	} {
		code, _, errs := runIn(t, tc.stdin, "--state-dir", dir, "secrets", "set", tc.name)
		if code != 2 || !strings.Contains(errs, tc.want) {
			t.Errorf("%s: %d %q", tc.name, code, errs)
		}
	}
	if err := os.WriteFile(filepath.Join(dir, "secrets.yaml"), []byte("secrets: {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	// A looser mode is repaired with a warning (docs/security.md).
	var warned []string
	fsperm.Warn = func(m string) { warned = append(warned, m) }
	t.Cleanup(func() { fsperm.Warn = quietWarn })
	if code, _, errs := runIn(t, "", "--state-dir", dir, "secrets", "list"); code != 0 || len(warned) != 1 || !strings.Contains(warned[0], "changed it to 0600") {
		t.Errorf("insecure file: %d %q, warnings %q", code, errs, warned)
	}
	if fi, _ := os.Stat(filepath.Join(dir, "secrets.yaml")); fi.Mode().Perm() != 0o600 {
		t.Errorf("mode %o", fi.Mode().Perm())
	}
}

func TestStateDirDefault(t *testing.T) {
	t.Setenv(stateDirEnv, "/tmp/x-state")
	d, err := stateDir(&globalFlags{})
	if err != nil || d != "/tmp/x-state" {
		t.Errorf("env: %q %v", d, err)
	}
	d, _ = stateDir(&globalFlags{stateDir: "/tmp/flag"})
	if d != "/tmp/flag" {
		t.Errorf("flag: %q", d)
	}
	t.Setenv(stateDirEnv, "")
	t.Setenv("HOME", "/tmp/home-x")
	d, _ = stateDir(&globalFlags{})
	if d != "/tmp/home-x/.fctl" {
		t.Errorf("home: %q", d)
	}
}
