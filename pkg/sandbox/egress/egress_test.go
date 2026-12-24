package egress

import (
	"errors"
	"strings"
	"testing"
)

func TestImageFrom(t *testing.T) {
	d := "sha256:" + strings.Repeat("a", 64)
	if got, err := imageFrom("", Repository+"@"+d); err != nil || got != Repository+"@"+d {
		t.Errorf("default: %q, %v", got, err)
	}
	if got, err := imageFrom("mirror.example.com/fctl-egress@"+d, Repository+"@"+d); err != nil || !strings.HasPrefix(got, "mirror") {
		t.Errorf("override: %q, %v", got, err)
	}
	if got, err := imageFrom(d, ""); err != nil || got != d {
		t.Errorf("image ID: %q, %v", got, err)
	}
	for _, bad := range []string{"fctl-egress:dev", "ghcr.io/x/fctl-egress:latest", "sha256:abc"} {
		if _, err := imageFrom(bad, ""); err == nil || !strings.Contains(err.Error(), "not pinned") {
			t.Errorf("imageFrom(%q) = %v; want not pinned", bad, err)
		}
	}
	if _, err := imageFrom("", ""); !errors.Is(err, ErrNoImage) {
		t.Errorf("no image: %v", err)
	}
}
