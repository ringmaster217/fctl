package backlog

import (
	"context"
	"fmt"
	"strings"

	"github.com/ringmaster217/fctl/pkg/forge"
)

// ReplyCommand starts a comment that answers a gate.
const ReplyCommand = "/fctl"

// markerPrefix starts every comment fctl writes. It is hidden when GitHub
// renders the comment, and tells fctl's comments from a person's, which may
// be written with the same login.
const markerPrefix = "<!-- fctl:"

// maxComment keeps a comment under GitHub's limit of 65536 characters.
const maxComment = 60 << 10

func fromFctl(body string) bool { return strings.HasPrefix(strings.TrimSpace(body), markerPrefix) }

func comment(marker, text string) string {
	return markerPrefix + marker + " -->\n" + truncate(strings.TrimSpace(text), maxComment)
}

// Source is what a comment speaks for: the run, and the stage and worker
// (agent) it comes from, with the worker's model. Stage is empty for a run
// without a blueprint and before the first stage starts; Model is empty when
// the factory names none.
type Source struct {
	RunID  string
	Stage  string
	Worker string
	Model  string
}

// header is the visible first line of every comment.
func (s Source) header() string {
	out := "**fctl**"
	if s.Stage != "" {
		out += " · stage `" + s.Stage + "`"
	}
	if s.Worker != "" {
		out += " · worker `" + s.Worker + "`"
		if s.Model != "" {
			out += " (`" + s.Model + "`)"
		}
	}
	return out + " · run `" + s.RunID + "`\n\n"
}

// StartedComment says a run claimed the issue.
func StartedComment(src Source) string {
	return comment("started run="+src.RunID, src.header()+"Started work on this issue.")
}

// Gate is an open gate's question.
type Gate struct {
	Source  Source
	Name    string
	Attempt int
	Prompt  string
	Outputs string
	Summary string   // the stage's result summary
	PRs     []string // the pull requests opened so far
}

func gateMarker(runID, gate string, attempt int) string {
	return fmt.Sprintf("gate run=%s gate=%s attempt=%d", runID, gate, attempt)
}

// GateComment asks a gate's question.
func GateComment(g Gate) string {
	var b strings.Builder
	b.WriteString(g.Source.header())
	fmt.Fprintf(&b, "Waiting at gate `%s`.\n\n%s\n", g.Name, strings.TrimSpace(g.Prompt))
	if s := strings.TrimSpace(g.Outputs); s != "" {
		fmt.Fprintf(&b, "\nExpected answer: %s\n", s)
	}
	if s := strings.TrimSpace(g.Summary); s != "" {
		fmt.Fprintf(&b, "\n**Stage result**\n\n%s\n", truncate(s, maxComment/2))
	}
	for _, pr := range g.PRs {
		fmt.Fprintf(&b, "\nPull request so far: %s\n", pr)
	}
	fmt.Fprintf(&b, "\nTo answer, someone with write access comments `%s <answer>`. The next `fctl backlog run` picks it up.", ReplyCommand)
	return comment(gateMarker(g.Source.RunID, g.Name, g.Attempt), b.String())
}

// DoneComment reports a run that succeeded: its pull requests, or else its
// report.
func DoneComment(src Source, prs []string, report, note string) string {
	var b strings.Builder
	b.WriteString(src.header())
	b.WriteString("The run succeeded.\n")
	for _, pr := range prs {
		b.WriteString("\n- " + pr)
	}
	if s := strings.TrimSpace(report); s != "" && len(prs) == 0 {
		b.WriteString("\n" + s)
	}
	if note != "" {
		b.WriteString("\n\n" + note)
	}
	return comment("done run="+src.RunID, b.String())
}

// FailedComment reports a run that failed or was cancelled.
func FailedComment(src Source, label, reason, errText, hint string) string {
	var b strings.Builder
	b.WriteString(src.header())
	b.WriteString("The run did not succeed")
	if reason != "" {
		fmt.Fprintf(&b, " (%s)", reason)
	}
	b.WriteString(".\n")
	if errText != "" {
		fmt.Fprintf(&b, "\n```\n%s\n```\n", truncate(strings.ReplaceAll(errText, "```", "'''"), maxComment/2))
	}
	if hint != "" {
		b.WriteString("\n" + hint + "\n")
	}
	fmt.Fprintf(&b, "\nRemove the `%s` label to queue the issue again.", StatusLabel(label, Failed))
	return comment("failed run="+src.RunID, b.String())
}

// Reply returns the answer to a run's open gate: the first comment after the
// gate's latest question that starts with /fctl and was written by someone
// who can write to the repository.
func Reply(ctx context.Context, f forge.Issues, ref Ref, runID, gate string, attempt int) (string, bool, error) {
	cs, err := f.IssueComments(ctx, ref.Owner, ref.Name, ref.Number)
	if err != nil {
		return "", false, err
	}
	writer := writers(ctx, f, ref.Owner, ref.Name)
	question := markerPrefix + gateMarker(runID, gate, attempt) + " -->"
	asked := -1
	for i, c := range cs {
		if !strings.HasPrefix(c.Body, question) {
			continue
		}
		ok, err := writer(c.Author)
		if err != nil {
			return "", false, err
		}
		if ok {
			asked = i
		}
	}
	if asked < 0 {
		return "", false, nil
	}
	for _, c := range cs[asked+1:] {
		text, ok := answer(c.Body)
		if !ok {
			continue
		}
		allowed, err := writer(c.Author)
		if err != nil {
			return "", false, err
		}
		if allowed {
			return text, true, nil
		}
	}
	return "", false, nil
}

// answer returns the text after /fctl, when a comment starts with it.
func answer(body string) (string, bool) {
	rest, ok := strings.CutPrefix(strings.TrimSpace(body), ReplyCommand)
	if !ok || rest == "" || !strings.ContainsRune(" \t\r\n", rune(rest[0])) {
		return "", false
	}
	rest = strings.TrimSpace(rest)
	return rest, rest != ""
}
