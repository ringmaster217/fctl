package blueprint_test

import (
	"testing"

	"github.com/ringmaster217/fctl/pkg/blueprint"
)

func TestIsSharedWorkerRef(t *testing.T) {
	for in, want := range map[string]bool{
		"warp/core/task-worker@1.0.0": true,
		"warp/core/foreman@^1":        true,
		"warp/a/b@latest":             true,
		"foreman":                     false,
		"warp/core/task-worker":       false,
		"warp/core@^1":                false,
		"Warp/core/x@1":               false,
		"warp/core/x@":                false,
	} {
		if got := blueprint.IsSharedWorkerRef(in); got != want {
			t.Errorf("IsSharedWorkerRef(%q) = %t, want %t", in, got, want)
		}
	}
}
