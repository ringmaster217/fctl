package score

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/ringmaster217/fctl/internal/golden"
	"github.com/ringmaster217/fctl/pkg/events"
	"github.com/ringmaster217/fctl/pkg/secrets"
	"github.com/ringmaster217/fctl/pkg/store"
)

func TestDossierGoldens(t *testing.T) {
	f := newFixture(t)
	bp := blueprintRun(f)
	m1 := m1Run(f)
	for _, tc := range []struct {
		name string
		run  *store.Run
		t    Target
	}{
		{"inline-attempt", bp, Target{Scorer: "Triage Quality", Kind: store.TargetWorkers, Stage: "triage", Worker: "foreman", Attempt: 1}},
		{"child-attempt", bp, Target{Scorer: "Implementation Code Quality", Kind: store.TargetStages, Stage: "implement", Scope: "build", Worker: "implementer", Attempt: 3}},
		{"nested-scope", bp, Target{Scorer: "Build Quality", Kind: store.TargetStages, Stage: "build", Worker: "foreman", Attempt: 2}},
		{"task-scope", bp, Target{Scorer: "Task Outcome", Kind: store.TargetTask}},
		{"m1-run", m1, Target{Scorer: "Foreman Quality", Kind: store.TargetWorkers, Stage: "foreman", Worker: "foreman", Attempt: 1}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d, err := BuildDossier(ctx, f.st, f.history(tc.run), tc.t, DossierOptions{})
			if err != nil {
				t.Fatal(err)
			}
			if len(d.Cut) != 0 {
				t.Errorf("cut %v", d.Cut)
			}
			golden.Assert(t, filepath.Join("testdata", "dossier", tc.name+".md"), []byte(d.Text))
		})
	}
}

func TestDossierMissingAttempt(t *testing.T) {
	f := newFixture(t)
	bp := blueprintRun(f)
	if _, err := BuildDossier(ctx, f.st, f.history(bp), Target{Kind: store.TargetStages, Stage: "x", Attempt: 42}, DossierOptions{}); err == nil {
		t.Error("no error for a missing attempt")
	}
}

func TestDossierTranscriptCap(t *testing.T) {
	f := newFixture(t)
	r := f.create(&store.Run{ID: "01jzz00000cccccc", Task: "Do it", Worker: "foreman", Status: store.StatusSucceeded})
	var b strings.Builder
	for i := 0; b.Len() < 120<<10; i++ {
		b.WriteString(`{"type":"assistant","message":{"content":[{"type":"text","text":"step ` + strings.Repeat("x", 100) + `"}]}}` + "\n")
	}
	b.WriteString(`{"type":"assistant","message":{"content":[{"type":"text","text":"THE LAST WORD"}]}}` + "\n")
	f.artifact(r.ID, store.ArtifactTranscript, b.String())
	d, err := BuildDossier(ctx, f.st, f.history(r), Target{Scorer: "s", Kind: store.TargetWorkers, Stage: "foreman", Attempt: 1}, DossierOptions{})
	if err != nil {
		t.Fatal(err)
	}
	sec := sectionOf(d.Text, "Transcript (condensed)")
	if len(sec) > MaxTranscript+512 || !strings.Contains(sec, "THE LAST WORD") || !strings.Contains(sec, "[cut to fit: the first") ||
		!strings.Contains(sec, "stored artifact transcript.jsonl") || len(d.Cut) != 1 || d.Cut[0] != "Transcript (condensed)" {
		t.Errorf("transcript section (%d bytes), cut %v:\n%.600s", len(sec), d.Cut, sec)
	}
}

func TestDossierDiffCap(t *testing.T) {
	f := newFixture(t)
	r := f.create(&store.Run{ID: "01jzz00000dddddd", Task: "Do it", Worker: "foreman", Status: store.StatusSucceeded, Delivery: store.Delivery{Changed: true}})
	f.artifact(r.ID, store.ArtifactPatch, "diff --git a/x b/x\n"+strings.Repeat("+line of code\n", 5000)+"+THE LAST LINE\n")
	d, err := BuildDossier(ctx, f.st, f.history(r), Target{Scorer: "s", Kind: store.TargetTask}, DossierOptions{})
	if err != nil {
		t.Fatal(err)
	}
	sec := sectionOf(d.Text, "Diff")
	if len(sec) > MaxDiff+512 || !strings.Contains(sec, "THE LAST LINE") || !strings.Contains(sec, "stored artifact changes.patch") || len(d.Cut) != 1 {
		t.Errorf("diff section (%d bytes), cut %v:\n%.600s", len(sec), d.Cut, sec)
	}
}

