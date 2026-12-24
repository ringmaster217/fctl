//go:build docker

package harnesstest_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/ringmaster217/fctl/pkg/harness"
	"github.com/ringmaster217/fctl/pkg/harness/harnesstest"
	"github.com/ringmaster217/fctl/pkg/sandbox/docker"
	egressimg "github.com/ringmaster217/fctl/pkg/sandbox/egress"
)

// busybox matches the Docker backend's test image.
const busybox = "docker.io/library/busybox@sha256:5b0da975d434fb4475a57a353c505122dffbe8b066b7414a3a4391e20bc41028"

// TestDockerFakeConformance runs the suite with the fake adapter on the
// Docker backend: its scripts run in real containers, so the cancel
// scenario checks that no process is left behind and the platform-only
// scenario runs behind a real egress proxy.
func TestDockerFakeConformance(t *testing.T) {
	b, err := docker.New()
	if err != nil {
		t.Skipf("docker: %v", err)
	}
	t.Cleanup(func() { _ = b.Close() })
	if os.Getenv(egressimg.EnvImage) == "" {
		_, file, _, _ := runtime.Caller(0)
		root := filepath.Join(filepath.Dir(file), "..", "..", "..")
		out, err := exec.Command("docker", "build", "-q", "-f", filepath.Join(root, "images", "egress", "Dockerfile"), root).CombinedOutput()
		if err != nil {
			t.Fatalf("building the egress image: %s", out)
		}
		lines := strings.Fields(string(out))
		t.Setenv(egressimg.EnvImage, lines[len(lines)-1])
	}
	d, _ := harness.Builtin.Describe(harness.ClaudeCode)
	harnesstest.Run(t, harnesstest.Config{
		Harness:    conforming(),
		Descriptor: d,
		Sandbox:    harnesstest.BackendSandbox(b, busybox, harness.Install{}, d.PlatformHosts),
		WorkDir:    harnesstest.Workspace,
		Credential: credential,
		Leftover:   harnesstest.LeftoverMatching(),
		Timeout:    2 * time.Minute,
	})
}
