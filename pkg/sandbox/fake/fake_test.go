package fake

import (
	"context"
	"errors"
	"os"
	"slices"
	"testing"

	"github.com/ringmaster217/fctl/pkg/netpol"
	"github.com/ringmaster217/fctl/pkg/sandbox"
	"github.com/ringmaster217/fctl/pkg/sandbox/sandboxtest"
)

func TestInterface(t *testing.T) {
	sandboxtest.Run(t, sandboxtest.Config{
		New: func(t *testing.T) sandbox.Backend {
			b := New(t.TempDir())
			b.EgressDecisions = func(_ sandbox.Spec, cmd []string) []sandbox.Decision {
				if slices.Contains(cmd, "deny-me") {
					return []sandbox.Decision{{Method: "CONNECT", Host: "denied.example", Port: 443, Rule: netpol.RuleNotListed}}
				}
				return nil
			}
			return b
		},
		Image: "unused",
		VolumeExists: func(_ *testing.T, b sandbox.Backend, name string) bool {
			_, err := os.Stat(b.(*Backend).VolumePath(name))
			return err == nil
		},
		Egress: &sandboxtest.EgressConfig{DeniedCmd: []string{"sh", "-c", "exit 1", "deny-me"}, DeniedHost: "denied.example"},
	})
}

func TestEgressError(t *testing.T) {
	b := New(t.TempDir())
	b.EgressError = sandbox.ErrEgress
	pol, _ := netpol.New([]string{"api.anthropic.com"}, nil, nil)
	spec := sandbox.Spec{RunID: "r", Image: "x", Cmd: []string{"true"}, Egress: &sandbox.Egress{Policy: pol}}
	if _, err := b.RunOnce(context.Background(), spec, sandbox.Streams{}); !errors.Is(err, sandbox.ErrEgress) {
		t.Errorf("RunOnce: %v", err)
	}
	if _, err := b.Start(context.Background(), spec); !errors.Is(err, sandbox.ErrEgress) {
		t.Errorf("Start: %v", err)
	}
	spec.Egress = nil
	if code, err := b.RunOnce(context.Background(), spec, sandbox.Streams{}); err != nil || code != 0 {
		t.Errorf("RunOnce without a policy: %d, %v", code, err)
	}
}

func TestMappingBoundaries(t *testing.T) {
	m := mapping{pairs: []pair{{"/fctl/home", "/h"}, {"/workspace", "/w"}}}
	for in, want := range map[string]string{
		"/workspace":            "/w",
		"cd /workspace/repo &&": "cd /w/repo &&",
		"/workspace2":           "/workspace2",
		"/a/workspace":          "/a/workspace",
		"HOME=/fctl/home":       "HOME=/h",
		"'/workspace'":          "'/w'",
	} {
		if got := m.str(in); got != want {
			t.Errorf("str(%q) = %q, want %q", in, got, want)
		}
	}
}
