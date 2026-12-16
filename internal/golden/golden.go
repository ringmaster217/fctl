// Package golden compares test output against checked-in golden files.
package golden

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
)

// UpdateEnv is the environment variable that makes Assert rewrite golden files.
// An env var is used instead of a -update flag because `go test ./... -update`
// fails in every package that does not define the flag.
const UpdateEnv = "FCTL_UPDATE_GOLDEN"

// Assert fails the test if got differs from the contents of the file at path.
// With FCTL_UPDATE_GOLDEN=1 it writes got to path instead.
func Assert(t testing.TB, path string, got []byte) {
	t.Helper()
	if os.Getenv(UpdateEnv) == "1" {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatalf("golden: %v", err)
		}
		if err := os.WriteFile(path, got, 0o644); err != nil {
			t.Fatalf("golden: %v", err)
		}
		return
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("golden: %v (run `make update-golden` to create it)", err)
	}
	if !bytes.Equal(got, want) {
		t.Errorf("golden mismatch for %s (run `make update-golden` to accept)\n--- want ---\n%s\n--- got ---\n%s", path, want, got)
	}
}
