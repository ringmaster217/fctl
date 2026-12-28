package backlog

import (
	"strings"
	"testing"

	"github.com/ringmaster217/fctl/pkg/events"
)

func TestGateComment(t *testing.T) {
	got := GateComment(Gate{Source: Source{RunID: "r1"}, Name: "open-questions", Attempt: 3, Prompt: "Decide.",
		Questions: []events.Question{{Question: "Which?"}, {Question: "Why?"}},
		Summary:   "The summary.",
		Files: []File{
			{Name: "plan", Value: "plan.md", Artifact: "003-plan.file-1.md", Text: "x </DETAILS>\n```go\n" + strings.Repeat("code\n", 30000)},
			{Name: "log", Value: "out.log", Artifact: "003-plan.file-2.log", Text: "has ``` inside"},
		},
		PRs: []string{"https://example.com/pull/1"}})
	if len(got) > maxComment {
		t.Fatalf("%d bytes", len(got))
	}
	last := 0
	for _, want := range []string{"Decide.", "1. Which?", "2. Why?", "`/fctl 1: <answer>, 2: <answer>`", "The summary.",
		"x &lt;/details>", "\n```\n\nThe file is cut here", "`003-plan.file-1.md`", "````\nhas ``` inside\n````", "pull/1"} {
		i := strings.Index(got[last:], want)
		if i < 0 {
			t.Fatalf("%q is missing or out of order", want)
		}
		last += i
	}
	if strings.Contains(got, "use your recommendations") || strings.Count(got, "</details>") != 2 {
		t.Errorf("unexpected text")
	}
}

func TestOpenFence(t *testing.T) {
	for text, want := range map[string]string{"a": "", "```\na\n```": "", "~~~~\na": "~~~~", "````\n```\n": "````", "```go\n```\n```": "```"} {
		if got := openFence(text); got != want {
			t.Errorf("openFence(%q) = %q, want %q", text, got, want)
		}
	}
}
