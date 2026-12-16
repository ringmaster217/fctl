package golden

import (
	"os"
	"path/filepath"
	"testing"
)

func TestAssertMatches(t *testing.T) {
	path := filepath.Join(t.TempDir(), "a.golden")
	if err := os.WriteFile(path, []byte("hello\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	Assert(t, path, []byte("hello\n"))
}

func TestAssertMismatchFails(t *testing.T) {
	t.Setenv(UpdateEnv, "")
	path := filepath.Join(t.TempDir(), "a.golden")
	if err := os.WriteFile(path, []byte("hello\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	ft := &recorder{}
	Assert(ft, path, []byte("different\n"))
	if !ft.failed {
		t.Fatal("expected mismatch to fail")
	}
}

func TestAssertUpdateWritesFile(t *testing.T) {
	t.Setenv(UpdateEnv, "1")
	path := filepath.Join(t.TempDir(), "sub", "a.golden")
	Assert(t, path, []byte("new\n"))
	got, err := os.ReadFile(path)
	if err != nil || string(got) != "new\n" {
		t.Fatalf("got %q, err %v", got, err)
	}
}

// recorder captures failures without failing the real test.
type recorder struct {
	testing.TB
	failed bool
}

func (r *recorder) Helper()               {}
func (r *recorder) Errorf(string, ...any) { r.failed = true }
func (r *recorder) Fatalf(string, ...any) { r.failed = true }
