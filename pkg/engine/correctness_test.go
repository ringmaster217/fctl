package engine

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/ringmaster217/fctl/pkg/events"
	"github.com/ringmaster217/fctl/pkg/harness"
	hfake "github.com/ringmaster217/fctl/pkg/harness/fake"
	"github.com/ringmaster217/fctl/pkg/llm"
	"github.com/ringmaster217/fctl/pkg/resolve"
	"github.com/ringmaster217/fctl/pkg/score"
	"github.com/ringmaster217/fctl/pkg/spec"
	"github.com/ringmaster217/fctl/pkg/store"
	"github.com/ringmaster217/fctl/pkg/validate"
)

const trialCriteria = "test.sh exits 0 and nothing else changes."

// trialEnv is the test factory with a smoke suite on the foreman and a
// quality scorer on the foreman, which a bench pass leaves out.
func trialEnv(t *testing.T) *env {
	t.Helper()
	return newEnv(t, map[string]string{
		"benchmarks/smoke/suite.yaml":          "name: Smoke\nworker: foreman\ntasks:\n  - fix-test\n",
		"benchmarks/smoke/tasks/fix-test.yaml": "title: Fix the failing test\nprompt: test.sh fails. Make it pass.\nsuccessCriteria: " + trialCriteria + "\nstartingRepoRefs:\n  - github.com:acme/widget@4b825dc642cb6eb9a060e54bf8d69288fbee4904\n",
		"scorers/quality/scorer.md":            scorerFile("name: Quality\nworkers: [foreman]\n"),
	})
}

// trialPass runs a bench scoring pass with the correctness scorer only.
func trialPass(t *testing.T, e *env, rec *store.Run, j score.Judge) *score.PassResult {
	t.Helper()
	vr, err := validate.Run(e.dir)
	if err != nil || vr.Summary.Errors > 0 {
		t.Fatalf("factory: %v %+v", err, vr.Diagnostics)
	}
	f := vr.Factory
	suite, _ := f.Suite("smoke")
	task := f.Tasks("smoke")[0]
	res := resolve.Resolve(f)
	if j == nil {
		j = score.Judges{Classification: noModel{}, Sandboxed: score.Sandboxed{Runner: &JudgeAgents{E: e.engine, F: f, Res: res}}}
	}
	pr, err := score.RunPass(context.Background(), score.PassDeps{Store: e.store, Factory: f, Res: res, Judge: j}, rec,
		score.PassOptions{Trigger: store.TriggerBench, Correctness: &score.Correctness{Suite: suite, Task: task}, Only: func(*spec.Scorer) bool { return false }})
	if err != nil {
		t.Fatal(err)
	}
	return pr
}

// TestCorrectnessJudgesTrial runs a trial, then judges it with the
// correctness scorer in a sandbox on the foreman's runner.
func TestCorrectnessJudgesTrial(t *testing.T) {
	e := trialEnv(t)
	e.harness.Script = fix()
	rec, _, err := e.run(TaskRequest{Bench: benchRef(), Pins: map[string]string{"acme/widget": e.remote.SHA("main")}, NoScore: true})
	if err != nil {
		t.Fatal(err)
	}
	e.harness.Script = hfake.Script{}
	e.harness.Scripts = []hfake.Script{{
		Commands:   []string{"grep -q 'exit 0' widget/test.sh || grep -q 'exit 0' test.sh"},
		ResultJSON: `{"label":"partial","reason":"test.sh passes but README.md changed"}`,
		Result:     harness.Result{SessionID: "j1", Turns: 3, Usage: events.Usage{OutputTokens: 80, CostUSD: 0.03}},
	}}
	pr := trialPass(t, e, rec, nil)
	if pr.Pass.Trigger != store.TriggerBench || pr.Pass.Status != store.PassDone || len(pr.Scores) != 1 || len(pr.Skipped) != 0 || pr.Errored != 0 {
		t.Fatalf("pass %+v scores %d skipped %d errored %d", pr.Pass, len(pr.Scores), len(pr.Skipped), pr.Errored)
	}
	s := pr.Scores[0]
	if s.Scorer != score.CorrectnessName || s.ScorerSlug != score.CorrectnessSlug || s.Target != store.TargetTask || s.Worker != "foreman" ||
		s.Label != "partial" || s.Score != 0.5 || s.Passed || s.Judge != store.JudgeSandboxed ||
		s.Model != "claude-sonnet-5-5" || s.ModelSource != score.SourceForeman || s.Usage.CostUSD != 0.03 {
		t.Fatalf("score %+v", s)
	}
	reqs := e.harness.Requests()
	jr := reqs[len(reqs)-1]
	if !strings.Contains(jr.SystemPrompt, "> "+trialCriteria) || !strings.Contains(jr.SystemPrompt, "not evidence") || !strings.Contains(jr.Prompt, score.ResultPath) {
		t.Errorf("judge request:\n%s\n---\n%s", jr.SystemPrompt, jr.Prompt)
	}
	if !strings.Contains(jr.Prompt, "Fix the failing test") {
		t.Errorf("the dossier lacks the trial's task:\n%s", jr.Prompt)
	}
	e.noLeftovers()
}

