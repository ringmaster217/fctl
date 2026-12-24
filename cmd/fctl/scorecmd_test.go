package main

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ringmaster217/fctl/internal/golden"
	"github.com/ringmaster217/fctl/pkg/events"
	"github.com/ringmaster217/fctl/pkg/score"
	"github.com/ringmaster217/fctl/pkg/store"
	"github.com/ringmaster217/fctl/pkg/store/sqlite"
)

const scoreFactoryYAML = `schemaVersion: "0.2.0"
name: test factory
codeForges:
  - github
repositories:
  - owner: acme
    name: widget
workerDefaults:
  harness:
    type: claude-code
    model: claude-sonnet-5-5
  runner: linux
`

func scoreScorer(front, body string) string {
	return "---\n" + front + "labels:\n  - value: good\n    score: 1\n  - value: bad\n    score: 0\npassingScore: 0.5\n---\n" + body + "\n"
}

// scoreFactory is the README blueprint (the readme store's run) with three
// scorers: one on the spec stage sampled at 37.5%, one on task-worker with
// its own model, and a sandboxed whole-run scorer.
func scoreFactory(t *testing.T) string {
	t.Helper()
	src, err := os.ReadFile(filepath.Join("..", "..", "testdata", "factories", "spec-examples", "readme-blueprint", "factory.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	_, bp, ok := strings.Cut(string(src), "\nblueprint:\n")
	if !ok {
		t.Fatal("no blueprint in the README factory")
	}
	dir := t.TempDir()
	for p, c := range map[string]string{
		"factory.yaml":                  scoreFactoryYAML + "blueprint:\n" + bp,
		"runners/linux.yaml":            "description: test\nplatform:\n  os: linux\n  linux:\n    dockerImage: runner:test\n",
		"workers/foreman/worker.md":     "---\nworkerRole: foreman\n---\nYou coordinate.\n",
		"workers/task-worker/worker.md": "---\nworkerRole: implement\n---\nYou do the work you are given.\n",
		"scorers/spec/scorer.md":        scoreScorer("name: Spec quality\nstages: [spec]\nsamplingRate: 37.5\n", "Is the spec clear?"),
		"scorers/care/scorer.md":        scoreScorer("name: Worker care\nworkers: [task-worker]\nmodel: claude-opus-5-5\n", "Did the worker take care?"),
		"scorers/outcome/scorer.md":     scoreScorer("name: Outcome\nscopeMode: task\nrunner: linux\n", "Does the change work? Run the tests."),
	} {
		fp := filepath.Join(dir, filepath.FromSlash(p))
		if err := os.MkdirAll(filepath.Dir(fp), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(fp, []byte(c), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

// fakeScoreJudge replaces fctl score's judge for the test.
func fakeScoreJudge(t *testing.T, fake *score.Fake) {
	t.Helper()
	old := scoreJudge
	scoreJudge = func(context.Context, *globalFlags, *loadedFactory, store.Store) (score.Judge, func(), error) {
		return fake, func() {}, nil
	}
	t.Cleanup(func() { scoreJudge = old })
}

func TestScoreGolden(t *testing.T) {
	for _, c := range []struct {
		name string
		args []string
	}{
		{"rescore", nil},
		{"scorer", []string{"--scorer", "care", "--scorer", "Outcome"}},
		{"sample", []string{"--sample"}},
		{"dry-run", []string{"--dry-run"}},
		{"dry-run-sample", []string{"--dry-run", "--sample"}},
	} {
		for _, format := range []string{"text", "json"} {
			t.Run(c.name+"-"+format, func(t *testing.T) {
				state, factory := blueprintStateDir(t), scoreFactory(t)
				useClock(t, time.Date(2026, 12, 23, 9, 0, 0, 0, time.UTC))
				fake := &score.Fake{Answers: map[string][]score.FakeAnswer{
					"Worker care": {{Label: "good", Reason: "careful", Usage: events.Usage{CostUSD: 0.002}}, {Label: "bad", Reason: "skipped the tests", Usage: events.Usage{CostUSD: 0.002}}},
				}, Default: score.FakeAnswer{Reason: "fine", Usage: events.Usage{CostUSD: 0.001}}}
				fakeScoreJudge(t, fake)
				args := append([]string{"--state-dir", state, "--factory", factory, "--output", format, "score", "1readme"}, c.args...)
				code, out, errs := runIn(t, "", args...)
				if code != 0 {
					t.Fatalf("exit %d: %s", code, errs)
				}
				// The README run's factory was elsewhere.
				if !strings.Contains(errs, "the factory has changed since run 1readme") {
					t.Errorf("no factory-change warning: %q", errs)
				}
				ext := ".txt"
				if format == "json" {
					ext = ".json"
				}
				golden.Assert(t, filepath.Join("testdata", "score", c.name+ext), []byte(out))
				if strings.HasPrefix(c.name, "dry-run") {
					if len(fake.Calls()) != 0 {
						t.Errorf("--dry-run called the judge %d times", len(fake.Calls()))
					}
					return
				}
			})
		}
	}
}

func TestScorePasses(t *testing.T) {
	state, factory := blueprintStateDir(t), scoreFactory(t)
	fakeScoreJudge(t, &score.Fake{})
	for range 2 {
		if code, _, errs := runIn(t, "", "--state-dir", state, "--factory", factory, "score", "1readme", "--scorer", "spec"); code != 0 {
			t.Fatalf("exit %d: %s", code, errs)
		}
	}
	ctx := context.Background()
	st, err := sqlite.Open(ctx, state)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = st.Close() }()
	passes, err := st.ScoringPasses(ctx, "1readme000000000")
	if err != nil || len(passes) != 2 || passes[1].N != 2 || passes[1].Trigger != store.TriggerScore || passes[1].Status != store.PassDone {
		t.Fatalf("passes %+v %v", passes, err)
	}
	evs, _ := st.Events(ctx, "1readme000000000", 0)
	var n int
	for _, ev := range evs {
		if ev.Type == events.ScoreStarted {
			n++
		}
	}
	if n != 2 {
		t.Errorf("%d score.started events", n)
	}
}

func TestScoreErrors(t *testing.T) {
	state, factory := blueprintStateDir(t), scoreFactory(t)
	fakeScoreJudge(t, &score.Fake{Answers: map[string][]score.FakeAnswer{"Outcome": {{Err: errors.New("the sandbox would not start")}}}})
	code, out, errs := runIn(t, "", "--state-dir", state, "--factory", factory, "score", "1readme", "--scorer", "outcome")
	if code != 1 || !strings.Contains(out, "judge error: the sandbox would not start") || !strings.Contains(errs, "1 of 1 judges gave no verdict") {
		t.Fatalf("judge error: exit %d\n%s\n%s", code, out, errs)
	}
	for _, c := range []struct {
		args []string
		code int
		err  string
	}{
		{[]string{"score", "1readme", "--scorer", "nope"}, 2, `no scorer "nope" (scorers: `},
		{[]string{"score", "zzzz"}, 1, "no run"},
		{[]string{"score"}, 2, "accepts 1 arg"},
	} {
		code, _, errs := runIn(t, "", append([]string{"--state-dir", state, "--factory", factory}, c.args...)...)
		if code != c.code || !strings.Contains(errs, c.err) {
			t.Errorf("%v: exit %d %q, want %d %q", c.args, code, errs, c.code, c.err)
		}
	}
	noScorers := t.TempDir()
	if err := os.WriteFile(filepath.Join(noScorers, "factory.yaml"), []byte(strings.Replace(scoreFactoryYAML, "  runner: linux\n", "", 1)), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(noScorers, "workers", "foreman"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(noScorers, "workers", "foreman", "worker.md"), []byte("---\nworkerRole: foreman\n---\nHi.\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if code, _, errs := runIn(t, "", "--state-dir", state, "--factory", noScorers, "score", "1readme"); code != 1 || !strings.Contains(errs, "the factory has no scorers") {
		t.Errorf("no scorers: exit %d %q", code, errs)
	}
}