func TestDossierTotalCap(t *testing.T) {
	f := newFixture(t)
	task := "THE TASK STARTS HERE\n" + strings.Repeat("A very long task description line.\n", 4000)
	r := f.create(&store.Run{ID: "01jzz00000eeeeee", Task: task, Worker: "foreman", Status: store.StatusSucceeded, Delivery: store.Delivery{Changed: true}})
	var tr strings.Builder
	for tr.Len() < 90<<10 {
		tr.WriteString(`{"type":"assistant","message":{"content":[{"type":"text","text":"` + strings.Repeat("y", 200) + `"}]}}` + "\n")
	}
	f.artifact(r.ID, store.ArtifactTranscript, tr.String())
	f.artifact(r.ID, store.ArtifactPatch, strings.Repeat("+code\n", 8000))
	d, err := BuildDossier(ctx, f.st, f.history(r), Target{Scorer: "s", Kind: store.TargetWorkers, Stage: "foreman", Attempt: 1}, DossierOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if len(d.Text) > MaxDossier {
		t.Errorf("dossier is %d bytes, over %d", len(d.Text), MaxDossier)
	}
	task2 := sectionOf(d.Text, "Task")
	if !strings.Contains(task2, "THE TASK STARTS HERE") || !strings.Contains(task2, "[cut to fit: the last") || !strings.Contains(task2, "it is not stored") {
		t.Errorf("task section:\n%.400s", task2)
	}
	if strings.Join(d.Cut, ",") != "Task,Transcript (condensed),Diff" {
		t.Errorf("cut %v", d.Cut)
	}
}

func TestDossierRedacts(t *testing.T) {
	f := newFixture(t)
	const canary = "CANARY-dossier-secret-31337"
	r := f.create(&store.Run{ID: "01jzz00000ffffff", Task: "Use " + canary, Worker: "foreman", Status: store.StatusSucceeded})
	f.artifact(r.ID, store.ArtifactTranscript, transcript("printed "+canary))
	m := secrets.NewMasker([]secrets.Secret{{Name: "API_KEY", Value: canary}})
	d, err := BuildDossier(ctx, f.st, f.history(r), Target{Scorer: "s", Kind: store.TargetWorkers, Stage: "foreman", Attempt: 1}, DossierOptions{Masker: m})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(d.Text, canary) || !strings.Contains(d.Text, "[redacted:API_KEY]") {
		t.Errorf("not redacted:\n%s", d.Text)
	}
}

func TestDossierDiffNote(t *testing.T) {
	f := newFixture(t)
	bp := blueprintRun(f)
	d, err := BuildDossier(ctx, f.st, f.history(bp), Target{Scorer: "s", Kind: store.TargetStages, Stage: "implement", Attempt: 3}, DossierOptions{DiffNote: "Run git diff yourself.\n"})
	if err != nil {
		t.Fatal(err)
	}
	if sec := sectionOf(d.Text, "Diff"); strings.Contains(sec, "stats.js") || !strings.Contains(sec, "Run git diff yourself.") {
		t.Errorf("diff section:\n%s", sec)
	}
}

// TestDossierPreM3Attempt falls back to the run's patch for a changed
// attempt with no stored diff (an M2 run).
func TestDossierPreM3Attempt(t *testing.T) {
	f := newFixture(t)
	r := f.create(&store.Run{ID: "01jzz00000gggggg", Task: "Do it", Worker: "foreman", Status: store.StatusSucceeded, Blueprint: true, Delivery: store.Delivery{Changed: true}})
	f.emit(r.ID, events.StageStarted, events.StageStartedData{StageRef: ref("implement", "", 1), Worker: "foreman", Kind: events.KindInline})
	f.emit(r.ID, events.StageFinished, events.StageFinishedData{StageRef: ref("implement", "", 1), Changed: true})
	f.artifact(r.ID, store.ArtifactPatch, "diff --git a/old b/old\n")
	d, err := BuildDossier(ctx, f.st, f.history(r), Target{Scorer: "s", Kind: store.TargetStages, Stage: "implement", Attempt: 1}, DossierOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if sec := sectionOf(d.Text, "Diff"); !strings.Contains(sec, "predates per-attempt diffs") || !strings.Contains(sec, "diff --git a/old b/old") {
		t.Errorf("diff section:\n%s", sec)
	}
}

// sectionOf returns a dossier section's text, without its heading.
func sectionOf(text, title string) string {
	_, rest, ok := strings.Cut(text, "## "+title+"\n")
	if !ok {
		return ""
	}
	if i := strings.Index(rest, "\n## "); i >= 0 {
		rest = rest[:i]
	}
	return rest
}

func TestCondenseSkipsUnknown(t *testing.T) {
	got := Condense([]byte(transcript("all done")))
	want := "tool Bash: {\"command\":\"npm test\"}\n  Bash error: 1 failing\nassistant: all done\nfinal result (success, 2 turns): all done\n"
	if got != want {
		t.Errorf("condensed:\n%s\nwant:\n%s", got, want)
	}
	long := `{"type":"assistant","message":{"content":[{"type":"tool_use","id":"t","name":"Write","input":{"content":"` + strings.Repeat("z", 5000) + `"}}]}}`
	if c := Condense([]byte(long)); len(c) > MaxToolText+100 || !strings.Contains(c, "more bytes)") {
		t.Errorf("tool input not cut: %d bytes", len(c))
	}
}
