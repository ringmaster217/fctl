package fault

import (
	"errors"
	"fmt"
	"testing"
)

func TestOf(t *testing.T) {
	inner := New(DiskFull, "free space", errors.New("no space left on device"))
	err := fmt.Errorf("creating volume: %w", inner)
	f, ok := Of(err)
	if !ok || f.Code != DiskFull || f.Hint != "free space" {
		t.Fatalf("Of = %+v, %v", f, ok)
	}
	if err.Error() != "creating volume: no space left on device" {
		t.Errorf("message %q", err)
	}
	if New(DiskFull, "x", nil) != nil {
		t.Error("New(nil) is not nil")
	}
	if Docs("") != "" || Docs(DiskFull) != "docs/troubleshooting.md#disk-full" {
		t.Error("Docs")
	}
}

func TestClean(t *testing.T) {
	for in, want := range map[string]string{
		"store: reading run x: context canceled":         "reading run x: cancelled",
		"pulling image: context deadline exceeded":       "pulling image: timed out",
		"usage: run abc is still running":                "run abc is still running",
		"setup: docker: exec failed":                     "setup: exec failed",
		"internal: bad final commit":                     "internal: bad final commit",
		"the dockerfile store: is not a prefix mid-word": "the dockerfile store: is not a prefix mid-word",
	} {
		if got := Clean(in); got != want {
			t.Errorf("Clean(%q) = %q, want %q", in, got, want)
		}
	}
}
