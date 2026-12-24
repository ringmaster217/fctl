// Package claudecode is the Claude Code harness adapter. It installs a pinned
// Claude Code native binary into a shared, read-only tools volume, runs it in
// headless print mode with stream-json output inside the agent container,
// and maps the stream to harness events and a final result.
//
// Nothing outside this package depends on it except cmd/fctl, which registers
// it with the harness registry.
package claudecode

import (
	"bytes"
	"context"
	"fmt"
	"runtime"
	"strings"

	"github.com/ringmaster217/fctl/pkg/harness"
	"github.com/ringmaster217/fctl/pkg/sandbox"
	"github.com/ringmaster217/fctl/pkg/workspace"
)

// Version is the pinned Claude Code version. Bumping it is a deliberate
// change: update the checksums, re-record testdata/<version>/ and update
// docs/sandbox.md.
const Version = "2.1.353"

// distBase is Claude Code's release bucket.
const distBase = "https://storage.googleapis.com/claude-code-dist-86c565f3-f756-42ad-8dfa-d59b1c096819/claude-code-releases"

// checksums are the SHA-256 sums of Version's native binaries, from its
// release manifest.json.
var checksums = map[string]string{
	"linux-x64":   "6c8bbf41f69362e84ab62bfc261cd6d191de8c8c004fe4c4a93774e4c08df399",
	"linux-arm64": "c0a351036fc325af165946ea617f801764388bfa24adf211f778fcbcefb5b75c",
}

// Paths inside the agent container.
const (
	ToolsDir  = "/opt/fctl/bin"
	Binary    = ToolsDir + "/claude"
	ConfigDir = sandbox.Home + "/.claude"
	fctlDir   = ConfigDir + "/fctl"
)

// distPlatform maps an image platform to the release's platform name.
func distPlatform(platform string) (string, error) {
	arch := runtime.GOARCH
	if platform != "" {
		_, a, ok := strings.Cut(platform, "/")
		if !ok {
			return "", fmt.Errorf("claudecode: bad platform %q", platform)
		}
		arch = a
	}
	switch arch {
	case "amd64":
		return "linux-x64", nil
	case "arm64":
		return "linux-arm64", nil
	}
	return "", fmt.Errorf("claudecode: no Claude Code build for %s", arch)
}

// ToolsVolumeFor returns the tools volume for an image platform ("" for
// the host's architecture).
func ToolsVolumeFor(platform string) (string, error) {
	dist, err := distPlatform(platform)
	if err != nil {
		return "", err
	}
	return ToolsVolume(dist), nil
}

// ToolsVolume returns the tools volume for a platform.
func ToolsVolume(dist string) string {
	return "fctl-tools-claude-code-" + strings.ReplaceAll(Version, ".", "-") + "-" + dist
}

const exitChecksum = 20

// installScript downloads the binary into /tools unless a binary with the
// right checksum is already there.
func installScript(dist string) string {
	sum := checksums[dist]
	url := distBase + "/" + Version + "/" + dist + "/claude"
	return fmt.Sprintf(`set -eu
dst=/tools/claude
if [ -x "$dst" ] && echo "%[1]s  $dst" | sha256sum -c >/dev/null 2>&1; then exit 0; fi
tmp=/tools/.claude.$$
trap 'rm -f "$tmp"' EXIT
wget -q -O "$tmp" %[2]s
if ! echo "%[1]s  $tmp" | sha256sum -c >/dev/null 2>&1; then
  echo "fctl: the downloaded Claude Code %[3]s binary does not match its pinned SHA-256" >&2
  exit %[4]d
fi
chmod 755 "$tmp"
mv "$tmp" "$dst"
`, sum, url, Version, exitChecksum)
}

// EnsureTools installs Version's binary into the platform's tools volume (the
// daemon's default platform for "") the first time it is used, in a one-shot container from the git helper image,
// and checks its SHA-256 against the value compiled in.
func EnsureTools(ctx context.Context, b sandbox.Backend, platform string) (string, error) {
	if platform == "" {
		// The daemon's architecture, not fctl's: an amd64 fctl can drive
		// an arm64 daemon (Rosetta on Apple Silicon, or a remote host).
		if p, ok := b.(sandbox.DefaultPlatformer); ok {
			def, err := p.DefaultPlatform(ctx)
			if err != nil {
				return "", err
			}
			platform = def
		}
	}
	dist, err := distPlatform(platform)
	if err != nil {
		return "", err
	}
	if checksums[dist] == "" {
		return "", fmt.Errorf("claudecode: no pinned checksum for %s", dist)
	}
	vol := ToolsVolume(dist)
	if err := b.CreateVolume(ctx, sandbox.Volume{Name: vol}); err != nil {
		return "", err
	}
	if err := b.EnsureImage(ctx, sandbox.Image{Ref: workspace.HelperImage, Platform: platform}); err != nil {
		return "", err
	}
	var out bytes.Buffer
	code, err := b.RunOnce(ctx, sandbox.Spec{
		Role:     sandbox.RoleTools,
		Image:    workspace.HelperImage,
		Platform: platform,
		Mounts:   []sandbox.Mount{{Volume: vol, Target: "/tools"}},
		Cmd:      []string{"sh", "-c", installScript(dist)},
	}, sandbox.Streams{Stdout: &out, Stderr: &out})
	if err != nil {
		return "", fmt.Errorf("installing Claude Code %s: %w", Version, err)
	}
	switch code {
	case 0:
		return vol, nil
	case exitChecksum:
		return "", fmt.Errorf("installing Claude Code %s: the download does not match the pinned checksum; nothing was installed", Version)
	}
	return "", fmt.Errorf("installing Claude Code %s failed (exit %d): %s", Version, code, strings.TrimSpace(out.String()))
}

// containerEnv is set on every agent container.
func containerEnv() map[string]string {
	return map[string]string{
		"HOME":                                     sandbox.Home,
		"CLAUDE_CONFIG_DIR":                        ConfigDir,
		"DISABLE_AUTOUPDATER":                      "1",
		"DISABLE_UPDATES":                          "1",
		"DISABLE_INSTALLATION_CHECKS":              "1",
		"DISABLE_TELEMETRY":                        "1",
		"DISABLE_ERROR_REPORTING":                  "1",
		"CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC": "1",
	}
}

// Prepare implements harness.Harness.
func (a *Adapter) Prepare(ctx context.Context, b sandbox.Backend, platform string) (harness.Install, error) {
	vol, err := EnsureTools(ctx, b, platform)
	if err != nil {
		return harness.Install{}, err
	}
	return harness.Install{
		Mounts: []sandbox.Mount{{Volume: vol, Target: ToolsDir, ReadOnly: true}},
		Env:    containerEnv(),
		Binary: Binary,
	}, nil
}

// ReservedEnv reports whether a worker secret named name would interfere with
// Claude Code's sign-in or configuration: every ANTHROPIC_* and CLAUDE_CODE_*
// variable, and CLAUDE_CONFIG_DIR. fctl refuses such secrets at preflight
// instead of quietly dropping them.
func ReservedEnv(name string) bool {
	u := strings.ToUpper(name)
	return strings.HasPrefix(u, "ANTHROPIC_") || strings.HasPrefix(u, "CLAUDE_CODE_") || u == "CLAUDE_CONFIG_DIR"
}
