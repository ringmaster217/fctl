// Package corpus reads the per-tree metadata of the fixture corpus in
// testdata/factories, so every package's corpus tests apply the same rules.
//
// The corpus runner (the only writer of invalid/<code>/expected.txt), the
// coverage gate, the layout test and the spec-example source test live in this
// package's gate_test.go.
package corpus

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/ringmaster217/fctl/pkg/diag"
)

// ExtraCodesFile is the optional file in a fixture tree that lists diagnostic
// codes the tree is expected to emit besides its own: for invalid/<code>/
// trees, codes other than <code> that the fault cannot avoid (an automation
// always warns that it will not fire in v1); for valid trees, the warnings it
// emits. One code per line; blank lines and lines starting with # are ignored.
const ExtraCodesFile = "extra-codes.txt"

// ExtraCodes reads dir/extra-codes.txt. A missing file gives nil, nil. An
// unregistered code, a malformed line or a duplicate is an error.
func ExtraCodes(dir string) ([]diag.Code, error) {
	path := filepath.Join(dir, ExtraCodesFile)
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var out []diag.Code
	for i, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		if strings.ContainsAny(line, " \t") {
			return nil, fmt.Errorf("%s:%d: want one code per line, got %q", path, i+1, line)
		}
		code := diag.Code(line)
		if _, ok := diag.Lookup(code); !ok {
			return nil, fmt.Errorf("%s:%d: code %q is not registered", path, i+1, line)
		}
		if slices.Contains(out, code) {
			return nil, fmt.Errorf("%s:%d: code %q is listed twice", path, i+1, line)
		}
		out = append(out, code)
	}
	return out, nil
}

// Codes returns the code of each diagnostic.
func Codes(ds []diag.Diagnostic) []diag.Code {
	out := make([]diag.Code, len(ds))
	for i, d := range ds {
		out[i] = d.Code
	}
	return out
}

// Check compares the codes a tree emitted with what it expects: target (the
// invalid/<code> directory name, or "" for a valid tree) must appear, every
// extra must appear, the target must not be listed as an extra, and no other
// code may appear. It returns one line per problem, or nil.
func Check(target diag.Code, extras, got []diag.Code) []string {
	var problems []string
	if target != "" && slices.Contains(extras, target) {
		problems = append(problems, fmt.Sprintf("target code %s is listed in %s", target, ExtraCodesFile))
	}
	if target != "" && !slices.Contains(got, target) {
		problems = append(problems, fmt.Sprintf("target code %s did not fire", target))
	}
	for _, x := range extras {
		if x != target && !slices.Contains(got, x) {
			problems = append(problems, fmt.Sprintf("code %s is listed in %s but did not fire", x, ExtraCodesFile))
		}
	}
	reported := map[diag.Code]bool{}
	for _, g := range got {
		if g == target || slices.Contains(extras, g) || reported[g] {
			continue
		}
		reported[g] = true
		problems = append(problems, fmt.Sprintf("unexpected code %s", g))
	}
	return problems
}
