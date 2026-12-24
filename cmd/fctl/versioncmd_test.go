package main

import (
	"encoding/json"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"strings"
	"testing"

	"github.com/ringmaster217/fctl/internal/golden"
	"github.com/ringmaster217/fctl/pkg/harness/claudecode"
	"github.com/ringmaster217/fctl/pkg/sandbox/egress"
	"github.com/ringmaster217/fctl/pkg/workspace"
)

// useBuild sets the -ldflags variables and what the toolchain recorded.
func useBuild(t *testing.T, ver, com, dt string, info *debug.BuildInfo) {
	t.Helper()
	ov, oc, od, ob := version, commit, date, readBuildInfo
	version, commit, date = ver, com, dt
	readBuildInfo = func() (*debug.BuildInfo, bool) { return info, info != nil }
	t.Cleanup(func() { version, commit, date, readBuildInfo = ov, oc, od, ob })
}

func TestVersionCommand(t *testing.T) {
	t.Setenv(egress.EnvImage, "")
	useBuild(t, "v1.0.0-rc.1", "0a5393b661aeef219492e5d27887bfe69423c735", "2026-12-24T09:00:00Z", &debug.BuildInfo{GoVersion: "go1.27.5"})
	// The platform and the pins change with the build; the goldens hold
	// placeholders for them.
	norm := func(s string) string {
		return strings.NewReplacer(runtime.GOOS+"/"+runtime.GOARCH, "<platform>", claudecode.Version, "<claude-code>",
			workspace.HelperImage, "<helper-image>").Replace(s)
	}
	for _, format := range []string{"text", "json"} {
		code, out, errs := runIn(t, "", "--output", format, "version")
		if code != 0 {
			t.Fatalf("%s: exit %d: %s", format, code, errs)
		}
		golden.Assert(t, filepath.Join("testdata", "version", "release."+map[string]string{"text": "txt", "json": "json"}[format]), []byte(norm(out)))
	}
	if code, out, _ := runIn(t, "", "--version"); code != 0 || out != "fctl version v1.0.0-rc.1\n" {
		t.Errorf("--version: %d %q", code, out)
	}
}

// TestVersionFromToolchain covers go build and go install, which set no
// -ldflags: the commit, date and modified flag come from the build info.
func TestVersionFromToolchain(t *testing.T) {
	const override = "sha256:1111111111111111111111111111111111111111111111111111111111111111"
	t.Setenv(egress.EnvImage, override)
	useBuild(t, "", "", "", &debug.BuildInfo{GoVersion: "go1.27.5", Main: debug.Module{Version: "v1.0.0"}, Settings: []debug.BuildSetting{
		{Key: "vcs.revision", Value: "abc123"}, {Key: "vcs.time", Value: "2026-12-20T10:00:00Z"}, {Key: "vcs.modified", Value: "true"}}})
	code, out, errs := runIn(t, "", "--output", "json", "version")
	if code != 0 {
		t.Fatalf("exit %d: %s", code, errs)
	}
	var v versionInfo
	if err := json.Unmarshal([]byte(out), &v); err != nil {
		t.Fatal(err)
	}
	if v.Version != "v1.0.0" || v.Commit != "abc123" || v.Date != "2026-12-20T10:00:00Z" || !v.Dirty || v.Go != "go1.27.5" || v.EgressOverride != override {
		t.Errorf("%+v", v)
	}
	code, out, _ = runIn(t, "", "version")
	if code != 0 || !strings.Contains(out, "abc123 (modified)") || !strings.Contains(out, "egress override  "+override) {
		t.Errorf("text:\n%s", out)
	}
	// No build info at all.
	useBuild(t, "", "", "", nil)
	if code, out, _ := runIn(t, "", "version"); code != 0 || !strings.Contains(out, "fctl             dev") || !strings.Contains(out, "commit           unknown") {
		t.Errorf("no build info:\n%s", out)
	}
}
