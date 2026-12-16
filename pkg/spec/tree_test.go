package spec

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/ringmaster217/fctl/internal/golden"
	"github.com/ringmaster217/fctl/pkg/diag"
	"github.com/ringmaster217/fctl/pkg/spec/schemas"
)

const corpus = "../../testdata/factories"

func discover(t *testing.T, root string) (*Inventory, []diag.Diagnostic) {
	t.Helper()
	var c diag.Collector
	inv, err := Discover(root, &c)
	if err != nil {
		t.Fatalf("Discover(%s): %v", root, err)
	}
	return inv, c.Sorted()
}

func renderDiags(t *testing.T, ds []diag.Diagnostic) []byte {
	t.Helper()
	var b bytes.Buffer
	if err := diag.WriteText(&b, ds); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func subdirs(t *testing.T, dir string) []string {
	t.Helper()
	ents, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, e := range ents {
		if e.IsDir() {
			out = append(out, e.Name())
		}
	}
	return out
}

func TestDiscoverValidCorpus(t *testing.T) {
	names := subdirs(t, filepath.Join(corpus, "valid"))
	if len(names) == 0 {
		t.Fatal("no valid fixtures")
	}
	for _, name := range names {
		t.Run(name, func(t *testing.T) {
			_, ds := discover(t, filepath.Join(corpus, "valid", name))
			if len(ds) != 0 {
				t.Errorf("want no diagnostics, got:\n%s", renderDiags(t, ds))
			}
		})
	}
}

func TestDiscoverInvalidCorpus(t *testing.T) {
	for _, name := range subdirs(t, filepath.Join(corpus, "invalid")) {
		if !strings.HasPrefix(name, "tree.") {
			continue // other domains are exercised by their own tasks
		}
		t.Run(name, func(t *testing.T) {
			dir := filepath.Join(corpus, "invalid", name)
			_, ds := discover(t, dir)
			if len(ds) == 0 {
				t.Fatal("want diagnostics, got none")
			}
			for _, d := range ds {
				if string(d.Code) != name {
					t.Errorf("unexpected code %s: %s", d.Code, d.Message)
				}
			}
			golden.Assert(t, filepath.Join(dir, "expected.txt"), renderDiags(t, ds))
		})
	}
}

func TestDiscoverInventoryGolden(t *testing.T) {
	inv, _ := discover(t, filepath.Join(corpus, "valid", "tree-all-kinds"))
	var b strings.Builder
	for _, e := range inv.Entries {
		fmt.Fprintf(&b, "%-14s name=%-9q owner=%-9q %s\n", e.Kind, e.Name, e.Owner, e.Path)
	}
	golden.Assert(t, "testdata/inventory/tree-all-kinds.golden", []byte(b.String()))
}

func TestSchemaKind(t *testing.T) {
	for _, k := range schemas.Kinds() {
		got, ok := ResourceKind(k).SchemaKind()
		if !ok || got != k {
			t.Errorf("ResourceKind(%q).SchemaKind() = %q, %v", k, got, ok)
		}
	}
	for _, k := range []ResourceKind{KindSkill, KindStagePrompt} {
		if _, ok := k.SchemaKind(); ok {
			t.Errorf("%s has a schema kind", k)
		}
	}
}

func TestInventoryHelpers(t *testing.T) {
	inv, _ := discover(t, filepath.Join(corpus, "valid", "tree-all-kinds"))
	if got := len(inv.ByKind(KindBenchmarkTask)); got != 2 {
		t.Errorf("benchmark tasks = %d, want 2", got)
	}
	if e, ok := inv.Lookup(KindWorker, "builder"); !ok || e.Path != "workers/builder/worker.md" {
		t.Errorf("Lookup builder = %+v, %v", e, ok)
	}
	if _, ok := inv.Lookup(KindWorker, "nope"); ok {
		t.Error("Lookup found a missing worker")
	}
}

// write creates files (and parent directories) under root; a value starting
// with "->" makes the file a symlink to the rest of the value.
func write(t *testing.T, root string, files map[string]string) {
	t.Helper()
	for rel, content := range files {
		p := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if target, ok := strings.CutPrefix(content, "->"); ok {
			if err := os.Symlink(target, p); err != nil {
				t.Fatal(err)
			}
			continue
		}
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

func codes(ds []diag.Diagnostic) []string {
	var out []string
	for _, d := range ds {
		out = append(out, fmt.Sprintf("%s %s", d.Code, d.File))
	}
	return out
}

func TestDiscoverTable(t *testing.T) {
	tests := []struct {
		name  string
		files map[string]string
		want  []string // "code file", in diagnostic order
		paths []string // entry paths, sorted
	}{
		{
			name:  "minimal",
			files: map[string]string{"factory.yaml": "x", "workers/f/worker.md": "x"},
			paths: []string{"factory.yaml", "workers/f/worker.md"},
		},
		{
			name:  "dotfiles README and unknown root entries are ignored",
			files: map[string]string{"factory.yaml": "x", ".git/HEAD": "x", ".DS_Store": "x", "README.md": "x", "readme": "x", "LICENSE": "x", "docs/a.md": "x"},
			paths: []string{"factory.yaml"},
		},
		{
			name:  "symlinked factory.yaml",
			files: map[string]string{"real.yaml": "x", "factory.yaml": "->real.yaml"},
			want:  []string{"tree.factory-missing factory.yaml", "tree.symlink-skipped factory.yaml"},
		},
		{
			name:  "symlinked worker dir is not descended",
			files: map[string]string{"factory.yaml": "x", "elsewhere/worker.md": "x", "workers/f": "->../elsewhere"},
			want:  []string{"tree.symlink-skipped workers/f"},
			paths: []string{"factory.yaml"},
		},
		{
			name:  "symlinked worker.md leaves the definition missing",
			files: map[string]string{"factory.yaml": "x", "real.md": "x", "workers/f/worker.md": "->../../real.md"},
			want:  []string{"tree.definition-missing workers/f", "tree.symlink-skipped workers/f/worker.md"},
			paths: []string{"factory.yaml"},
		},
		{
			name:  "SKILL.md directly in skills is unexpected",
			files: map[string]string{"factory.yaml": "x", "skills/SKILL.md": "x", "workers/f/skills/SKILL.md": "x", "workers/f/worker.md": "x"},
			want:  []string{"tree.unexpected-file skills/SKILL.md", "tree.unexpected-file workers/f/skills/SKILL.md"},
			paths: []string{"factory.yaml", "workers/f/worker.md"},
		},
		{
			name: "nested skills and worker skills",
			files: map[string]string{
				"factory.yaml": "x", "skills/a/SKILL.md": "x", "skills/group/b/SKILL.md": "x",
				"skills/a/refs/c.md": "x", "workers/f/worker.md": "x", "workers/f/skills/d/SKILL.md": "x",
			},
			paths: []string{"factory.yaml", "skills/a/SKILL.md", "skills/group/b/SKILL.md", "workers/f/skills/d/SKILL.md", "workers/f/worker.md"},
		},
		{
			name:  "runners holds only yaml files",
			files: map[string]string{"factory.yaml": "x", "runners/a.yaml": "x", "runners/b.yml": "x", "runners/sub/c.yaml": "x", "runners/notes.txt": "x"},
			want: []string{
				"tree.unexpected-file runners/b.yml", "tree.unexpected-file runners/notes.txt",
				"tree.unexpected-file runners/sub",
			},
			paths: []string{"factory.yaml", "runners/a.yaml"},
		},
		{
			name:  "files where directories belong",
			files: map[string]string{"factory.yaml": "x", "workers/stray.md": "x", "scorers/s.md": "x", "automations": "x"},
			want: []string{
				"tree.unexpected-file automations", "tree.unexpected-file scorers/s.md",
				"tree.unexpected-file workers/stray.md",
			},
			paths: []string{"factory.yaml"},
		},
		{
			name:  "missing definitions",
			files: map[string]string{"factory.yaml": "x", "automations/a/notes.txt": "x", "scorers/s/scorer.yaml": "x", "benchmarks/b/tasks/t.yaml": "x"},
			want: []string{
				"tree.definition-missing automations/a", "tree.unexpected-file automations/a/notes.txt",
				"tree.definition-missing benchmarks/b",
				"tree.definition-missing scorers/s", "tree.unexpected-file scorers/s/scorer.yaml",
			},
			paths: []string{"benchmarks/b/tasks/t.yaml", "factory.yaml"},
		},
		{
			name:  "stage prompts are recorded without warnings",
			files: map[string]string{"factory.yaml": "x", "stages/a.md": "x", "stages/deep/b.txt": "x"},
			paths: []string{"factory.yaml", "stages/a.md", "stages/deep/b.txt"},
		},
		{
			name:  "no factory at all",
			files: map[string]string{"workers/f/worker.md": "x"},
			want:  []string{"tree.factory-missing factory.yaml"},
			paths: []string{"workers/f/worker.md"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			root := t.TempDir()
			write(t, root, tt.files)
			inv, ds := discover(t, root)
			if got := codes(ds); !slices.Equal(got, tt.want) {
				t.Errorf("diagnostics:\n got %q\nwant %q\n%s", got, tt.want, renderDiags(t, ds))
			}
			var paths []string
			for _, e := range inv.Entries {
				paths = append(paths, e.Path)
			}
			if !slices.Equal(paths, tt.paths) {
				t.Errorf("entries:\n got %q\nwant %q", paths, tt.paths)
			}
		})
	}
}

func TestDiscoverSymlinkListAndRoot(t *testing.T) {
	base := t.TempDir()
	write(t, base, map[string]string{
		"real/factory.yaml": "x", "real/real.yaml": "x", "real/runners/a.yaml": "->../real.yaml",
		"real/workers/f/worker.md": "x",
	})
	link := filepath.Join(base, "link")
	if err := os.Symlink("real", link); err != nil {
		t.Fatal(err)
	}
	inv, ds := discover(t, link) // the root itself may be a symlink
	if want := []string{"runners/a.yaml"}; !slices.Equal(inv.Symlinks, want) {
		t.Errorf("Symlinks = %q, want %q", inv.Symlinks, want)
	}
	if len(inv.Entries) != 2 || len(ds) != 1 {
		t.Errorf("entries = %d, diagnostics = %q", len(inv.Entries), codes(ds))
	}
	if want, _ := filepath.EvalSymlinks(filepath.Join(base, "real")); inv.Root != want {
		t.Errorf("Root = %q, want %q", inv.Root, want)
	}
}

func TestDiscoverFactoryYMLHint(t *testing.T) {
	root := t.TempDir()
	write(t, root, map[string]string{"factory.yml": "x"})
	_, ds := discover(t, root)
	if len(ds) != 1 || !strings.Contains(ds[0].Hint, "factory.yml") {
		t.Errorf("got %+v", ds)
	}
}

func TestDiscoverErrors(t *testing.T) {
	var c diag.Collector
	root := t.TempDir()
	if _, err := Discover(filepath.Join(root, "missing"), &c); err == nil {
		t.Error("missing root: want error")
	}
	write(t, root, map[string]string{"file": "x"})
	if _, err := Discover(filepath.Join(root, "file"), &c); err == nil {
		t.Error("file root: want error")
	}
	if len(c.Sorted()) != 0 {
		t.Error("I/O errors must not be diagnostics")
	}
}

func TestDiscoverUnreadableDir(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("root ignores directory permissions")
	}
	root := t.TempDir()
	write(t, root, map[string]string{"factory.yaml": "x", "workers/f/worker.md": "x"})
	dir := filepath.Join(root, "workers")
	if err := os.Chmod(dir, 0o000); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(dir, 0o755) })
	var c diag.Collector
	if _, err := Discover(root, &c); err == nil {
		t.Error("want an error for an unreadable directory")
	}
}
