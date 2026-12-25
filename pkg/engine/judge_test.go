package engine

import (
	"context"
	"errors"
	"io"
	"strings"
	"testing"

	"github.com/ringmaster217/fctl/pkg/events"
	"github.com/ringmaster217/fctl/pkg/harness"
	hfake "github.com/ringmaster217/fctl/pkg/harness/fake"
	"github.com/ringmaster217/fctl/pkg/resolve"
	"github.com/ringmaster217/fctl/pkg/sandbox"
	"github.com/ringmaster217/fctl/pkg/score"
	"github.com/ringmaster217/fctl/pkg/store"
	"github.com/ringmaster217/fctl/pkg/validate"
)

// judgeEnv runs a two-stage blueprint (build writes main.go, review writes
// fix.go) and returns the env, the stored run and a sandboxed judge.
func judgeEnv(t *testing.T) (*env, *store.Run, *score.History, score.Sandboxed) {
	t.Helper()
	e := deliveryEnv(t, pipeline("build", "review"), writes("main.go", "Built it."), writes("fix.go", "Reviewed."))
	rec, _, err := e.run(TaskRequest{Deliver: "report"})
	if err != nil {
		t.Fatal(err)
	}
	if err := e.secrets.Set("JUDGE_SECRET", "judge-secret-value"); err != nil {
		t.Fatal(err)
	}
	res, err := validate.Run(e.dir)
	if err != nil || res.Summary.Errors > 0 {
		t.Fatalf("factory: %v %+v", err, res)
	}
	h, err := score.Load(context.Background(), e.store, rec)
	if err != nil {
		t.Fatal(err)
	}
	return e, rec, h, score.Sandboxed{Runner: &JudgeAgents{E: e.engine, F: res.Factory, Res: resolve.Resolve(res.Factory)}}
}

func judgeRubric() score.Rubric {
	return score.Rubric{Name: "Quality", Slug: "quality", PassingScore: 1, Body: "The tests must pass.",
		Labels: []score.Label{{Value: "pass", Score: 1}, {Value: "fail", Score: 0}}}
}

func judgeReq(rec *store.Run, h *score.History, t score.Target) score.JudgeRequest {
	t.Scorer, t.ScorerSlug = "Quality", "quality"
	return score.JudgeRequest{Rubric: judgeRubric(), Target: t, Model: "claude-haiku-4-5", Dossier: "# Target\n\n" + t.Label() + "\n",
		Runner: "linux", Run: rec, From: h.CodeAfter(t), Secrets: []string{"JUDGE_SECRET"},
		Artifact: score.JudgePrefix(1, "quality", t)}
}

// sees is a judge script that checks its sandbox, then answers label.
func sees(label, session string, files ...string) hfake.Script {
	cmds := []string{
		`test "$JUDGE_SECRET" = judge-secret-value`,
		`! env | grep -q ghp_testtoken`,
	}
	for _, f := range files {
		if strings.HasPrefix(f, "!") {
			cmds = append(cmds, "test ! -e "+f[1:])
		} else {
			cmds = append(cmds, "test -f "+f)
		}
	}
	return hfake.Script{Commands: cmds, ResultJSON: `{"label":"` + label + `","reason":"checked"}`,
		Transcript: []string{`{"type":"system","subtype":"init","token":"judge-secret-value"}`},
		Result:     harness.Result{SessionID: session, Turns: 2, Usage: events.Usage{OutputTokens: 50, CostUSD: 0.02}}}
}

