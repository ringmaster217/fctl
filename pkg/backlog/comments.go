package backlog

import (
	"context"
	"fmt"
	"html"
	"path"
	"regexp"
	"slices"
	"strings"

	"github.com/ringmaster217/fctl/pkg/events"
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
	Source    Source
	Name      string
	Attempt   int
	Prompt    string
	Outputs   string
	Summary   string            // the stage's result summary
	Questions []events.Question // the stage's questions for the person
	Files     []File            // the artifacts the stage named
	PRs       []string          // the pull requests opened so far
}

// File is a stage artifact shown with a gate. Text and Artifact are empty
// when the value is not a file.
type File struct {
	Name     string
	Value    string
	Artifact string // the run artifact holding the whole file
	Text     string
}

func gateMarker(runID, gate string, attempt int) string {
	return fmt.Sprintf("gate run=%s gate=%s attempt=%d", runID, gate, attempt)
}

// GateComment asks a gate's question. What the person has to read and do
// comes first; files get the room that is left.
func GateComment(g Gate) string {
	var b strings.Builder
	b.WriteString(g.Source.header())
	fmt.Fprintf(&b, "Waiting at gate `%s`.\n\n%s\n", g.Name, strings.TrimSpace(g.Prompt))
	if s := strings.TrimSpace(g.Outputs); s != "" {
		fmt.Fprintf(&b, "\nExpected answer: %s\n", s)
	}
	example := "<answer>"
	if len(g.Questions) > 0 {
		fmt.Fprintf(&b, "\n### Questions\n\n%s", truncate(events.FormatQuestions(g.Questions), maxComment/3))
		example = "1: <answer>, 2: <answer>"
		if len(g.Questions) == 1 {
			example = "<answer>"
		}
	}
	fmt.Fprintf(&b, "\nTo answer, someone with write access comments `%s %s`", ReplyCommand, example)
	if slices.ContainsFunc(g.Questions, func(q events.Question) bool { return q.Recommendation != "" }) {
		fmt.Fprintf(&b, ", or `%s use your recommendations`", ReplyCommand)
	}
	b.WriteString(". The next `fctl backlog run` picks it up.\n")
	if s := strings.TrimSpace(g.Summary); s != "" {
		fmt.Fprintf(&b, "\n**Stage result**\n\n%s\n", truncate(s, maxComment/4))
	}

	var tail strings.Builder
	for _, pr := range g.PRs {
		fmt.Fprintf(&tail, "\nPull request so far: %s\n", pr)
	}
	var files []File
	for _, f := range g.Files {
		if f.Artifact != "" {
			files = append(files, f)
		} else {
			fmt.Fprintf(&b, "\n%s: %s\n", f.Name, truncate(f.Value, 1<<10))
		}
	}
	for i, f := range files {
		// Each file gets an even share of what is left, less its wrapping.
		room := (maxComment-b.Len()-tail.Len())/(len(files)-i) - 1<<10
		writeFile(&b, g.Source.RunID, f, room)
	}
	b.WriteString(tail.String())
	return comment(gateMarker(g.Source.RunID, g.Name, g.Attempt), b.String())
}

// writeFile adds a file, collapsed, in at most about room bytes.
func writeFile(b *strings.Builder, runID string, f File, room int) {
	stored := fmt.Sprintf("stored with run `%s` as `%s`", runID, f.Artifact)
	if room < 1<<10 {
		fmt.Fprintf(b, "\n%s: `%s` is too long to show here; it is %s.\n", f.Name, f.Value, stored)
		return
	}
	text := strings.TrimSpace(f.Text)
	cut := len(text) > room
	if cut {
		text = truncate(text, room)
	}
	text = detailsEnd.ReplaceAllString(text, "&lt;/details")
	if ext := strings.ToLower(path.Ext(f.Value)); ext != ".md" && ext != ".markdown" {
		fence := "```"
		for strings.Contains(text, fence) {
			fence += "`"
		}
		text = fence + "\n" + text + "\n" + fence
	} else if open := openFence(text); open != "" {
		text += "\n" + open
	}
	fmt.Fprintf(b, "\n<details>\n<summary>%s: <code>%s</code></summary>\n\n%s\n", html.EscapeString(f.Name), html.EscapeString(f.Value), text)
	if cut {
		fmt.Fprintf(b, "\nThe file is cut here; the whole of it is %s.\n", stored)
	}
	b.WriteString("\n</details>\n")
}

var (
	detailsEnd = regexp.MustCompile(`(?i)</details`)
	fenceLine  = regexp.MustCompile("^ {0,3}(`{3,}|~{3,})(.*)$")
)

// openFence returns the fence that closes a Markdown code block text leaves
// open, or "".
func openFence(text string) string {
	open := ""
	for _, l := range strings.Split(text, "\n") {
		m := fenceLine.FindStringSubmatch(l)
		switch {
		case m == nil:
		case open == "":
			open = m[1]
		case m[1][0] == open[0] && len(m[1]) >= len(open) && strings.TrimSpace(m[2]) == "":
			open = ""
		}
	}
	return open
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
