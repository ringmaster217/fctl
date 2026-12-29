//go:build live

package copilot

// Live tests run the pinned Copilot CLI in a real Docker sandbox against the
// API. They need Docker and a fine-grained token with the Copilot Requests
// permission in COPILOT_GITHUB_TOKEN; they skip without one. FCTL_LIVE_IMAGE
// overrides the runner image and FCTL_LIVE_COPILOT_MODEL the model.

import (
	"context"
	"os"
	"runtime"
	"testing"
	"time"

	"github.com/ringmaster217/fctl/pkg/harness"
	"github.com/ringmaster217/fctl/pkg/harness/harnesstest"
	"github.com/ringmaster217/fctl/pkg/sandbox"
	"github.com/ringmaster217/fctl/pkg/sandbox/docker"
	egressimg "github.com/ringmaster217/fctl/pkg/sandbox/egress"
)

const liveImage = "docker.io/library/node@sha256:d1ad65ef0c4244223de9fb5fb5752cf756231585484fd1de67e1d66e156ca4c5"

// TestLiveConformance runs the harnesstest suite against Copilot CLI in
// Docker (docs/harnesses.md). The nightly workflow runs it with its own token
// and an egress image built from images/egress:
//
//	FCTL_EGRESS_IMAGE=$(make -s egress-image) COPILOT_GITHUB_TOKEN=... \
//	  go test -tags live,docker ./pkg/harness/copilot -run TestLiveConformance
//
// Without FCTL_EGRESS_IMAGE the platform-only scenario is skipped.
func TestLiveConformance(t *testing.T) {
	c := liveConfig(t)
	harnesstest.Run(t, c)
}

// TestLiveResumeUsage checks that a resumed session reports what it added,
// not the totals Copilot CLI keeps for the whole session.
func TestLiveResumeUsage(t *testing.T) {
	c := liveConfig(t)
	sb := c.Sandbox(t, harnesstest.SandboxOptions{})
	ask := func(prompt, resume string) harness.Result {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
		defer cancel()
		s := harnesstest.RunSession(ctx, c.Harness, sb, harness.SessionRequest{Prompt: prompt, ResumeID: resume,
			Model: c.Model, WorkDir: c.WorkDir, Credential: c.Credential}, nil)
		if s.Err != nil {
			t.Fatal(s.Err)
		}
		return s.Result
	}
	first := ask(harnesstest.PromptRemember, "")
	second := ask(harnesstest.PromptRecall, first.SessionID)
	t.Logf("first %+v", first.Usage)
	t.Logf("second %+v", second.Usage)
	// Both make one call with nearly the same context. Cumulative totals
	// would be about twice the first's.
	if second.Usage.Total() == 0 || second.Usage.Total() > first.Usage.Total()*3/2 {
		t.Errorf("the resumed session used %d tokens after %d", second.Usage.Total(), first.Usage.Total())
	}
}

// liveConfig is the adapter in Docker, signed in; the test is skipped
// without a token.
func liveConfig(t *testing.T) harnesstest.Config {
	t.Helper()
	token := os.Getenv(TokenEnv)
	if token == "" {
		t.Skip("set " + TokenEnv + " to run live tests")
	}
	image := liveImage
	if v := os.Getenv("FCTL_LIVE_IMAGE"); v != "" {
		image = v
	}
	model := os.Getenv("FCTL_LIVE_COPILOT_MODEL")
	if model == "" {
		model = "claude-haiku-5.5"
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	t.Cleanup(cancel)
	b, err := docker.New()
	if err != nil {
		t.Skipf("docker: %v", err)
	}
	t.Cleanup(func() { _ = b.Close() })
	plat, err := sandbox.PlatformFor(runtime.GOARCH)
	if err != nil {
		t.Fatal(err)
	}
	if err := b.EnsureImage(ctx, sandbox.Image{Ref: image, Platform: plat}); err != nil {
		t.Fatal(err)
	}
	inst, err := New().Prepare(ctx, b, plat)
	if err != nil {
		t.Fatal(err)
	}
	d, ok := harness.Builtin.Describe(harness.Copilot)
	if !ok {
		t.Fatal("copilot is not declared")
	}
	boxes := harnesstest.BackendSandbox(b, image, inst, d.PlatformHosts)
	return harnesstest.Config{
		Harness:    New(),
		Descriptor: d,
		Sandbox: func(t harnesstest.T, o harnesstest.SandboxOptions) sandbox.Sandbox {
			if o.PlatformOnly && os.Getenv(egressimg.EnvImage) == "" {
				return nil
			}
			return boxes(t, o)
		},
		WorkDir:       harnesstest.Workspace,
		Credential:    token,
		BadCredential: "github_pat_11AAAAAAA0000000000000_00000000000000000000000000000000000000000000000000000000000",
		OverrideEnv:   "GH_TOKEN",
		Model:         model,
		Leftover:      harnesstest.LeftoverMatching(ToolsDir),
	}
}
