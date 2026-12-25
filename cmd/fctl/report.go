package main

import (
	"encoding/json"
	"io"
	"strings"

	"github.com/ringmaster217/fctl/pkg/diag"
	"github.com/ringmaster217/fctl/pkg/validate"
)

// summaryLine is the last line of a text report: the outcome and the counts.
func summaryLine(s validate.Summary, strict bool) string {
	if s.Passes(strict) {
		return "valid: " + s.String()
	}
	line := "invalid: " + s.String()
	if s.Errors == 0 {
		line += " (--strict: warnings fail validation)"
	}
	return line
}

// writeReportText writes the diagnostics, a blank line when there are any,
// and the summary line.
func writeReportText(w io.Writer, r *validate.Result, strict bool) error {
	var b strings.Builder
	if len(r.Diagnostics) > 0 {
		if err := diag.WriteText(&b, r.Diagnostics); err != nil {
			return err
		}
		b.WriteString("\n")
	}
	b.WriteString(summaryLine(r.Summary, strict))
	b.WriteString("\n")
	_, err := io.WriteString(w, b.String())
	return err
}

// jsonSummary is the "summary" object of --output json.
type jsonSummary struct {
	Valid    bool `json:"valid"`
	Strict   bool `json:"strict"`
	Errors   int  `json:"errors"`
	Warnings int  `json:"warnings"`
	Files    int  `json:"files"`
}

// jsonReport is the whole --output json document of fctl validate.
type jsonReport struct {
	Summary     jsonSummary       `json:"summary"`
	Diagnostics []diag.Diagnostic `json:"diagnostics"`
	// Explain is absent without --explain, null when validation failed, and the
	// resolve.Resolution otherwise.
	Explain json.RawMessage `json:"explain,omitempty"`
}

// writeReportJSON writes rep indented two spaces with a trailing newline.
func writeReportJSON(w io.Writer, rep jsonReport) error {
	if rep.Diagnostics == nil {
		rep.Diagnostics = []diag.Diagnostic{}
	}
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	return enc.Encode(rep)
}
