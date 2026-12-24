package engine

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/ringmaster217/fctl/pkg/events"
	"github.com/ringmaster217/fctl/pkg/llm"
	"github.com/ringmaster217/fctl/pkg/score"
	"github.com/ringmaster217/fctl/pkg/store"
)

func scorerFile(front string) string {
	return "---\n" + front + "labels:\n  - value: good\n    score: 1\n  - value: bad\n    score: 0\npassingScore: 0.5\n---\nJudge it.\n"
}

// scoredEnv is a foreman-only factory with a worker scorer and a task
// scorer, judged by fake.
func scoredEnv(t *testing.T, fake *score.Fake) *env {
	t.Helper()
	e := newEnv(t, map[string]string{
		"scorers/quality/scorer.md": scorerFile("name: Quality\nworkers: [foreman]\n"),
		"scorers/outcome/scorer.md": scorerFile("name: Outcome\nscopeMode: task\n"),
	})
	e.engine.Judge = func(llm.Completer, score.AgentRunner) score.Judge { return fake }
	return e
}

func scoreTypes(evs []events.Event) []string {
	var out []string
	for _, ev := range evs {
		if strings.HasPrefix(string(ev.Type), "score.") || ev.Type == events.RunFinished {
			out = append(out, string(ev.Type))
		}
	}
	return out
}

func TestAutoScoreSucceeded(t *testing.T) {
	fake := &score.Fake{Answers: map[string][]score.FakeAnswer{"Quality": {{Label: "good", Reason: "fine", Usage: events.Usage{CostUSD: 0.01}}}}}
	e := scoredEnv(t, fake)
	e.harness.Script = fix()
	rec, evs, err := e.run(TaskRequest{Deliver: "report"})
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	passes, _ := e.store.ScoringPasses(ctx, rec.ID)
	if len(passes) != 1 || passes[0].Trigger != store.TriggerAuto || passes[0].Status != store.PassDone || passes[0].N != 1 || passes[0].Usage.CostUSD != 0.01 {
		t.Fatalf("passes %+v", passes)
	}
	scores, _ := e.store.Scores(ctx, rec.ID, store.ScoreFilter{})
	got := map[string]string{}
	for _, s := range scores {
		got[s.Scorer] = s.Label + "|" + s.Skip
	}
	if got["Quality"] != "good|" || !strings.HasPrefix(got["Outcome"], "good|") || len(scores) != 2 {
		t.Fatalf("scores %v", got)
	}
	if want := []string{"run.finished", "score.started", "score.recorded", "score.recorded"}; !slices.Equal(scoreTypes(evs), want) {
		t.Errorf("events %v", scoreTypes(evs))
	}
	// Scoring never touches the run's totals.
	stored, _ := e.store.GetRun(ctx, rec.ID)
	if stored.Status != store.StatusSucceeded || stored.Usage != rec.Usage || rec.Usage.CostUSD != 0.01 {
		t.Errorf("run %s, usage %+v (returned %+v): the judge's $0.01 must not be added", stored.Status, stored.Usage, rec.Usage)
	}
	if calls := fake.Calls(); len(calls) != 2 || !strings.Contains(calls[0].Dossier, "Fix the failing test") || calls[0].Model != "claude-sonnet-5-5" || calls[0].ModelSource != score.SourceForeman {
		t.Errorf("judge calls %+v", calls)
	}
	e.noLeftovers()
}

func TestAutoScoreFailedRun(t *testing.T) {
	fake := &score.Fake{}
	e := scoredEnv(t, fake)
	sc := fix()
	sc.WaitErr = errors.New("the agent crashed")
	e.harness.Script = sc
	rec, _, err := e.run(TaskRequest{Deliver: "report"})
	if err == nil || rec.Status != store.StatusFailed {
		t.Fatalf("%+v %v", rec, err)
	}
	scores, _ := e.store.Scores(context.Background(), rec.ID, store.ScoreFilter{})
	skips := map[string]string{}
	for _, s := range scores {
		skips[s.Scorer] = s.Skip
	}
	if skips["Outcome"] != score.SkipRunFailed || skips["Quality"] != score.SkipFailed || len(fake.Calls()) != 0 {
		t.Fatalf("skips %v, calls %d", skips, len(fake.Calls()))
	}
}

func TestAutoScoreNoScoreAndJudgeError(t *testing.T) {
	fake := &score.Fake{Default: score.FakeAnswer{Err: errors.New("judge exploded")}}
	e := scoredEnv(t, fake)
	e.harness.Script = fix()
	rec, _, err := e.run(TaskRequest{Deliver: "report", NoScore: true})
	if err != nil {
		t.Fatal(err)
	}
	if passes, _ := e.store.ScoringPasses(context.Background(), rec.ID); len(passes) != 0 {
		t.Fatalf("--no-score ran a pass: %+v", passes)
	}

	rec, evs, err := e.run(TaskRequest{Deliver: "report"})
	if err != nil || rec.Status != store.StatusSucceeded {
		t.Fatalf("a judge error changed the run: %+v %v", rec, err)
	}
	scores, _ := e.store.Scores(context.Background(), rec.ID, store.ScoreFilter{})
	for _, s := range scores {
		if !s.Errored() || !strings.Contains(s.Error, "judge exploded") || s.Passed {
			t.Errorf("score %+v", s)
		}
	}
	if want := []string{"run.finished", "score.started", "score.failed", "score.failed"}; !slices.Equal(scoreTypes(evs), want) {
		t.Errorf("events %v", scoreTypes(evs))
	}
}

func TestAutoScoreCtrlC(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	fake := &score.Fake{Answer: func(score.JudgeRequest) score.FakeAnswer {
		cancel() // Ctrl-C while the first judge works
		return score.FakeAnswer{Label: "good"}
	}}
	e := scoredEnv(t, fake)
	e.harness.Script = fix()
	rec, err := e.engine.Run(ctx, TaskRequest{FactoryDir: e.dir, Task: "Fix the failing test", Deliver: "report"})
	if err != nil || rec.Status != store.StatusSucceeded {
		t.Fatalf("%+v %v", rec, err)
	}
	passes, _ := e.store.ScoringPasses(context.Background(), rec.ID)
	if len(passes) != 1 || passes[0].Status != store.PassCancelled || len(fake.Calls()) != 1 {
		t.Fatalf("passes %+v, calls %d", passes, len(fake.Calls()))
	}
	stored, _ := e.store.GetRun(context.Background(), rec.ID)
	if stored.Status != store.StatusSucceeded {
		t.Errorf("run %s", stored.Status)
	}
	e.noLeftovers()
}
