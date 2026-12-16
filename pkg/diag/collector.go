package diag

import (
	"cmp"
	"fmt"
	"slices"
	"strings"
	"sync"
)

// Collector records diagnostics from every validation stage so that one run
// reports every problem instead of stopping at the first. It is safe for
// concurrent use.
type Collector struct {
	mu sync.Mutex
	ds []Diagnostic
}

// Add records d. The severity is taken from the code's registry entry and any
// value in d is overwritten. Backslashes in File become slashes. Add panics if
// the code is not registered or the message is empty, since both are
// programming errors that would make the fixture coverage gate meaningless.
func (c *Collector) Add(d Diagnostic) {
	info, ok := Lookup(d.Code)
	if !ok {
		panic(fmt.Sprintf("diag: unregistered code %q", d.Code))
	}
	if strings.TrimSpace(d.Message) == "" {
		panic(fmt.Sprintf("diag: empty message for code %q", d.Code))
	}
	d.Severity = info.Severity
	d.File = strings.ReplaceAll(d.File, `\`, "/")
	c.mu.Lock()
	c.ds = append(c.ds, d)
	c.mu.Unlock()
}

// Addf records a diagnostic with a formatted message and no hint.
func (c *Collector) Addf(code Code, pos Pos, format string, args ...any) {
	c.Add(Diagnostic{Code: code, Pos: pos, Message: fmt.Sprintf(format, args...)})
}

// Sorted returns a copy of the diagnostics ordered by file, line, column,
// code and message. Diagnostics with no file sort first.
func (c *Collector) Sorted() []Diagnostic {
	c.mu.Lock()
	out := slices.Clone(c.ds)
	c.mu.Unlock()
	slices.SortStableFunc(out, func(a, b Diagnostic) int {
		return cmp.Or(
			strings.Compare(a.File, b.File),
			cmp.Compare(a.Line, b.Line),
			cmp.Compare(a.Column, b.Column),
			strings.Compare(string(a.Code), string(b.Code)),
			strings.Compare(a.Message, b.Message),
		)
	})
	return out
}

// Counts returns the number of error and warning diagnostics.
func (c *Collector) Counts() (errors, warnings int) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, d := range c.ds {
		switch d.Severity {
		case Error:
			errors++
		case Warning:
			warnings++
		}
	}
	return errors, warnings
}

// HasErrors reports whether any error-severity diagnostic was recorded.
func (c *Collector) HasErrors() bool {
	errs, _ := c.Counts()
	return errs > 0
}
