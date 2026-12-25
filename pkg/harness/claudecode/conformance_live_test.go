//go:build live

package claudecode

import (
	"os"
	"testing"

	"github.com/ringmaster217/fctl/pkg/harness"
	"github.com/ringmaster217/fctl/pkg/harness/harnesstest"
	"github.com/ringmaster217/fctl/pkg/sandbox"
	egressimg "github.com/ringmaster217/fctl/pkg/sandbox/egress"
)

// TestLiveConformance runs the harnesstest suite against Claude Code in
// Docker (docs/harnesses.md). The nightly workflow runs it with the e2e
// token and an egress image built from images/egress:
//
//	FCTL_EGRESS_IMAGE=$(make -s egress-image) CLAUDE_CODE_OAUTH_TOKEN=... \
//	  go test -tags live,docker ./pkg/harness/claudecode -run TestLiveConformance
//
// Without FCTL_EGRESS_IMAGE the platform-only scenario is skipped.
func TestLiveConformance(t *testing.T) {
	l := liveSetup(t)
	d, ok := harness.Builtin.Describe(harness.ClaudeCode)
	if !ok {
		t.Fatal("claude-code is not declared")
	}
	boxes := harnesstest.BackendSandbox(l.b, l.image, l.inst, d.PlatformHosts)
	harnesstest.Run(t, harnesstest.Config{
		Harness:    New(),
		Descriptor: d,
		Sandbox: func(t harnesstest.T, o harnesstest.SandboxOptions) sandbox.Sandbox {
			if o.PlatformOnly && os.Getenv(egressimg.EnvImage) == "" {
				return nil
			}
			return boxes(t, o)
		},
		WorkDir:    harnesstest.Workspace,
		Credential: l.token,
		Model:      l.model,
		Leftover:   harnesstest.LeftoverMatching(l.inst.Binary),
	})
}
