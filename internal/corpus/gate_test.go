package corpus_test

import (
	"bytes"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/ringmaster217/fctl/internal/corpus"
	"github.com/ringmaster217/fctl/internal/golden"
	"github.com/ringmaster217/fctl/pkg/diag"
	"github.com/ringmaster217/fctl/pkg/validate"
)

const (
	root         = "../../testdata/factories"
	upstreamFile = "../../pkg/spec/schemas/0.2.0/UPSTREAM"
	expectedFile = "expected.txt"
)

// trees returns the tree directories of one corpus group. Only directories and
// a README.md may sit at a group's root.
func trees(t *testing.T, group string) []string {
	t.Helper()
	ents, err := os.ReadDir(filepath.Join(root, group))
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, e := range ents {
		switch {
		case e.IsDir():
			out = append(out, e.Name())
		case e.Name() == "README.md":
		default:
			t.Errorf("%s/%s: only tree directories and README.md belong at a group root", group, e.Name())
		}
	}
	if len(out) == 0 {
		t.Fatalf("%s has no trees", group)
	}
	return out
}

func render(t *testing.T, ds []diag.Diagnostic) []byte {
	t.Helper()
	var b bytes.Buffer
	if err := diag.WriteText(&b, ds); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

// TestCorpusInvalid runs the full validation pipeline over every invalid/<code>/
// tree. It is the only writer of expected.txt (regenerate with
// `make update-golden`, then review the diff).
func TestCorpusInvalid(t *testing.T) {
	for _, name := range trees(t, "invalid") {
		t.Run(name, func(t *testing.T) {
			dir := filepath.Join(root, "invalid", name)
			code := diag.Code(name)
			if _, ok := diag.Lookup(code); !ok {
				t.Fatalf("directory name %q is not a registered code", name)
			}
			r, err := validate.Run(dir)
			if err != nil {
				t.Fatal(err)
			}
			extras, err := corpus.ExtraCodes(dir)
			if err != nil {
				t.Fatal(err)
			}
			for _, p := range corpus.Check(code, extras, corpus.Codes(r.Diagnostics)) {
				t.Error(p)
			}
			golden.Assert(t, filepath.Join(dir, expectedFile), render(t, r.Diagnostics))
		})
	}
}

// TestCorpusValid runs the full pipeline over valid/ and spec-examples/: no
// errors, and only the warnings listed in extra-codes.txt.
func TestCorpusValid(t *testing.T) {
	for _, group := range []string{"valid", "spec-examples"} {
		for _, name := range trees(t, group) {
			t.Run(group+"/"+name, func(t *testing.T) {
				dir := filepath.Join(root, group, name)
				if _, err := os.Stat(filepath.Join(dir, expectedFile)); err == nil {
					t.Errorf("valid trees have no %s; an invalid tree belongs in invalid/<code>/", expectedFile)
				}
				r, err := validate.Run(dir)
				if err != nil {
					t.Fatal(err)
				}
				if r.Summary.Errors != 0 {
					t.Errorf("errors:\n%s", render(t, r.Diagnostics))
				}
				extras, err := corpus.ExtraCodes(dir)
				if err != nil {
					t.Fatal(err)
				}
				for _, p := range corpus.Check("", extras, corpus.Codes(r.Diagnostics)) {
					t.Error(p)
				}
			})
		}
	}
}

// TestCoverageGate is M0's exit condition (plan_m0.md T16): every code in the
// diag registry has an invalid/<code>/ fixture whose expected.txt reports it,
// and every invalid/ directory names a registered code. There is no exemption
// list. A code that no factory tree can produce must not be registered (I/O
// failures are Go errors, exit 2, not codes). Warning codes are covered the
// same way as errors.
func TestCoverageGate(t *testing.T) {
	infos := diag.Codes()
	if len(infos) == 0 {
		t.Fatal("the code registry is empty")
	}
	have := map[string]bool{}
	for _, n := range trees(t, "invalid") {
		have[n] = true
	}
	registered := map[string]bool{}
	for _, info := range infos {
		code := string(info.Code)
		registered[code] = true
		if !have[code] {
			t.Errorf("code %s (%s, %q) has no fixture: add testdata/factories/invalid/%s/ (a valid factory except for this fault) and run make update-golden", code, info.Severity, info.Summary, code)
			continue
		}
		data, err := os.ReadFile(filepath.Join(root, "invalid", code, expectedFile))
		if err != nil {
			t.Errorf("code %s: %v", code, err)
			continue
		}
		if !strings.Contains(string(data), "["+code+"]") {
			t.Errorf("invalid/%s/%s does not report %s", code, expectedFile, code)
		}
	}
	for n := range have {
		if !registered[n] {
			t.Errorf("invalid/%s names no registered code: rename it to the code it tests, or register the code in pkg/diag/codes.go", n)
		}
	}
}

// TestCorpusLayout allows only README.md and the three groups at the corpus
// root; trees (via trees) enforces the group roots.
func TestCorpusLayout(t *testing.T) {
	ents, err := os.ReadDir(root)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]bool{"README.md": true, "invalid": true, "spec-examples": true, "valid": true}
	for _, e := range ents {
		if !want[e.Name()] {
			t.Errorf("%s: not allowed at the corpus root", e.Name())
		}
		delete(want, e.Name())
	}
	for n := range want {
		t.Errorf("%s is missing from the corpus root", n)
	}
	for _, g := range []string{"valid", "invalid", "spec-examples"} {
		trees(t, g)
	}
}

var (
	commitRE   = regexp.MustCompile(`(?m)^commit: ([0-9a-f]{40})$`)
	linesRE    = regexp.MustCompile(`lines \d+-\d+`)
	upstreamRE = regexp.MustCompile("`(README\\.md|docs/[a-z-]+\\.md)`")
)

// TestSpecExampleSources ties every spec-examples tree to the upstream commit
// recorded in the vendored schemas' UPSTREAM file. Refreshing the schemas
// (scripts/sync-schemas.sh) changes that commit and fails this test until the
// examples are re-checked against the new upstream docs and their READMEs are
// updated. That is intended.
func TestSpecExampleSources(t *testing.T) {
	up, err := os.ReadFile(upstreamFile)
	if err != nil {
		t.Fatal(err)
	}
	m := commitRE.FindSubmatch(up)
	if m == nil {
		t.Fatalf("%s has no commit line", upstreamFile)
	}
	commit := string(m[1])
	idx, err := os.ReadFile(filepath.Join(root, "spec-examples", "README.md"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(idx), commit) {
		t.Errorf("spec-examples/README.md does not cite commit %s", commit)
	}
	for _, name := range trees(t, "spec-examples") {
		if !strings.Contains(string(idx), "`"+name+"`") {
			t.Errorf("spec-examples/README.md does not list tree `%s`", name)
		}
		data, err := os.ReadFile(filepath.Join(root, "spec-examples", name, "README.md"))
		if err != nil {
			t.Errorf("%s: %v", name, err)
			continue
		}
		s := string(data)
		if !strings.Contains(s, commit) {
			t.Errorf("%s/README.md does not cite commit %s", name, commit)
		}
		if !linesRE.MatchString(s) {
			t.Errorf("%s/README.md has no \"lines <a>-<b>\"", name)
		}
		if !upstreamRE.MatchString(s) {
			t.Errorf("%s/README.md does not name the upstream file in backticks", name)
		}
	}
}
