package fsperm

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestFixTree(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("modes do not apply")
	}
	var warned []string
	old := Warn
	Warn = func(m string) { warned = append(warned, m) }
	t.Cleanup(func() { Warn = old })
	dir := t.TempDir()
	sub := filepath.Join(dir, "runs", "0abc")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	f := filepath.Join(sub, "transcript.jsonl")
	if err := os.WriteFile(f, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	ok := filepath.Join(dir, "fine")
	if err := os.WriteFile(ok, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := FixTree(dir); err != nil {
		t.Fatal(err)
	}
	for p, want := range map[string]os.FileMode{dir: DirMode, sub: DirMode, filepath.Join(dir, "runs"): DirMode, f: FileMode, ok: FileMode} {
		fi, err := os.Stat(p)
		if err != nil || fi.Mode().Perm() != want {
			t.Errorf("%s: %v %v, want %v", p, fi.Mode().Perm(), err, want)
		}
	}
	if len(warned) != 4 || !strings.Contains(warned[0], "mode 0755") {
		t.Errorf("warnings %q", warned)
	}
	// A second pass has nothing to repair.
	warned = nil
	if err := FixTree(dir); err != nil || len(warned) != 0 {
		t.Errorf("%v %q", err, warned)
	}
}
