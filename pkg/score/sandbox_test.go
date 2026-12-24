package score

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/ringmaster217/fctl/pkg/events"
	"github.com/ringmaster217/fctl/pkg/store"
)

func TestCodeAfter(t *testing.T) {
	fx := newFixture(t)
	r := blueprintRun(fx)
	fx.emit(r.ID, events.StageStarted, events.StageStartedData{StageRef: ref("polish", "", 9), Visit: 1, Worker: "foreman", Kind: events.KindInline, From: "003-implement.bundle"})
	fx.emit(r.ID, events.StageFinished, events.StageFinishedData{StageRef: ref("polish", "", 9), Result: events.StageResult{Summary: "No changes."}})
	h := fx.history(r)
	for _, tc := range []struct {
		t    Target
		want string
	}{
		{Target{Kind: store.TargetWorkers, Attempt: 3}, "003-implement.bundle"}, // its own bundle
		{Target{Kind: store.TargetStages, Attempt: 9}, "003-implement.bundle"},  // unchanged: where it started
		{Target{Kind: store.TargetStages, Attempt: 1}, ""},                      // before any change: the bases
		{Target{Kind: store.TargetStages, Attempt: 2}, ""},                      // scope: its last inner attempt (review, which started from the bases in this fixture)
		{Target{Kind: store.TargetTask}, "003-implement.bundle"},                // the last bundle
		{Target{Kind: store.TargetStages, Attempt: 99}, ""},                     // unknown
	} {
		if got := h.CodeAfter(tc.t); got != tc.want {
			t.Errorf("%+v: %q, want %q", tc.t, got, tc.want)
		}
	}
	// An M1 run's code is its final bundle.
	if got := fx.history(m1Run(fx)).CodeAfter(Target{Kind: store.TargetTask}); got != store.ArtifactBundle {
		t.Errorf("M1 run: %q", got)
	}
}

func TestJudgeArtifactNames(t *testing.T) {
	if got := JudgeArtifact(3, "quality", Target{Kind: store.TargetStages, Attempt: 5}, store.KindTranscript); got != "score-3-quality-a005.transcript.jsonl" || !store.ValidArtifactName(got) {
		t.Errorf("%q", got)
	}
	if got := JudgePrefix(12, strings.Repeat("s", 60), Target{Kind: store.TargetTask}); got != "score-12-"+strings.Repeat("s", 40)+"-task" {
		t.Errorf("%q", got)
	}
	if as := store.Attempts([]store.ArtifactInfo{{Name: JudgeArtifact(1, "q", Target{Kind: store.TargetTask}, store.KindTranscript)}}); len(as) != 0 {
		t.Errorf("judge artifacts are not attempts: %+v", as)
	}
}

// agentRunner answers from a list, checking each answer as the engine does.
type agentRunner struct {
	answers []string
	reqs    []AgentRequest
	err     error
	fixes   []string
}

func (a *agentRunner) RunAgent(_ context.Context, req AgentRequest) (AgentResult, error) {
	a.reqs = append(a.reqs, req)
	var out AgentResult
	if a.err != nil {
		return AgentResult{Usage: events.Usage{CostUSD: 0.01}}, a.err
	}
	for i, ans := range a.answers {
		out.Answer, out.ReadErr, out.Usage = []byte(ans), nil, out.Usage.Add(events.Usage{CostUSD: 0.01})
		if ans == "" {
			out.Answer, out.ReadErr = nil, errors.New("no such file")
		}
		err := req.Check(out.Answer, out.ReadErr)
		if err == nil || i == 1 {
			break
		}
		a.fixes = append(a.fixes, req.Fix(err))
		out.Retried = true
	}
	return out, nil
}

func TestSandboxedJudge(t *testing.T) {
	req := judgeRequest()
	req.Runner, req.Run, req.From, req.Secrets = "linux", &store.Run{ID: "01jzz00000aaaaaa"}, "003-implement.bundle", []string{"S"}
	a := &agentRunner{answers: []string{"", `{"label":"revise","reason":"no test"}`}}
	v, err := Sandboxed{Runner: a}.Judge(ctx, req)
	if err != nil || v.Label != "revise" || v.Judge != store.JudgeSandboxed || v.Usage.CostUSD != 0.02 || v.Model != "claude-haiku-4-5" {
		t.Fatalf("%+v %v", v, err)
	}
	ar := a.reqs[0]
	if ar.Runner != "linux" || ar.From != "003-implement.bundle" || ar.Secrets[0] != "S" || !strings.Contains(ar.Prompt, ResultPath) ||
		!strings.Contains(ar.Prompt, req.Dossier) || !strings.Contains(ar.System, "Is the diff correct") {
		t.Errorf("agent request %+v", ar)
	}
	if len(a.fixes) != 1 || !strings.Contains(a.fixes[0], "is missing") || !strings.Contains(a.fixes[0], `"approve", "revise", "reject"`) {
		t.Errorf("fix prompts %q", a.fixes)
	}

	a = &agentRunner{answers: []string{`{"label":"lgtm"}`, `nope`}}
	if v, err := (Sandboxed{Runner: a}).Judge(ctx, req); !errors.Is(err, ErrBadAnswer) || v.Usage.CostUSD != 0.02 {
		t.Errorf("two bad answers: %+v %v", v, err)
	}
	a = &agentRunner{err: errors.New("no docker")}
	if v, err := (Sandboxed{Runner: a}).Judge(ctx, req); err == nil || !strings.Contains(err.Error(), "the judge's sandbox: no docker") || v.Usage.CostUSD != 0.01 {
		t.Errorf("sandbox failure: %+v %v", v, err)
	}
}

func TestJudgesDispatch(t *testing.T) {
	cls, sbx := &Fake{}, &Fake{}
	j := Judges{Classification: cls, Sandboxed: sbx}
	req := judgeRequest()
	if _, err := j.Judge(ctx, req); err != nil || len(cls.Calls()) != 1 || len(sbx.Calls()) != 0 {
		t.Fatalf("classification: %v", err)
	}
	req.Runner = "linux"
	if v, err := j.Judge(ctx, req); err != nil || len(sbx.Calls()) != 1 || v.Judge != store.JudgeSandboxed {
		t.Fatalf("sandboxed: %+v %v", v, err)
	}
	if _, err := (Judges{Classification: cls}).Judge(ctx, req); err == nil {
		t.Error("no sandboxed judge")
	}
}

func TestSandboxDiffNote(t *testing.T) {
	n := SandboxDiffNote(&store.Run{Bases: []store.Base{{Repo: "acme/app", Dir: "app", SHA: "abc"}}})
	if !strings.Contains(n, "git -C app diff abc") {
		t.Errorf("%q", n)
	}
	if !strings.Contains(SandboxDiffNote(&store.Run{}), "no starting commits") {
		t.Error("no bases")
	}
}
