package engine

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/ringmaster217/fctl/internal/golden"
	"github.com/ringmaster217/fctl/pkg/blueprint/walk"
	"github.com/ringmaster217/fctl/pkg/events"
	"github.com/ringmaster217/fctl/pkg/spec"
	"github.com/ringmaster217/fctl/pkg/store"
)

func artifactName(n int, stage string) string {
	return store.AttemptArtifact(n, stage, store.KindResult)
}

var triageResult = walk.Result{Stage: "triage", Attempt: 1, Source: "result.json",
	Result: events.StageResult{Summary: "The task changes the public API of the widget service; a spec is needed.", Artifacts: map[string]string{"repos": "acme/widget"}}}

func specInput() StageInput {
	return StageInput{
		Stage:          "spec",
		Prompt:         "Work with the requester to draft a technical specification.",
		Outputs:        "Technical spec document and verification plan.",
		Task:           "Add a bulk endpoint to the widget API.",
		Mode:           spec.DeliveryDraftPR,
		Earlier:        []walk.Result{triageResult},
		ResultArtifact: artifactName,
	}
}

func TestStagePromptGolden(t *testing.T) {
	revisit := specInput()
	prev := walk.Result{Stage: "spec", Attempt: 2, Source: "result.json", Result: events.StageResult{Summary: "Drafted docs/spec.md with a new /widgets/bulk endpoint.", PRTitle: "Spec: bulk widgets"}}
	answers := []walk.Answer{{Gate: "schema_signoff", Stage: "spec", Attempt: 2, Text: "revise: keep the old endpoint working", Source: events.AnswerFlag}}
	revisit.Answers = answers
	revisit.Previous, revisit.AnswersSince = &prev, answers

	skipped := StageInput{
		Stage:   "implement",
		Prompt:  "Implement the ask, run tests and linters, and open a pull request.",
		Inputs:  "Triage context and approved spec document, if one was produced.",
		Outputs: "Pull request URL and test verification summary.",
		Task:    "Add a bulk endpoint to the widget API.",
		Mode:    spec.DeliveryDraftPR,
		Earlier: []walk.Result{triageResult, {Stage: "spec", Attempt: 2, Skipped: true, Note: "--skip"}},
		Scripts: []walk.Script{{Stage: "lint", Attempt: 3, ExitCode: 2, Tail: "main.go:3: unused import"}},
		NotRun:  []string{"intake"},
	}

	handoff := StageInput{
		Stage:   "handoff",
		Prompt:  "Respond with the result and link any pull requests or artifacts.",
		Task:    "Add a bulk endpoint to the widget API.",
		Mode:    spec.DeliveryReport,
		Earlier: []walk.Result{triageResult, {Stage: "implement", Attempt: 4, Result: events.StageResult{Summary: "Added POST /widgets/bulk with tests."}}},
		// The PR opened after an earlier spec visit that a revision replaced.
		Deliveries: []walk.Delivery{{Stage: "spec", Attempt: 2, Mode: "draft-pr", Outcome: "opened", PRs: []string{"https://github.com/acme/widget/pull/9"}},
			{Stage: "implement", Attempt: 4, Mode: "draft-pr", Outcome: "pushed", PRs: []string{"https://github.com/acme/widget/pull/9"}}},
	}

	for name, in := range map[string]StageInput{"first-visit": specInput(), "revisit": revisit, "skipped-predecessor": skipped, "after-delivery": handoff} {
		t.Run(name, func(t *testing.T) {
			golden.Assert(t, filepath.Join("testdata", "prompts", name+".md"), []byte(StagePrompt(in)))
		})
	}
}

func TestStagePromptCaps(t *testing.T) {
	in := specInput()
	big := triageResult
	big.Result.Summary = strings.Repeat("é", MaxResultBytes) // 2 bytes per rune
	in.Earlier = []walk.Result{big}
	got := StagePrompt(in)
	start := strings.Index(got, "<result stage=\"triage\">")
	end := strings.Index(got, "</result>")
	if start < 0 || end < 0 {
		t.Fatalf("no result block:\n%s", got)
	}
	block := got[start:end]
	if len(block) > MaxResultBytes+300 {
		t.Errorf("result block is %d bytes, more than the %d cap", len(block), MaxResultBytes)
	}
	if !strings.Contains(block, "cut at 8 KB; the full result is stored with the run as 001-triage.result.json") {
		t.Errorf("no cap note in %q", block[len(block)-200:])
	}
	if !strings.HasSuffix(strings.TrimSuffix(block[:strings.Index(block, "\n…(cut")], "\n"), "é") {
		t.Error("the cut split a rune")
	}

	h := HandoffPrompt(HandoffInput{Task: "t", Diff: strings.Repeat("+line\n", MaxDiffBytes), DiffArtifact: "003-implement.bundle"})
	d := h[strings.Index(h, "<diff>"):strings.Index(h, "</diff>")]
	if len(d) > MaxDiffBytes+20 || !strings.Contains(h, "cut at 32 KB") || !strings.Contains(h, "003-implement.bundle") {
		t.Errorf("diff is %d bytes; handoff:\n%s", len(d), h[len(h)-400:])
	}
}

func TestHandoffPromptGolden(t *testing.T) {
	impl := walk.Result{Stage: "implement", Attempt: 4, Source: "result.json", Result: events.StageResult{Summary: "Added POST /widgets/bulk with tests.", PRTitle: "Add bulk widgets"}}
	diff := "From 1234 Mon Sep 17 00:00:00 2001\nSubject: [PATCH] Add bulk widgets\n\n---\n api.go | 10 ++++++++++\n"
	got := HandoffPrompt(HandoffInput{Task: "Add a bulk endpoint to the widget API.", Previous: &impl, Outputs: []walk.Result{triageResult, impl},
		Diff: diff, DiffArtifact: "004-implement.bundle", Reason: "resume-failed", ResultArtifact: artifactName}) +
		StagePrompt(StageInput{Stage: "handoff", Prompt: "Respond with the result.", Task: "Add a bulk endpoint to the widget API.", Mode: spec.DeliveryReport})
	golden.Assert(t, filepath.Join("testdata", "prompts", "handoff.md"), []byte(got))
	if n := strings.Count(got, "<task>"); n != 2 {
		t.Errorf("%d task blocks", n)
	}
}
