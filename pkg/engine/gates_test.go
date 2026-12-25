package engine

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/ringmaster217/fctl/pkg/events"
	"github.com/ringmaster217/fctl/pkg/harness"
	hfake "github.com/ringmaster217/fctl/pkg/harness/fake"
	"github.com/ringmaster217/fctl/pkg/llm"
	"github.com/ringmaster217/fctl/pkg/router"
	"github.com/ringmaster217/fctl/pkg/store"
)

const gatedBlueprint = `blueprint:
  worker: foreman
  start:
    to: spec
  stages:
    spec:
      worker: foreman
      prompt: Write a spec.
      gates:
        schema:
          when: The change touches the database schema.
          prompt: Approve the schema change?
          outputs: "'approved', or 'revise' with feedback."
        review:
          prompt: Review the spec before the build.
          outputs: Anything the build should know.
      to:
        - stage: build
          when: The spec is approved.
        - stage: spec
          when: The gate asked for a revision.
    build:
      worker: foreman
      prompt: Build it.
      to: end
`

// responder answers gates from a list.
type responder struct {
	answers []string
	err     error
	asked   []GateQuestion
}

func (r *responder) Ask(_ context.Context, q GateQuestion) (Answer, error) {
	r.asked = append(r.asked, q)
	if r.err != nil {
		return Answer{}, r.err
	}
	a := r.answers[0]
	r.answers = r.answers[1:]
	return Answer{Text: a, Source: events.AnswerTerminal}, nil
}

func stage(summary, session string) hfake.Script {
	return hfake.Script{ResultJSON: `{"summary":"` + summary + `"}`, Result: harness.Result{SessionID: session}}
}

func gatedEnv(t *testing.T, rt *router.Fake, gates GateResponder) *env {
	t.Helper()
	e := newEnv(t, map[string]string{"factory.yaml": factoryYAML + gatedBlueprint})
	e.engine.Router = func(llm.Completer, router.Config) router.Router { return rt }
	e.engine.Gates = gates
	return e
}

func stagePath(rec *store.Run) []string {
	var out []string
	for _, s := range rec.Stages {
		out = append(out, s.Stage)
	}
	return out
}

func gateEvents(evs []events.Event) []string {
	var out []string
	for _, ev := range evs {
		if d, ok := ev.Data.(events.GateData); ok {
			out = append(out, string(ev.Type)+" "+d.Gate)
		}
	}
	return out
}

func TestGateOpens(t *testing.T) {
	rt := &router.Fake{Gates: map[string][]bool{"schema": {true}}, Edges: map[string][]string{"spec": {"build"}},
		Usage: events.Usage{OutputTokens: 3, CostUSD: 0.001}}
	ans := &responder{answers: []string{"approved", "looks good"}}
	e := gatedEnv(t, rt, ans)
	e.harness.Scripts = []hfake.Script{stage("Adds orders.created_by.", "s1"), stage("Built it.", "s2")}
	rec, evs, err := e.run(TaskRequest{Deliver: "report"})
	if err != nil {
		t.Fatal(err)
	}
	if got := stagePath(rec); !slices.Equal(got, []string{"spec", "build"}) || !rec.Blueprint || rec.Status != store.StatusSucceeded {
		t.Fatalf("path %v, record %+v", got, rec)
	}
	want := []string{"gate.evaluated schema", "gate.opened schema", "gate.answered schema", "gate.opened review", "gate.answered review"}
	if got := gateEvents(evs); !slices.Equal(got, want) {
		t.Fatalf("gate events %v", got)
	}
	if len(ans.asked) != 2 || ans.asked[0].Summary != "Adds orders.created_by." || ans.asked[0].Prompt != "Approve the schema change?" || !strings.Contains(ans.asked[0].Outputs, "revise") {
		t.Fatalf("questions %+v", ans.asked)
	}
	// The answers reach the router and the next stage's prompt.
	if d := rt.EdgeCalls[0]; len(d.Answers) != 2 || d.Answers[0].Text != "approved" || d.Answers[1].Gate != "review" {
		t.Fatalf("router saw %+v", d.Answers)
	}
	reqs := e.harness.Requests()
	if p := reqs[1].Prompt; !strings.Contains(p, "<answer>approved</answer>") || !strings.Contains(p, "Build it.") {
		t.Errorf("build prompt:\n%s", p)
	}
	if reqs[1].ResumeID != "s1" {
		t.Errorf("build is inline on the foreman: resume %q", reqs[1].ResumeID)
	}
	// Router usage is in the run's totals: the stages report none, and the
	// gate and the route used 3 output tokens each.
	if rec.Usage.OutputTokens != 2*3 {
		t.Errorf("usage %+v", rec.Usage)
	}
}

