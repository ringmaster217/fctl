package events

import (
	"fmt"
	"strings"
)

// Question is a decision a stage needs from a person. It is written to be
// read by someone who has not seen the run's workspace.
type Question struct {
	Question       string   `json:"question"`
	Context        string   `json:"context,omitempty"`
	Options        []string `json:"options,omitempty"`
	Recommendation string   `json:"recommendation,omitempty"`
}

func mapQuestions(qs []Question, f func(string) string) []Question {
	if qs == nil {
		return nil
	}
	out := make([]Question, len(qs))
	for i, q := range qs {
		q.Question, q.Context, q.Recommendation = f(q.Question), f(q.Context), f(q.Recommendation)
		if q.Options != nil {
			opts := make([]string, len(q.Options))
			for j, o := range q.Options {
				opts[j] = f(o)
			}
			q.Options = opts
		}
		out[i] = q
	}
	return out
}

// MaskQuestions returns a copy of qs with f applied to every string.
func MaskQuestions(qs []Question, f func(string) string) []Question { return mapQuestions(qs, f) }

// FormatQuestions writes qs as a numbered list, which reads both as plain
// text and as Markdown.
func FormatQuestions(qs []Question) string {
	var b strings.Builder
	for i, q := range qs {
		if i > 0 {
			b.WriteString("\n")
		}
		n := fmt.Sprintf("%d. ", i+1)
		pad := strings.Repeat(" ", len(n))
		indent := func(s string) string { return strings.ReplaceAll(strings.TrimSpace(s), "\n", "\n"+pad) }
		b.WriteString(n + indent(q.Question) + "\n")
		if s := strings.TrimSpace(q.Context); s != "" {
			b.WriteString("\n" + pad + indent(s) + "\n")
		}
		if len(q.Options) > 0 {
			b.WriteString("\n")
			for _, o := range q.Options {
				b.WriteString(pad + "- " + strings.ReplaceAll(strings.TrimSpace(o), "\n", "\n"+pad+"  ") + "\n")
			}
		}
		if s := strings.TrimSpace(q.Recommendation); s != "" {
			b.WriteString("\n" + pad + "Recommendation: " + indent(s) + "\n")
		}
	}
	return b.String()
}
