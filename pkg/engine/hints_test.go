package engine

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"unicode"

	"github.com/ringmaster217/fctl/pkg/fault"
)

// reasonConstants returns the values of every string constant named
// Reason* in the packages whose run failures end up in store.Run.Reason.
func reasonConstants(t *testing.T) []string {
	t.Helper()
	var out []string
	for _, dir := range []string{".", "../blueprint/walk", "../store"} {
		files, err := filepath.Glob(filepath.Join(dir, "*.go"))
		if err != nil {
			t.Fatal(err)
		}
		for _, name := range files {
			if !strings.HasSuffix(name, "_test.go") {
				out = append(out, reasonsIn(t, name)...)
			}
		}
	}
	slices.Sort(out)
	return slices.Compact(out)
}

// reasonsIn returns the values of the Reason* string constants in a file.
func reasonsIn(t *testing.T, name string) []string {
	t.Helper()
	f, err := parser.ParseFile(token.NewFileSet(), name, nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, d := range f.Decls {
		gd, ok := d.(*ast.GenDecl)
		if !ok || gd.Tok != token.CONST {
			continue
		}
		for _, sp := range gd.Specs {
			vs := sp.(*ast.ValueSpec)
			for i, n := range vs.Names {
				if !strings.HasPrefix(n.Name, "Reason") || i >= len(vs.Values) {
					continue
				}
				if lit, ok := vs.Values[i].(*ast.BasicLit); ok && lit.Kind == token.STRING {
					v, _ := strconv.Unquote(lit.Value)
					out = append(out, v)
				}
			}
		}
	}
	return out
}

// slug is the GitHub anchor of a Markdown heading.
func slug(heading string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(heading) {
		switch {
		case unicode.IsLetter(r) || unicode.IsDigit(r) || r == '-' || r == '_':
			b.WriteRune(r)
		case r == ' ':
			b.WriteByte('-')
		}
	}
	return b.String()
}

// TestTroubleshootingCoverage fails when a run failure reason or an
// environment error code has no hint or no section in
// docs/troubleshooting.md.
func TestTroubleshootingCoverage(t *testing.T) {
	data, err := os.ReadFile(filepath.Join("..", "..", fault.DocsPage))
	if err != nil {
		t.Fatal(err)
	}
	sections := map[string]bool{}
	for line := range strings.SplitSeq(string(data), "\n") {
		if h, ok := strings.CutPrefix(line, "### "); ok {
			sections[slug(h)] = true
		}
	}
	reasons := reasonConstants(t)
	if len(reasons) < 15 {
		t.Fatalf("found only %d reason constants: %v", len(reasons), reasons)
	}
	for _, r := range reasons {
		if _, ok := reasonHints[r]; !ok {
			t.Errorf("reason %q has no hint in reasonHints", r)
		}
		if !sections[r] {
			t.Errorf("reason %q has no section in %s", r, fault.DocsPage)
		}
	}
	for r := range reasonHints {
		if !slices.Contains(reasons, r) {
			t.Errorf("reasonHints has %q, which is no Reason constant", r)
		}
	}
	for _, c := range fault.Codes() {
		if !sections[c] {
			t.Errorf("environment error %q has no section in %s", c, fault.DocsPage)
		}
	}
}