func TestGateWhenDoesNotHold(t *testing.T) {
	rt := &router.Fake{Gates: map[string][]bool{"schema": {false}}, Edges: map[string][]string{"spec": {"build"}}}
	ans := &responder{answers: []string{"go ahead"}}
	e := gatedEnv(t, rt, ans)
	e.harness.Scripts = []hfake.Script{stage("No schema change.", "s1"), stage("Built it.", "s2")}
	_, evs, err := e.run(TaskRequest{Deliver: "report"})
	if err != nil {
		t.Fatal(err)
	}
	// schema stays shut; review has no when and always opens.
	want := []string{"gate.evaluated schema", "gate.opened review", "gate.answered review"}
	if got := gateEvents(evs); !slices.Equal(got, want) || len(ans.asked) != 1 || ans.asked[0].Gate != "review" {
		t.Fatalf("gate events %v, asked %+v", got, ans.asked)
	}
}

func TestReviseLoopThroughGate(t *testing.T) {
	rt := &router.Fake{Gates: map[string][]bool{"schema": {true, true}}, Edges: map[string][]string{"spec": {"spec", "build"}}}
	ans := &responder{answers: []string{"revise: make it non-null", "ok", "approved", "ok"}}
	e := gatedEnv(t, rt, ans)
	e.harness.Scripts = []hfake.Script{stage("Nullable column.", "s1"), stage("Non-null column.", "s2"), stage("Built it.", "s3")}
	rec, _, err := e.run(TaskRequest{Deliver: "report"})
	if err != nil {
		t.Fatal(err)
	}
	if got := stagePath(rec); !slices.Equal(got, []string{"spec", "spec", "build"}) {
		t.Fatalf("path %v", got)
	}
	// The revisit sees its previous result and the feedback since.
	p := e.harness.Requests()[1].Prompt
	for _, want := range []string{"Your previous visit", "Nullable column.", "revise: make it non-null"} {
		if !strings.Contains(p, want) {
			t.Errorf("revisit prompt lacks %q:\n%s", want, p)
		}
	}
}

func TestPauseWithoutTerminal(t *testing.T) {
	rt := &router.Fake{Gates: map[string][]bool{"schema": {true}}}
	e := gatedEnv(t, rt, nil)
	e.harness.Scripts = []hfake.Script{stage("Adds a column.", "s1")}
	rec, evs, err := e.run(TaskRequest{Deliver: "report"})
	if !errors.Is(err, ErrPaused) {
		t.Fatalf("err = %v", err)
	}
	if rec.Status != store.StatusAwaitingGate || rec.Gate != "schema" || rec.Stage != "spec" || rec.Error != "" {
		t.Fatalf("record %+v", rec)
	}
	got, _ := e.store.GetRun(context.Background(), rec.ID)
	if got.Status != store.StatusAwaitingGate || got.Gate != "schema" {
		t.Fatalf("stored %+v", got)
	}
	ts := types(evs)
	if ts[len(ts)-1] != string(events.RunPaused) || slices.Contains(ts, string(events.RunFinished)) {
		t.Fatalf("events end %v", ts[len(ts)-3:])
	}
	// Containers and workspaces are gone; the root scope's session stays.
	vols := e.backend.Volumes()
	if !slices.Equal(vols, []string{homeVolume(rec.ID, "")}) {
		t.Errorf("volumes left %v", vols)
	}
	if n := e.backend.Live(); n != 0 {
		t.Errorf("%d containers left", n)
	}
}

func TestCtrlCAtGatePrompt(t *testing.T) {
	rt := &router.Fake{Gates: map[string][]bool{"schema": {true}}}
	e := gatedEnv(t, rt, &responder{err: ErrNoAnswer})
	e.harness.Scripts = []hfake.Script{stage("Adds a column.", "s1")}
	rec, _, err := e.run(TaskRequest{Deliver: "report"})
	if !errors.Is(err, ErrPaused) || rec.Status != store.StatusAwaitingGate {
		t.Fatalf("%v %+v", err, rec)
	}
}

func TestRouterFailure(t *testing.T) {
	rt := &router.Fake{Gates: map[string][]bool{"schema": {false}}, Err: map[string]error{"spec": router.ErrNoRoute}}
	e := gatedEnv(t, rt, &responder{answers: []string{"ok"}})
	e.harness.Scripts = []hfake.Script{stage("Done.", "s1")}
	rec, _, err := e.run(TaskRequest{Deliver: "report"})
	if !errors.Is(err, router.ErrNoRoute) || rec.Status != store.StatusFailed || rec.Reason != ReasonRoute {
		t.Fatalf("%v %+v", err, rec)
	}
}
