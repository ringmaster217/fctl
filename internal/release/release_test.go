// Package release_test checks that the release configuration agrees with
// itself: tool pins, the -ldflags variables, and CHANGELOG.md sections the
// release workflow turns into notes.
package release_test

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
)

const root = "../.."

func read(t *testing.T, name string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(root, name))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func find(t *testing.T, name, pattern string) []string {
	t.Helper()
	var out []string
	for _, m := range regexp.MustCompile(pattern).FindAllStringSubmatch(read(t, name), -1) {
		out = append(out, m[1])
	}
	if len(out) == 0 {
		t.Fatalf("%s: nothing matches %s", name, pattern)
	}
	return out
}

func TestToolPins(t *testing.T) {
	gr := find(t, "Makefile", `GORELEASER_VERSION := (\S+)`)
	if got := find(t, ".github/workflows/release.yml", `(?m)distribution: goreleaser\s+#.*\n\s+version: (\S+)`); !slices.Equal(got, gr) {
		t.Errorf("GoReleaser: Makefile %v, release.yml %v", gr, got)
	}
	lint := find(t, "Makefile", `GOLANGCI_LINT_VERSION := (\S+)`)
	for _, wf := range []string{".github/workflows/ci.yml", ".github/workflows/release.yml"} {
		for _, v := range find(t, wf, `golangci-lint-action@\S+\s+with:\s+version: (\S+)`) {
			if v != lint[0] {
				t.Errorf("golangci-lint: Makefile %s, %s %s", lint[0], wf, v)
			}
		}
	}
}

// TestLdflags checks that every main.X the builds set is a string variable
// of cmd/fctl.
func TestLdflags(t *testing.T) {
	vars := map[string]bool{}
	fset := token.NewFileSet()
	files, err := filepath.Glob(filepath.Join(root, "cmd/fctl/*.go"))
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") {
			continue
		}
		af, err := parser.ParseFile(fset, f, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		for _, d := range af.Decls {
			if g, ok := d.(*ast.GenDecl); ok && g.Tok == token.VAR {
				for _, s := range g.Specs {
					for _, n := range s.(*ast.ValueSpec).Names {
						vars[n.Name] = true
					}
				}
			}
		}
	}
	for _, name := range []string{".goreleaser.yaml", "Makefile"} {
		set := find(t, name, `-X main\.(\w+)=`)
		slices.Sort(set)
		if want := []string{"commit", "date", "version"}; !slices.Equal(set, want) {
			t.Errorf("%s sets %v, want %v", name, set, want)
		}
		for _, v := range set {
			if !vars[v] {
				t.Errorf("%s sets main.%s, which cmd/fctl does not declare", name, v)
			}
		}
	}
}

// TestChangelog checks that each release section is a version tag and
// that scripts/release-notes.sh extracts it.
func TestChangelog(t *testing.T) {
	tags := find(t, "CHANGELOG.md", `(?m)^## \[([^\]]+)\]`)
	semver := regexp.MustCompile(`^v\d+\.\d+\.\d+(-rc\.\d+)?$`)
	for _, tag := range tags {
		if !semver.MatchString(tag) {
			t.Errorf("section %q is not a release tag (vX.Y.Z or vX.Y.Z-rc.N)", tag)
		}
		cmd := exec.Command("sh", "scripts/release-notes.sh", tag)
		cmd.Dir = root
		out, err := cmd.Output()
		if err != nil || len(strings.TrimSpace(string(out))) == 0 || strings.Contains(string(out), "\n## ") {
			t.Errorf("notes for %s: %v\n%s", tag, err, out)
		}
	}
	cmd := exec.Command("sh", "scripts/release-notes.sh", "v0.0.0-none")
	cmd.Dir = root
	if err := cmd.Run(); err == nil {
		t.Error("release-notes.sh succeeded for a tag with no section")
	}
}
