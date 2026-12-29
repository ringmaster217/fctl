// Package copilot is the GitHub Copilot CLI harness adapter. It installs a
// pinned Copilot CLI package into a shared, read-only tools volume, runs it
// non-interactively with JSONL output inside the agent container, and maps
// the stream to harness events and a final result. docs/dependencies.md says
// what was found out about the CLI and must be re-checked on each version
// bump.
//
// Nothing outside this package depends on it except cmd/fctl, which registers
// it with the harness registry, and pkg/llm/copilot.
package copilot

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

// Version is the pinned Copilot CLI version. Bumping it is a deliberate
// change: update the checksums, re-record testdata/<version>/, re-check what
// keeps the repository out, and update docs/dependencies.md.
const Version = "1.0.129"

// releaseBase is where Copilot CLI's releases are downloaded from.
const releaseBase = "https://github.com/github/copilot-cli/releases/download"

// checksums are the SHA-256 sums of Version's package tarballs, from its
// release SHA256SUMS.txt.
var checksums = map[string]string{
	"linux-x64":   "1024a7b2e52576173bb07773a19078d38500110f46d72ec6b167de18020f9e03",
	"linux-arm64": "26510b318f3d260f31f11140ad18b2d6e9f8819e369793cca3c25d1f52c53b58",
}

// Paths inside the agent container.
const (
	ToolsDir = "/opt/fctl/bin"
	// Binary is a launcher the installer writes beside the package.
	Binary = ToolsDir + "/copilot"
	// Home is COPILOT_HOME: everything Copilot CLI keeps and reads of its
	// own. It is in the home volume.
	Home = sandbox.Home + "/.copilot"
	// fctlDir holds what fctl passes by path.
	fctlDir = Home + "/fctl"
)

// distPlatform maps an image platform to the release's platform name.
func distPlatform(platform string) (string, error) {
	arch := runtime.GOARCH
	if platform != "" {
		_, a, ok := strings.Cut(platform, "/")
		if !ok {
			return "", fmt.Errorf("copilot: bad platform %q", platform)
		}
		arch = a
	}
	switch arch {
	case "amd64":
		return "linux-x64", nil
	case "arm64":
		return "linux-arm64", nil
	}
	return "", fmt.Errorf("copilot: no Copilot CLI build for %s", arch)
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
	return "fctl-tools-copilot-" + strings.ReplaceAll(Version, ".", "-") + "-" + dist
}

const exitChecksum = 20

// installScript downloads the package into /tools and writes the launcher,
// unless the checksum stamp says this package is already there. The volume is
// read-only to every other container.
func installScript(dist string) string {
	sum := checksums[dist]
	url := releaseBase + "/v" + Version + "/github-copilot-" + Version + "-" + dist + ".tgz"
	return fmt.Sprintf(`set -eu
installed() { [ -x /tools/copilot ] && [ "$(cat /tools/.sha256 2>/dev/null)" = %[1]s ]; }
if installed; then exit 0; fi
tmp=/tools/.tmp.$$
trap 'rm -rf "$tmp"' EXIT
mkdir -p "$tmp/pkg"
wget -q -O "$tmp/pkg.tgz" %[2]s
if ! echo "%[1]s  $tmp/pkg.tgz" | sha256sum -c >/dev/null 2>&1; then
  echo "fctl: the downloaded Copilot CLI %[3]s package does not match its pinned SHA-256" >&2
  exit %[4]d
fi
tar -xzf "$tmp/pkg.tgz" -C "$tmp/pkg" --strip-components=1
rm "$tmp/pkg.tgz"
chmod -R a+rX "$tmp/pkg"
# Another run may have installed it while this one downloaded.
if installed; then exit 0; fi
rm -rf /tools/pkg
mv "$tmp/pkg" /tools/pkg
cat > "$tmp/copilot" <<'EOF'
#!/bin/sh
exec %[5]s/pkg/prebuilds/%[6]s/copilot-node %[5]s/pkg/index.js "$@"
EOF
chmod 755 "$tmp/copilot"
mv "$tmp/copilot" /tools/copilot
echo %[1]s > /tools/.sha256
`, sum, url, Version, exitChecksum, ToolsDir, dist)
}

// EnsureTools installs Version's package into the platform's tools volume
// (the daemon's default platform for "") the first time it is used, in a
// one-shot container from the git helper image, and checks its SHA-256
// against the value compiled in.
func EnsureTools(ctx context.Context, b sandbox.Backend, platform string) (string, error) {
	if platform == "" {
		// The daemon's architecture, not fctl's.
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
		return "", fmt.Errorf("copilot: no pinned checksum for %s", dist)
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
		return "", fmt.Errorf("installing Copilot CLI %s: %w", Version, err)
	}
	switch code {
	case 0:
		return vol, nil
	case exitChecksum:
		return "", fmt.Errorf("installing Copilot CLI %s: the download does not match the pinned checksum; nothing was installed", Version)
	}
	return "", fmt.Errorf("installing Copilot CLI %s failed (exit %d): %s", Version, code, strings.TrimSpace(out.String()))
}

// containerEnv is set on every agent container.
func containerEnv() map[string]string {
	return map[string]string{
		"HOME":                sandbox.Home,
		"COPILOT_HOME":        Home,
		"COPILOT_AUTO_UPDATE": "false",
		// An image that sets this would have Copilot CLI trust the
		// repository, and run what it configures.
		"COPILOT_ALLOW_ALL": "false",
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
