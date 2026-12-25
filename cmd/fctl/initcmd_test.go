package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/ringmaster217/fctl/internal/golden"
	"github.com/ringmaster217/fctl/pkg/validate"
)

var initFiles = []string{"factory.yaml", "workers/foreman/worker.md", "runners/linux.yaml", "AGENTS.md", "CLAUDE.md"}

// initGoldenAbs is the golden tree as an absolute path, so tests that change
// directory can still read it.
var initGoldenAbs = func() string {
	p, err := filepath.Abs(initGoldenTree)
	if err != nil {
		panic(err)
	}
	return p
}()

// initDir returns a path for a not yet existing factory directory, with
// symlinks in its parent resolved so scrubbed paths match.
func initDir(t *testing.T) string {
	t.Helper()
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return filepath.Join(base, "f")
}

func scrub(out, dir string) string { return strings.ReplaceAll(out, dir, "$DIR") }

func put(t *testing.T, dir, rel, content string) {
	t.Helper()
	p := filepath.Join(dir, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func read(t *testing.T, p string) string {
	t.Helper()
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func exists(dir, rel string) bool {
	_, err := os.Lstat(filepath.Join(dir, filepath.FromSlash(rel)))
	return err == nil
}

// assertGeneratedFiles checks every file equals the renderer's goldens.
func assertGeneratedFiles(t *testing.T, dir string) {
	t.Helper()
	assertFiles(t, dir, initFiles)
}

// assertFiles checks files equal the renderer's goldens.
func assertFiles(t *testing.T, dir string, files []string) {
	t.Helper()
	for _, f := range files {
		want := read(t, filepath.Join(initGoldenAbs, filepath.FromSlash(f)))
		if got := read(t, filepath.Join(dir, filepath.FromSlash(f))); got != want {
			t.Errorf("%s differs from the golden tree:\n%s", f, got)
		}
	}
}

func checkInitGolden(t *testing.T, stream, got, file, dir string) {
	t.Helper()
	if file == "" {
		if got != "" {
			t.Errorf("%s = %q, want empty", stream, got)
		}
		return
	}
	got = scrub(got, dir)
	golden.Assert(t, filepath.Join("testdata", "init", file), []byte(got))
	if strings.HasSuffix(file, ".json") && !json.Valid([]byte(got)) {
		t.Errorf("%s is not JSON:\n%s", stream, got)
	}
}

func TestInitGolden(t *testing.T) {
	const manifest = "factory.yaml"
	tests := []struct {
		name   string
		setup  func(t *testing.T, dir string)
		args   []string // after $DIR
		pre    []string // global args before the command
		exit   int
		stdout string
		stderr string
		check  func(t *testing.T, dir string)
	}{
		{
			name: "created", args: []string{"--repo", "acme/widgets"}, exit: 0, stdout: "created.txt",
			check: func(t *testing.T, dir string) {
				assertGeneratedFiles(t, dir)
				code, out, errOut := runValidate(t, "validate", "--strict", "--factory", dir)
				if code != 0 || out != "valid: 0 errors, 0 warnings in 3 files\n" || errOut != "" {
					t.Errorf("validate --strict: code=%d stdout=%q stderr=%q", code, out, errOut)
				}
				r, err := validate.Run(dir)
				if err != nil || r.Summary != (validate.Summary{Files: 3}) {
					t.Errorf("validate.Run: %+v, %v", r, err)
				}
			},
		},
		{
			name: "created json", pre: []string{"--output", "json"}, args: []string{"--repo", "acme/widgets"},
			exit: 0, stdout: "created.json",
			check: func(t *testing.T, dir string) { assertGeneratedFiles(t, dir) },
		},
		{
			name:  "refused",
			setup: func(t *testing.T, dir string) { put(t, dir, manifest, "keep me\n") },
			args:  []string{"--repo", "acme/widgets"}, exit: 1, stderr: "refused.stderr",
			check: func(t *testing.T, dir string) {
				if read(t, filepath.Join(dir, manifest)) != "keep me\n" || exists(dir, "workers") || exists(dir, "runners") {
					t.Error("a refused init changed the directory")
				}
			},
		},
		{
			name:  "refused json",
			setup: func(t *testing.T, dir string) { put(t, dir, manifest, "keep me\n") },
			pre:   []string{"--output", "json"}, args: []string{"--repo", "acme/widgets"}, exit: 1, stdout: "refused.json",
		},
		{
			name: "refused two",
			setup: func(t *testing.T, dir string) {
				put(t, dir, manifest, "keep me\n")
				put(t, dir, "runners/linux.yaml", "keep me too\n")
			},
			args: []string{"--repo", "acme/widgets"}, exit: 1, stderr: "refused-two.stderr",
			check: func(t *testing.T, dir string) {
				if read(t, filepath.Join(dir, manifest)) != "keep me\n" || exists(dir, "workers") {
					t.Error("a refused init changed the directory")
				}
			},
		},
		{
			name: "symlink",
			setup: func(t *testing.T, dir string) {
				put(t, dir, "elsewhere.txt", "target\n")
				if err := os.Symlink("elsewhere.txt", filepath.Join(dir, manifest)); err != nil {
					t.Skipf("symlinks unavailable: %v", err)
				}
			},
			args: []string{"--repo", "acme/widgets", "--force"}, exit: 1, stderr: "symlink.stderr",
			check: func(t *testing.T, dir string) {
				if read(t, filepath.Join(dir, "elsewhere.txt")) != "target\n" || exists(dir, "workers") {
					t.Error("a refused init changed the directory")
				}
			},
		},
		{
			name:  "parent not dir",
			setup: func(t *testing.T, dir string) { put(t, dir, "workers", "a file\n") },
			args:  []string{"--repo", "acme/widgets", "--force"}, exit: 1, stderr: "parent-file.stderr",
			check: func(t *testing.T, dir string) {
				if read(t, filepath.Join(dir, "workers")) != "a file\n" || exists(dir, manifest) || exists(dir, "runners") {
					t.Error("a refused init changed the directory")
				}
			},
		},
		{
			name: "forced",
			setup: func(t *testing.T, dir string) {
				for _, f := range initFiles {
					put(t, dir, f, "junk\n")
				}
				put(t, dir, "README.md", "readme\n")
			},
			args: []string{"--repo", "acme/widgets", "--force"}, exit: 0, stdout: "forced.txt",
			check: func(t *testing.T, dir string) {
				assertFiles(t, dir, initFiles[:3])
				for _, f := range initFiles[3:] {
					if read(t, filepath.Join(dir, f)) != "junk\n" {
						t.Errorf("--force changed %s", f)
					}
				}
				if read(t, filepath.Join(dir, "README.md")) != "readme\n" {
					t.Error("README.md changed")
				}
			},
		},
		{
			name: "forced, invalid result",
			setup: func(t *testing.T, dir string) {
				put(t, dir, "workers/second/worker.md", "---\nworkerRole: foreman\n---\nSecond.\n")
			},
			args: []string{"--repo", "acme/widgets"}, exit: 1, stdout: "merged-invalid.txt",
			check: func(t *testing.T, dir string) { assertGeneratedFiles(t, dir) },
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := initDir(t)
			if tt.setup != nil {
				if err := os.MkdirAll(dir, 0o755); err != nil {
					t.Fatal(err)
				}
				tt.setup(t, dir)
			}
			args := append(append(append([]string{}, tt.pre...), "init", dir), tt.args...)
			code, stdout, stderr := runValidate(t, args...)
			if code != tt.exit {
				t.Errorf("exit code = %d, want %d\nstdout: %s\nstderr: %s", code, tt.exit, stdout, stderr)
			}
			checkInitGolden(t, "stdout", stdout, tt.stdout, dir)
			checkInitGolden(t, "stderr", stderr, tt.stderr, dir)
			if tt.check != nil {
				tt.check(t, dir)
			}
		})
	}
}

func TestInitForcedSaysOverwrote(t *testing.T) {
	dir := initDir(t)
	for _, f := range initFiles {
		put(t, dir, f, "junk\n")
	}
	_, out, _ := runValidate(t, "init", dir, "--repo", "acme/widgets", "--force")
	if strings.Count(out, "overwrote ") != 3 || strings.Contains(out, "created ") {
		t.Errorf("stdout:\n%s", out)
	}
}

func TestInitDefaultDirIsCwd(t *testing.T) {
	dir := initDir(t)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Chdir(dir)
	if code, out, errOut := runValidate(t, "init", "--repo", "acme/widgets"); code != 0 {
		t.Fatalf("code=%d stdout=%q stderr=%q", code, out, errOut)
	}
	assertGeneratedFiles(t, dir)
}

func TestInitFactoryFlag(t *testing.T) {
	dir := initDir(t)
	if code, out, errOut := runValidate(t, "init", "--factory", dir, "--repo", "acme/widgets"); code != 0 {
		t.Fatalf("code=%d stdout=%q stderr=%q", code, out, errOut)
	}
	assertGeneratedFiles(t, dir)
}

func TestInitNameFlag(t *testing.T) {
	dir := initDir(t)
	if code, _, errOut := runValidate(t, "init", dir, "--repo", "acme/widgets", "--name", "  Hello: World  "); code != 0 {
		t.Fatalf("code=%d stderr=%q", code, errOut)
	}
	if got := read(t, filepath.Join(dir, "factory.yaml")); !strings.Contains(got, "\nname: 'Hello: World'\n") {
		t.Errorf("factory.yaml:\n%s", got)
	}
}

// TestInitDoesNotWalkUp: init in a subdirectory of a factory must not target
// (or overwrite) the parent factory.
func TestInitDoesNotWalkUp(t *testing.T) {
	root := initDir(t)
	if code, _, errOut := runValidate(t, "init", root, "--repo", "acme/widgets"); code != 0 {
		t.Fatalf("code=%d stderr=%q", code, errOut)
	}
	before := read(t, filepath.Join(root, "factory.yaml"))
	sub := filepath.Join(root, "sub")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Chdir(sub)
	if code, _, errOut := runValidate(t, "init", "--repo", "acme/other", "--force"); code != 0 {
		t.Fatalf("code=%d stderr=%q", code, errOut)
	}
	if !exists(sub, "factory.yaml") || read(t, filepath.Join(root, "factory.yaml")) != before {
		t.Error("init did not stay in the current directory")
	}
}

func TestInitCreatesMissingParents(t *testing.T) {
	dir := filepath.Join(initDir(t), "a", "b", "c")
	if code, _, errOut := runValidate(t, "init", dir, "--repo", "acme/widgets"); code != 0 {
		t.Fatalf("code=%d stderr=%q", code, errOut)
	}
	assertGeneratedFiles(t, dir)
}

func TestInitUsageErrors(t *testing.T) {
	dir := initDir(t)
	file := filepath.Join(t.TempDir(), "afile")
	if err := os.WriteFile(file, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	tests := []struct {
		name string
		args []string
		want string
	}{
		{"no repo", []string{"init", dir}, `required flag(s) "repo" not set`},
		{"bad repo", []string{"init", dir, "--repo", "acme"}, `invalid --repo "acme"`},
		{"blank name", []string{"init", dir, "--repo", "a/b", "--name", "  "}, "invalid --name: must not be blank"},
		{"dir and --factory", []string{"init", dir, "--factory", dir, "--repo", "a/b"}, "either as an argument or with --factory, not both"},
		{"two args", []string{"init", dir, dir, "--repo", "a/b"}, "accepts at most 1 arg"},
		{"empty dir", []string{"init", "", "--repo", "a/b"}, "must not be empty"},
		{"target is a file", []string{"init", file, "--repo", "a/b"}, "is not a directory"},
		{"json bad repo", []string{"--output", "json", "init", dir, "--repo", "a"}, `{"error":"invalid --repo \"a\"`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			code, stdout, stderr := runValidate(t, tt.args...)
			if code != 2 || stdout != "" || !strings.Contains(stderr, tt.want) {
				t.Errorf("code=%d stdout=%q stderr=%q, want exit 2 and %q", code, stdout, stderr, tt.want)
			}
			if exists(dir, "factory.yaml") {
				t.Error("a usage error wrote files")
			}
		})
	}
}

func TestInitFlagsAreLocal(t *testing.T) {
	for _, args := range [][]string{{"--repo", "a/b"}, {"--name", "x"}, {"--force"}} {
		if code, _, _ := runValidate(t, args...); code != 2 {
			t.Errorf("fctl %v: exit code = %d, want 2", args, code)
		}
	}
}

func TestInitPermissions(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX modes")
	}
	dir := initDir(t)
	if code, _, errOut := runValidate(t, "init", dir, "--repo", "acme/widgets"); code != 0 {
		t.Fatalf("code=%d stderr=%q", code, errOut)
	}
	for _, f := range initFiles {
		fi, err := os.Stat(filepath.Join(dir, filepath.FromSlash(f)))
		if err != nil {
			t.Fatal(err)
		}
		if p := fi.Mode().Perm(); p&0o111 != 0 || p&0o600 != 0o600 {
			t.Errorf("%s mode = %v", f, p)
		}
	}
	for _, d := range []string{"", "workers", "workers/foreman", "runners"} {
		fi, err := os.Stat(filepath.Join(dir, d))
		if err != nil {
			t.Fatal(err)
		}
		if fi.Mode().Perm()&0o700 != 0o700 {
			t.Errorf("%q mode = %v", d, fi.Mode().Perm())
		}
	}
}

func TestInitJSONShape(t *testing.T) {
	dir := initDir(t)
	_, out, _ := runValidate(t, "--output", "json", "init", dir, "--repo", "acme/widgets")
	var rep map[string]any
	if err := json.Unmarshal([]byte(out), &rep); err != nil {
		t.Fatal(err)
	}
	for _, k := range []string{"dir", "repository", "name", "force", "files", "conflicts", "summary", "diagnostics"} {
		if v, ok := rep[k]; !ok || v == nil {
			t.Errorf("key %q missing or null", k)
		}
	}
	if _, ok := rep["reason"]; ok {
		t.Error("reason present on success")
	}
}

// TestInitDocExamples keeps docs/init.md in step with the generated goldens.
// TestInitKeepsAgentFiles checks init leaves a user's agent files alone,
// with and without --force.
func TestInitKeepsAgentFiles(t *testing.T) {
	for _, args := range [][]string{{"--repo", "acme/widgets"}, {"--repo", "acme/widgets", "--force"}} {
		dir := t.TempDir()
		put(t, dir, "AGENTS.md", "mine\n")
		code, out, errOut := runIn(t, "", append([]string{"init", dir}, args...)...)
		if code != 0 || errOut != "" || !strings.Contains(out, "kept AGENTS.md") || !strings.Contains(out, "created CLAUDE.md") {
			t.Errorf("init %v: code=%d stdout=%q stderr=%q", args, code, out, errOut)
		}
		if got := read(t, filepath.Join(dir, "AGENTS.md")); got != "mine\n" {
			t.Errorf("init %v replaced AGENTS.md: %q", args, got)
		}
	}
}

func TestInitDocExamples(t *testing.T) {
	doc := read(t, "../../docs/init.md")
	for _, f := range initFiles {
		want := read(t, filepath.Join(initGoldenTree, filepath.FromSlash(f)))
		if !strings.Contains(doc, want) {
			t.Errorf("docs/init.md does not contain %s verbatim", f)
		}
	}
}

// TestE2EFactoryIsInitOutput keeps testdata/e2e/factory, the factory make e2e
// runs, identical to what fctl init writes for its repository, so the
// end-to-end run always exercises the unedited scaffold.
func TestE2EFactoryIsInitOutput(t *testing.T) {
	const e2e = "../../testdata/e2e/factory"
	dir := t.TempDir()
	if code, _, errs := runIn(t, "", "init", dir, "--repo", "ringmaster217/fctl-e2e-target"); code != 0 {
		t.Fatalf("init: %d %s", code, errs)
	}
	for _, f := range []string{"factory.yaml", "workers/foreman/worker.md", "runners/linux.yaml"} {
		golden.Assert(t, filepath.Join(e2e, f), []byte(read(t, filepath.Join(dir, f))))
	}
}
