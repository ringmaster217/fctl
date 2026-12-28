package main

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"path/filepath"
	"strings"

	"github.com/ringmaster217/fctl/pkg/engine"
	"github.com/ringmaster217/fctl/pkg/events"
)

// exitPaused is fctl run's exit code when the run stopped at a gate with
// nobody to answer it.
const exitPaused = 3

// termGates asks gate questions on the terminal: it prints the question
// and reads the answer until an empty line.
type termGates struct {
	in  io.Reader
	out io.Writer
	// hold, when set, stops the live view's redraws while the question is
	// on screen; it returns the function that restarts them.
	hold func() func()
	// runsDir is where runs keep their artifacts, so the question can say
	// where to read the files a stage named.
	runsDir string

	lines chan string // read from in by one goroutine, for the whole run
	eof   chan struct{}
}

func newTermGates(in io.Reader, out io.Writer) *termGates {
	return &termGates{in: in, out: out}
}

func (g *termGates) start() {
	if g.lines != nil {
		return
	}
	g.lines, g.eof = make(chan string), make(chan struct{})
	go func() {
		defer close(g.eof)
		sc := bufio.NewScanner(g.in)
		for sc.Scan() {
			g.lines <- sc.Text()
		}
	}()
}

// writeGateQuestion prints a gate question.
func writeGateQuestion(w io.Writer, runsDir string, q engine.GateQuestion) {
	_, _ = fmt.Fprintf(w, "\nGate %s is open after stage %s.\n\n", q.Gate, q.Stage)
	if s := strings.TrimSpace(q.Summary); s != "" {
		_, _ = fmt.Fprintf(w, "The stage reported:\n%s\n\n", indent(s))
	}
	for _, f := range q.Files {
		where := f.Value
		if f.Artifact != "" {
			where = filepath.Join(runsDir, q.RunID, f.Artifact)
		}
		_, _ = fmt.Fprintf(w, "%s: %s\n", f.Name, where)
	}
	if len(q.Files) > 0 {
		_, _ = fmt.Fprintln(w)
	}
	if len(q.Questions) > 0 {
		_, _ = fmt.Fprintf(w, "%s\n", events.FormatQuestions(q.Questions))
	}
	if s := strings.TrimSpace(q.Prompt); s != "" {
		_, _ = fmt.Fprintf(w, "%s\n", s)
	}
	if s := strings.TrimSpace(q.Outputs); s != "" {
		_, _ = fmt.Fprintf(w, "Expected answer: %s\n", s)
	}
	_, _ = fmt.Fprintf(w, "\nType your answer and end it with an empty line. Ctrl-C leaves the run waiting;\nanswer later with: fctl runs resume %s --answer \"...\"\n", events.ShortID(q.RunID))
}

func indent(s string) string {
	return "  " + strings.ReplaceAll(s, "\n", "\n  ")
}

// Ask implements engine.GateResponder.
func (g *termGates) Ask(ctx context.Context, q engine.GateQuestion) (engine.Answer, error) {
	if g.hold != nil {
		defer g.hold()()
	}
	g.start()
	writeGateQuestion(g.out, g.runsDir, q)
	var lines []string
	for {
		_, _ = fmt.Fprint(g.out, "> ")
		select {
		case <-ctx.Done():
			_, _ = fmt.Fprintln(g.out)
			return engine.Answer{}, fmt.Errorf("%w: %w", engine.ErrNoAnswer, ctx.Err())
		case <-g.eof:
			if len(lines) == 0 {
				return engine.Answer{}, fmt.Errorf("%w: the input ended", engine.ErrNoAnswer)
			}
			return engine.Answer{Text: strings.Join(lines, "\n"), Source: events.AnswerTerminal}, nil
		case l := <-g.lines:
			if strings.TrimSpace(l) == "" {
				if len(lines) == 0 {
					continue // nothing typed yet
				}
				return engine.Answer{Text: strings.Join(lines, "\n"), Source: events.AnswerTerminal}, nil
			}
			lines = append(lines, l)
		}
	}
}
