package fake

import (
	"os"
	"testing"

	"github.com/ringmaster217/fctl/pkg/sandbox"
	"github.com/ringmaster217/fctl/pkg/sandbox/sandboxtest"
)

func TestInterface(t *testing.T) {
	sandboxtest.Run(t, sandboxtest.Config{
		New:   func(t *testing.T) sandbox.Backend { return New(t.TempDir()) },
		Image: "unused",
		VolumeExists: func(_ *testing.T, b sandbox.Backend, name string) bool {
			_, err := os.Stat(b.(*Backend).VolumePath(name))
			return err == nil
		},
	})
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