func TestSandboxedJudgeStageAttempt(t *testing.T) {
	e, rec, h, j := judgeEnv(t)
	before, _ := e.store.GetRun(context.Background(), rec.ID)
	beforeEvents, _ := e.store.Events(context.Background(), rec.ID, 0)
	e.harness.Scripts = []hfake.Script{sees("pass", "j1", "main.go", "!fix.go")}
	target := score.Target{Kind: store.TargetStages, Stage: "build", Worker: "foreman", Attempt: 1}
	v, err := j.Judge(context.Background(), judgeReq(rec, h, target))
	if err != nil {
		t.Fatal(err)
	}
	if v.Label != "pass" || !v.Passed || v.Judge != store.JudgeSandboxed || v.Model != "claude-haiku-4-5" || v.Usage.CostUSD != 0.02 {
		t.Fatalf("%+v", v)
	}
	reqs := e.harness.Requests()
	jr := reqs[len(reqs)-1]
	if jr.Model != "claude-haiku-4-5" || !strings.Contains(jr.SystemPrompt, "The tests must pass.") || !strings.Contains(jr.Prompt, score.ResultPath) ||
		jr.Env["JUDGE_SECRET"] != "judge-secret-value" || jr.ResumeID != "" {
		t.Errorf("judge request %+v", jr)
	}
	// The transcript is stored under the pass's names, redacted; the run
	// itself is untouched.
	name := score.JudgeArtifact(1, "quality", judgeReq(rec, h, target).Target, store.KindTranscript)
	rc, err := e.store.OpenArtifact(context.Background(), rec.ID, name)
	if err != nil {
		t.Fatalf("transcript %s: %v", name, err)
	}
	b, _ := io.ReadAll(rc)
	_ = rc.Close()
	if strings.Contains(string(b), "judge-secret-value") || !strings.Contains(string(b), "init") {
		t.Errorf("transcript %q", b)
	}
	after, _ := e.store.GetRun(context.Background(), rec.ID)
	afterEvents, _ := e.store.Events(context.Background(), rec.ID, 0)
	if after.Usage != before.Usage || len(after.Stages) != len(before.Stages) || len(afterEvents) != len(beforeEvents) || after.Status != store.StatusSucceeded {
		t.Errorf("the judged run changed: %+v -> %+v (%d -> %d events)", before.Usage, after.Usage, len(beforeEvents), len(afterEvents))
	}
	e.noLeftovers()
}

func TestSandboxedJudgeTask(t *testing.T) {
	e, rec, h, j := judgeEnv(t)
	e.harness.Scripts = []hfake.Script{sees("fail", "j1", "main.go", "fix.go")}
	v, err := j.Judge(context.Background(), judgeReq(rec, h, score.Target{Kind: store.TargetTask}))
	if err != nil {
		t.Fatal(err)
	}
	if v.Label != "fail" || v.Passed || v.Score != 0 {
		t.Fatalf("%+v", v)
	}
	e.noLeftovers()
}

func TestSandboxedJudgeBadAnswers(t *testing.T) {
	e, rec, h, j := judgeEnv(t)
	bad := sees("lgtm", "j1")
	e.harness.Scripts = []hfake.Script{bad, sees("pass", "j1")}
	target := score.Target{Kind: store.TargetTask}
	v, err := j.Judge(context.Background(), judgeReq(rec, h, target))
	if err != nil || v.Label != "pass" || v.Usage.CostUSD != 0.04 {
		t.Fatalf("fixed on the second turn: %+v %v", v, err)
	}
	reqs := e.harness.Requests()
	second := reqs[len(reqs)-1]
	if second.ResumeID != "j1" || !strings.Contains(second.Prompt, "not usable") || !strings.Contains(second.Prompt, `"pass", "fail"`) {
		t.Errorf("second turn %+v", second)
	}

	e.harness.Scripts = []hfake.Script{bad, bad}
	v, err = j.Judge(context.Background(), judgeReq(rec, h, target))
	if !errors.Is(err, score.ErrBadAnswer) || v.Label != "" || v.Usage.CostUSD != 0.04 || v.Judge != store.JudgeSandboxed {
		t.Fatalf("two bad answers: %+v %v", v, err)
	}
	e.noLeftovers()
}

func TestSandboxedJudgeSandboxFails(t *testing.T) {
	e, rec, h, j := judgeEnv(t)
	before, _ := e.store.GetRun(context.Background(), rec.ID)
	e.backend.BeforeRun = func(spec sandbox.Spec, _ []string, _ sandbox.Streams) (bool, int, error) {
		if spec.Role == sandbox.RoleAgent {
			return true, 0, errors.New("no such image")
		}
		return false, 0, nil
	}
	n := len(e.harness.Requests())
	v, err := j.Judge(context.Background(), judgeReq(rec, h, score.Target{Kind: store.TargetTask}))
	if err == nil || !strings.Contains(err.Error(), "the judge's sandbox") || v.Judge != store.JudgeSandboxed {
		t.Fatalf("%+v %v", v, err)
	}
	if len(e.harness.Requests()) != n {
		t.Error("a session started")
	}
	after, _ := e.store.GetRun(context.Background(), rec.ID)
	if after.Status != before.Status || after.Usage != before.Usage {
		t.Errorf("run changed: %+v", after)
	}
	e.backend.BeforeRun = nil
	e.noLeftovers()
}
