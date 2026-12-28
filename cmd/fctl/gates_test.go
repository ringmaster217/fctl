package main

import (
	"context"
	"errors"
	"io"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ringmaster217/fctl/internal/golden"
	"github.com/ringmaster217/fctl/pkg/engine"
	"github.com/ringmaster217/fctl/pkg/events"
)

func gateQuestion() engine.GateQuestion {
	return engine.GateQuestion{RunID: goldenRunID, Gate: "schema_signoff", Stage: "spec", Attempt: 2,
		Prompt:  "Review the spec and confirm whether the schema or API change is approved.",
		Outputs: "'approved' to proceed to implementation, or 'revise' with feedback.",
		Summary: "The spec adds orders.created_by (uuid, nullable)\nand a backfill job."}
}

func TestGatePromptGolden(t *testing.T) {
	var out strings.Builder
	g := newTermGates(strings.NewReader("\nrevise: make it non-null\nand backfill first\n\nignored\n"), &out)
	held := 0
	g.hold = func() func() { held++; return func() { held-- } }
	a, err := g.Ask(context.Background(), gateQuestion())
	if err != nil {
		t.Fatal(err)
	}
	if a.Text != "revise: make it non-null\nand backfill first" || a.Source != events.AnswerTerminal || held != 0 {
		t.Fatalf("answer %+v, hold %d", a, held)
	}
	golden.Assert(t, filepath.Join("testdata", "run", "gate-prompt.txt"), []byte(out.String()))
}

func TestGatePromptNoAnswer(t *testing.T) {
	// The input ends before an answer.
	g := newTermGates(strings.NewReader("\n\n"), io.Discard)
	if _, err := g.Ask(context.Background(), gateQuestion()); !errors.Is(err, engine.ErrNoAnswer) {
		t.Fatalf("eof: %v", err)
	}
	// Ctrl-C at the prompt cancels the context.
	r, _ := io.Pipe()
	g = newTermGates(r, io.Discard)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := g.Ask(ctx, gateQuestion()); !errors.Is(err, engine.ErrNoAnswer) {
		t.Fatalf("cancelled: %v", err)
	}
	// An answer at the end of the input, without the empty line, counts.
	g = newTermGates(strings.NewReader("approved"), io.Discard)
	if a, err := g.Ask(context.Background(), gateQuestion()); err != nil || a.Text != "approved" {
		t.Fatalf("%+v %v", a, err)
	}
}

func TestGatePromptShowsQuestionsAndFiles(t *testing.T) {
	q := gateQuestion()
	q.Questions = []events.Question{{Question: "Which?", Recommendation: "a"}}
	q.Files = []engine.GateFile{{Name: "plan", Value: "plan.md", Artifact: "002-spec.file-1.md"}, {Name: "note", Value: "v"}}
	var out strings.Builder
	writeGateQuestion(&out, "/state/runs", q)
	for _, want := range []string{"plan: " + filepath.Join("/state/runs", q.RunID, "002-spec.file-1.md"), "note: v", "1. Which?", "Recommendation: a"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("lacks %q:\n%s", want, out.String())
		}
	}
}
