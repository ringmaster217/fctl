//go:build docker

package copilot

import (
	"bytes"
	"context"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/ringmaster217/fctl/pkg/sandbox"
	"github.com/ringmaster217/fctl/pkg/sandbox/docker"
)

// runnerImage is a glibc image with the uid 1000 user, like a runner image.
const runnerImage = "docker.io/library/node@sha256:d1ad65ef0c4244223de9fb5fb5752cf756231585484fd1de67e1d66e156ca4c5"

// TestToolsVolume downloads the pinned package into the tools volume (once
// per machine; later runs reuse it) and runs it read-only from a runner
// image.
func TestToolsVolume(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()
	b, err := docker.New()
	if err != nil {
		t.Skipf("docker: %v", err)
	}
	defer func() { _ = b.Close() }()
	plat, err := sandbox.PlatformFor(runtime.GOARCH)
	if err != nil {
		t.Fatal(err)
	}
	inst, err := New().Prepare(ctx, b, plat)
	if err != nil {
		t.Fatal(err)
	}
	// A second Prepare finds the package in place.
	if _, err := New().Prepare(ctx, b, plat); err != nil {
		t.Fatal(err)
	}
	if err := b.EnsureImage(ctx, sandbox.Image{Ref: runnerImage, Platform: plat}); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	code, err := b.RunOnce(ctx, sandbox.Spec{
		Role: sandbox.RoleUtility, Image: runnerImage, Platform: plat,
		Mounts: inst.Mounts, Env: inst.Env,
		Cmd: []string{"sh", "-c", inst.Binary + " --version && ! touch " + ToolsDir + "/x 2>/dev/null"},
	}, sandbox.Streams{Stdout: &out, Stderr: &out})
	if err != nil {
		t.Fatal(err)
	}
	if code != 0 || !strings.Contains(out.String(), Version) {
		t.Fatalf("exit %d: %s", code, out.String())
	}
}