// TestCorrectnessFailedTrial judges a failed trial too, unlike a
// task-scope factory scorer.
func TestCorrectnessFailedTrial(t *testing.T) {
	e := trialEnv(t)
	sc := fix()
	sc.WaitErr = errors.New("the agent crashed")
	e.harness.Script = sc
	rec, _, err := e.run(TaskRequest{Bench: benchRef(), Pins: map[string]string{"acme/widget": e.remote.SHA("main")}, NoScore: true})
	if err == nil || rec.Status != store.StatusFailed {
		t.Fatalf("%+v %v", rec.Status, err)
	}
	fake := &score.Fake{Answers: map[string][]score.FakeAnswer{"correctness": {{Label: "fail", Reason: "no change"}}}}
	pr := trialPass(t, e, rec, fake)
	if len(pr.Scores) != 1 || pr.Scores[0].Label != "fail" || pr.Scores[0].Passed {
		t.Fatalf("scores %+v", pr.Scores)
	}
	calls := fake.Calls()
	if len(calls) != 1 || calls[0].Runner != "linux" || calls[0].RunnerSource != score.SourceTargetWorker || calls[0].Rubric.Name != "correctness" {
		t.Errorf("calls %+v", calls)
	}
}

// TestBenchTrialJudged lets the engine judge a trial: the correctness
// scorer, then the factory scorer on the suite's worker (unsampled), never
// the task-scope scorer of a worker suite. The configuration's foreman
// model does not reach the judges.
func TestBenchTrialJudged(t *testing.T) {
	e := newEnv(t, map[string]string{
		"benchmarks/smoke/suite.yaml":          "name: Smoke\nworker: foreman\ntasks:\n  - fix-test\n",
		"benchmarks/smoke/tasks/fix-test.yaml": "title: Fix the failing test\nprompt: test.sh fails. Make it pass.\nsuccessCriteria: " + trialCriteria + "\nstartingRepoRefs:\n  - github.com:acme/widget@4b825dc642cb6eb9a060e54bf8d69288fbee4904\n",
		"scorers/quality/scorer.md":            scorerFile("name: Quality\nworkers: [foreman]\nsamplingRate: 0\n"),
		"scorers/outcome/scorer.md":            scorerFile("name: Outcome\nscopeMode: task\n"),
	})
	fake := &score.Fake{Answers: map[string][]score.FakeAnswer{"correctness": {{Label: "pass", Reason: "test.sh passes"}}}}
	e.engine.Judge = func(llm.Completer, score.AgentRunner) score.Judge { return fake }
	e.harness.Script = fix()
	ref := benchRef()
	ref.Task = "fix-test"
	o := &store.Overrides{Configuration: "big", Workers: []store.WorkerOverride{{Worker: "foreman", Model: "claude-opus-5-5"}}}
	rec, evs, err := e.run(TaskRequest{Bench: ref, Overrides: o, Pins: map[string]string{"acme/widget": e.remote.SHA("main")}})
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	passes, _ := e.store.ScoringPasses(ctx, rec.ID)
	if len(passes) != 1 || passes[0].Trigger != store.TriggerBench || passes[0].Status != store.PassDone {
		t.Fatalf("passes %+v", passes)
	}
	scores, _ := e.store.Scores(ctx, rec.ID, store.ScoreFilter{})
	var got []string
	for _, s := range scores {
		got = append(got, s.Scorer+"="+s.Label+s.Skip)
	}
	if strings.Join(got, ",") != "correctness=pass,Quality=good" {
		t.Fatalf("scores %v", got)
	}
	calls := fake.Calls()
	if calls[0].Model != "claude-sonnet-5-5" || calls[0].Runner != "linux" || calls[1].Model != "claude-sonnet-5-5" {
		t.Errorf("judge models %q %q (runner %q): the configuration's model must not reach them", calls[0].Model, calls[1].Model, calls[0].Runner)
	}
	if want := []string{"run.finished", "score.started", "score.recorded", "score.recorded"}; strings.Join(scoreTypes(evs), ",") != strings.Join(want, ",") {
		t.Errorf("events %v", scoreTypes(evs))
	}
	e.noLeftovers()
}
