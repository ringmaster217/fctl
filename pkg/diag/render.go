package diag

import (
	"encoding/json"
	"fmt"
	"io"
	"strings"
)

// WriteText renders ds, one per entry, in the order given:
//
//	path:line:col: error[code]: message
//	  hint: optional hint
//
// The location shrinks as information is missing: file:line:col, file:line,
// file#pointer (only when the line is unknown), file, or nothing for a
// diagnostic about the factory as a whole. Continuation lines of a multi-line
// message are indented two spaces. An empty list writes nothing.
func WriteText(w io.Writer, ds []Diagnostic) error {
	var b strings.Builder
	for _, d := range ds {
		if loc := location(d.Pos); loc != "" {
			b.WriteString(loc)
			b.WriteString(": ")
		}
		fmt.Fprintf(&b, "%s[%s]: %s\n", d.Severity, d.Code, indentRest(d.Message, "  "))
		if d.Hint != "" {
			fmt.Fprintf(&b, "  hint: %s\n", indentRest(d.Hint, "        "))
		}
	}
	_, err := io.WriteString(w, b.String())
	return err
}

func location(p Pos) string {
	switch {
	case p.File == "":
		return ""
	case p.Line > 0 && p.Column > 0:
		return fmt.Sprintf("%s:%d:%d", p.File, p.Line, p.Column)
	case p.Line > 0:
		return fmt.Sprintf("%s:%d", p.File, p.Line)
	case p.Pointer != "":
		return p.File + "#" + p.Pointer
	}
	return p.File
}

// indentRest prefixes every line after the first with indent.
func indentRest(s, indent string) string {
	return strings.ReplaceAll(strings.TrimRight(s, "\n"), "\n", "\n"+indent)
}

// WriteJSON renders ds as {"diagnostics": [...]}, indented two spaces, with a
// trailing newline. An empty list renders as [], never null.
func WriteJSON(w io.Writer, ds []Diagnostic) error {
	if ds == nil {
		ds = []Diagnostic{}
	}
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	return enc.Encode(struct {
		Diagnostics []Diagnostic `json:"diagnostics"`
	}{ds})
}
