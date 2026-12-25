package validate

import (
	"fmt"

	"github.com/ringmaster217/fctl/pkg/diag"
	"github.com/ringmaster217/fctl/pkg/spec"
)

// Result is the outcome of validating one factory tree with Run.
type Result struct {
	// Factory holds every resource that passed parsing and schema validation.
	// It is never nil, but on a failing factory it is partial.
	Factory *spec.Factory
	// Diagnostics is every stage's findings, sorted.
	Diagnostics []diag.Diagnostic
	// Summary counts the diagnostics and the definition files.
	Summary Summary
}

// Summary counts what Run found.
type Summary struct {
	Errors   int `json:"errors"`
	Warnings int `json:"warnings"`
	// Files is the number of definition files discovered (factory.yaml and every
	// worker, automation, runner, webhook, scorer, suite and task file),
	// including files that failed to parse or validate.
	Files int `json:"files"`
}

// String returns "3 errors, 2 warnings in 14 files", singular where a count is 1.
func (s Summary) String() string {
	return plural(s.Errors, "error") + ", " + plural(s.Warnings, "warning") + " in " + plural(s.Files, "file")
}

// Passes reports whether the factory is valid: no errors and, when strict, no warnings.
func (s Summary) Passes(strict bool) bool {
	return s.Errors == 0 && (!strict || s.Warnings == 0)
}

func plural(n int, word string) string {
	if n == 1 {
		return fmt.Sprintf("%d %s", n, word)
	}
	return fmt.Sprintf("%d %ss", n, word)
}

// Run validates the factory tree at root: discover, parse, schema-validate,
// decode, cross-file invariants, fctl v1 policy, network policies, x-fctl. Every stage reports to
// one collector, so one call returns every problem. A file that fails parsing
// or schema validation is left out of the later stages (and references to it
// are not reported as missing), so one mistake gives one diagnostic. The error
// is non-nil only when the tree cannot be read or fctl has an internal bug;
// factory problems are diagnostics.
func Run(root string) (*Result, error) {
	var c diag.Collector
	inv, err := spec.Discover(root, &c)
	if err != nil {
		return nil, err
	}
	docs, err := spec.ParseAll(inv, &c)
	if err != nil {
		return nil, err
	}
	passed, err := Schemas(docs, &c)
	if err != nil {
		return nil, err
	}
	// Decoding cannot fail on schema-valid input; an error here is an fctl bug.
	f, err := spec.Assemble(inv, passed)
	if err != nil {
		return nil, fmt.Errorf("internal error: %w", err)
	}
	Invariants(f, &c)
	Policy(f, &c)
	Network(f, &c)
	if err := XFctl(f, &c); err != nil {
		return nil, err
	}
	files := 0
	for _, e := range inv.Entries {
		if _, ok := e.Kind.SchemaKind(); ok {
			files++
		}
	}
	errs, warns := c.Counts()
	return &Result{Factory: f, Diagnostics: c.Sorted(), Summary: Summary{Errors: errs, Warnings: warns, Files: files}}, nil
}
