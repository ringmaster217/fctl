package diag

import "fmt"

// Severity says whether a diagnostic fails validation.
type Severity int

// The severities. The zero value is invalid on purpose, so a Diagnostic that
// bypassed the registry is easy to spot.
const (
	Error Severity = iota + 1
	Warning
)

// String returns "error" or "warning".
func (s Severity) String() string {
	switch s {
	case Error:
		return "error"
	case Warning:
		return "warning"
	}
	return fmt.Sprintf("severity(%d)", int(s))
}

// MarshalText implements encoding.TextMarshaler, so JSON shows "error" or "warning".
func (s Severity) MarshalText() ([]byte, error) {
	switch s {
	case Error, Warning:
		return []byte(s.String()), nil
	}
	return nil, fmt.Errorf("diag: invalid severity %d", int(s))
}

// Code is a stable diagnostic ID such as "blueprint.end-unreachable".
type Code string

// Pos locates a diagnostic. Every field is optional.
type Pos struct {
	// File is a slash-separated path relative to the factory root. Empty
	// means the problem concerns the factory as a whole.
	File string `json:"file,omitempty"`
	// Line and Column are 1-based. Zero means unknown.
	Line   int `json:"line,omitempty"`
	Column int `json:"column,omitempty"`
	// Pointer is an RFC 6901 JSON pointer into the document. Empty means none.
	Pointer string `json:"pointer,omitempty"`
}

// Diagnostic is one problem found while loading or validating a factory.
type Diagnostic struct {
	Severity Severity `json:"severity"`
	Code     Code     `json:"code"`
	Pos
	Message string `json:"message"`
	// Hint is an optional suggestion for fixing the problem.
	Hint string `json:"hint,omitempty"`
}
