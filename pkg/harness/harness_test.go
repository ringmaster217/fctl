package harness

import (
	"slices"
	"testing"
)

func TestKnown(t *testing.T) {
	if !Known("claude-code") {
		t.Error(`Known("claude-code") = false`)
	}
	for _, s := range []string{"codex", "", "Claude-Code"} {
		if Known(s) {
			t.Errorf("Known(%q) = true", s)
		}
	}
}

func TestKnownTypes(t *testing.T) {
	got := KnownTypes()
	if !slices.IsSorted(got) {
		t.Errorf("not sorted: %q", got)
	}
	if !slices.Contains(got, Default) {
		t.Errorf("%q lacks the default %q", got, Default)
	}
	got[0] = "mutated"
	if Known("mutated") || !Known(Default) {
		t.Error("mutating the returned slice changed the known set")
	}
}
