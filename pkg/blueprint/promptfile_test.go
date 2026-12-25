package blueprint_test

import (
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"github.com/ringmaster217/fctl/pkg/blueprint"
)

func TestCleanPromptPath(t *testing.T) {
	tests := []struct {
		in, want string
		prob     blueprint.PathProblem
	}{
		{"stages/a.md", "stages/a.md", blueprint.PathOK},
		{"./stages/a.md", "stages/a.md", blueprint.PathOK},
		{"a/./b//c", "a/b/c", blueprint.PathOK},
		{"stages/../stages/a.md", "stages/a.md", blueprint.PathOK},
		{".", ".", blueprint.PathOK},
		{"stages/..", ".", blueprint.PathOK},
		{"/abs", "/abs", blueprint.PathAbsolute},
		{`\abs`, `\abs`, blueprint.PathAbsolute},
		{"C:/x", "C:/x", blueprint.PathAbsolute},
		{`c:\x`, `c:\x`, blueprint.PathAbsolute},
		{"C:x", "C:x", blueprint.PathAbsolute},
		{"..", "..", blueprint.PathEscapes},
		{"../x", "../x", blueprint.PathEscapes},
		{"stages/../../x", "../x", blueprint.PathEscapes},
	}
	for _, tt := range tests {
		got, prob := blueprint.CleanPromptPath(tt.in)
		if got != tt.want || prob != tt.prob {
			t.Errorf("CleanPromptPath(%q) = %q, %d; want %q, %d", tt.in, got, prob, tt.want, tt.prob)
		}
	}
}

func TestStatPromptFile(t *testing.T) {
	root := t.TempDir()
	write := func(p string) {
		fp := filepath.Join(root, filepath.FromSlash(p))
		if err := os.MkdirAll(filepath.Dir(fp), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(fp, []byte("x\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("stages/a.md")
	write("real/b.md")
	if err := os.Mkdir(filepath.Join(root, "dir"), 0o755); err != nil {
		t.Fatal(err)
	}
	symlinks := os.Symlink("a.md", filepath.Join(root, "stages", "link.md")) == nil &&
		os.Symlink("real", filepath.Join(root, "linked")) == nil

	cases := []struct {
		name, path string
		state      blueprint.FileState
		symlink    string
		needSym    bool
	}{
		{"regular", "stages/a.md", blueprint.FileRegular, "", false},
		{"missing", "stages/none.md", blueprint.FileMissing, "", false},
		{"directory", "dir", blueprint.FileIsDir, "", false},
		{"root", ".", blueprint.FileIsDir, "", false},
		{"file used as a directory", "stages/a.md/b.md", blueprint.FileMissing, "", false},
		{"symlinked file", "stages/link.md", blueprint.FileSymlink, "stages/link.md", true},
		{"under a symlinked directory", "linked/b.md", blueprint.FileSymlink, "linked", true},
	}
	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			if tt.needSym && !symlinks {
				t.Skip("symlinks unavailable")
			}
			got := blueprint.StatPromptFile(root, tt.path)
			if got.State != tt.state || got.Symlink != tt.symlink {
				t.Errorf("StatPromptFile(%q) = %+v, want state %d symlink %q", tt.path, got, tt.state, tt.symlink)
			}
		})
	}

	t.Run("fifo", func(t *testing.T) {
		if err := syscall.Mkfifo(filepath.Join(root, "pipe"), 0o644); err != nil {
			t.Skip("mkfifo unavailable:", err)
		}
		if got := blueprint.StatPromptFile(root, "pipe"); got.State != blueprint.FileNotRegular {
			t.Errorf("state = %d", got.State)
		}
	})

	t.Run("unreadable", func(t *testing.T) {
		if os.Geteuid() == 0 {
			t.Skip("root ignores directory modes")
		}
		locked := filepath.Join(root, "locked")
		if err := os.Mkdir(locked, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(locked, 0); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.Chmod(locked, 0o755) })
		got := blueprint.StatPromptFile(root, "locked/x.md")
		if got.State != blueprint.FileUnreadable || got.Err == nil || strings.Contains(got.Err.Error(), root) {
			t.Errorf("got %+v", got)
		}
	})
}
