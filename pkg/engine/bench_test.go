package engine

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/ringmaster217/fctl/pkg/deliver"
	"github.com/ringmaster217/fctl/pkg/events"
	forgefake "github.com/ringmaster217/fctl/pkg/forge/fake"
	hfake "github.com/ringmaster217/fctl/pkg/harness/fake"
	"github.com/ringmaster217/fctl/pkg/router"
	"github.com/ringmaster217/fctl/pkg/store"
)

func benchRef() *store.BenchRef {
	return &store.BenchRef{BenchID: "01jzz00000bench0", Suite: "smoke", Configuration: "factory", Task: "fix-test", Trial: 1}
}

// TestBenchPinnedClone starts a trial at a pinned commit behind the
// default branch's HEAD and delivers as report by default.
func TestBenchPinnedClone(t *testing.T) {
	e := newEnv(t, nil)
	pin := e.remote.SHA("main")
	head := e.remote.Commit("later work", map[string]string{"README.md": "later\n"})
	e.harness.Script = fix()
	rec, evs, err := e.run(TaskRequest{Bench: benchRef(), Pins: map[string]string{"ACME/widget": pin}})
	if err != nil {
		t.Fatal(err)
	}
	if len(rec.Bases) != 1 || rec.Bases[0].SHA != pin || rec.Bases[0].SHA == head || rec.Bases[0].Unpinned || rec.Bases[0].Branch != "main" {
		t.Fatalf("bases %+v (pin %s, head %s)", rec.Bases, pin, head)
	}
	if rec.Mode != "report" || rec.ModeSource != deliver.SourceBench || rec.Delivery.Outcome != "reported" {
		t.Errorf("mode %s from %s, delivery %+v", rec.Mode, rec.ModeSource, rec.Delivery)
	}
	if rec.Bench == nil || rec.Bench.Task != "fix-test" || rec.Request.Deliver != "" {
		t.Errorf("record bench %+v request %+v", rec.Bench, rec.Request)
	}
	for _, ev := range evs {
		if d, ok := ev.Data.(events.RunStartedData); ok && d.ModeSource != deliver.SourceBench {
			t.Errorf("run.started mode source %q", d.ModeSource)
		}
	}
	got, _ := e.store.GetRun(context.Background(), rec.ID)
	if got.Bench == nil || got.Bases[0].SHA != pin {
		t.Errorf("stored %+v", got)
	}
	runs, _ := e.store.ListRuns(context.Background(), store.ListOptions{})
	if len(runs) != 0 {
		t.Errorf("trials are hidden from the default list: %d", len(runs))
	}
	e.noLeftovers()
}

// TestBenchPinMismatch pins a commit the repository does not have.
func TestBenchPinMismatch(t *testing.T) {
	e := newEnv(t, nil)
	e.harness.Script = fix()
	missing := strings.Repeat("0", 39) + "1"
	rec, _, err := e.run(TaskRequest{Bench: benchRef(), Pins: map[string]string{"acme/widget": missing}})
	if err == nil || rec == nil || rec.Status != store.StatusFailed || rec.Reason != ReasonClone {
		t.Fatalf("%+v %v", rec, err)
	}
	if !strings.Contains(rec.Error, "the pinned commit "+missing+" is not in acme/widget") {
		t.Errorf("error %q", rec.Error)
	}
	if len(e.harness.Requests()) != 0 {
		t.Error("the agent ran")
	}
}

// TestBenchUnpinned starts an unpinned repository at the default branch's
// HEAD and flags it; a pinned deferred repository is cloned for the trial.
func TestBenchUnpinned(t *testing.T) {
	e := newEnv(t, map[string]string{"factory.yaml": strings.Replace(factoryYAML, "    name: widget\n", "    name: widget\n  - owner: acme\n    name: docs\n    deferred: true\n", 1)})
	e.forge.AddRepo(forgefake.Repo("acme", "docs"))
	first := e.remote.SHA("main")
	head := e.remote.Commit("later work", map[string]string{"README.md": "later\n"})
	e.harness.Script = fix()

	rec, _, err := e.run(TaskRequest{Bench: benchRef()})
	if err != nil {
		t.Fatal(err)
	}
	if len(rec.Bases) != 1 || rec.Bases[0].SHA != head || !rec.Bases[0].Unpinned {
		t.Fatalf("unpinned bases %+v", rec.Bases)
	}

	// An ordinary run never flags its bases.
	rec, _, err = e.run(TaskRequest{Deliver: "report"})
	if err != nil || rec.Bases[0].Unpinned {
		t.Fatalf("ordinary run bases %+v: %v", rec.Bases, err)
	}

	rec, _, err = e.run(TaskRequest{Bench: benchRef(), Pins: map[string]string{"acme/docs": first}})
	if err != nil {
		t.Fatal(err)
	}
	byRepo := map[string]store.Base{}
	for _, b := range rec.Bases {
		byRepo[b.Repo] = b
	}
	if len(rec.Bases) != 2 || byRepo["acme/docs"].SHA != first || byRepo["acme/docs"].Unpinned ||
		byRepo["acme/widget"].SHA != head || !byRepo["acme/widget"].Unpinned {
		t.Fatalf("deferred pin bases %+v", rec.Bases)
	}

	// A pin on an undeclared repository is refused before the run starts.
	rec, _, err = e.run(TaskRequest{Bench: benchRef(), Pins: map[string]string{"acme/billing": first}})
	if rec != nil || !errors.Is(err, ErrUsage) || !strings.Contains(err.Error(), "acme/billing") {
		t.Fatalf("undeclared pin: %+v %v", rec, err)
	}
}

// TestBenchDelivery: a stage that says draft-pr still delivers report in
// a trial; local is allowed; any other flag is a usage error.
func TestBenchDelivery(t *testing.T) {
	e := deliveryEnv(t, pipeline("build: { delivery: draft-pr }"), writes("main.go", "Built it."))
	rec, _, err := e.run(TaskRequest{Bench: benchRef()})
	if err != nil {
		t.Fatal(err)
	}
	if got := stageDeliveries(rec); !slices.Equal(got, []string{"build report reported"}) || len(e.forge.PRs("acme", "widget")) != 0 {
		t.Fatalf("deliveries %v, PRs %v", got, e.forge.PRs("acme", "widget"))
	}
	if sha := e.remote.SHA(rec.Bases[0].Work); sha != "" {
		t.Errorf("a trial pushed %s", rec.Bases[0].Work)
	}

	e.harness.Scripts = []hfake.Script{writes("main.go", "Built it.")}
	rec, _, err = e.run(TaskRequest{Bench: benchRef(), Deliver: "local", OutDir: t.TempDir()})
	if err != nil || rec.Mode != "local" || rec.ModeSource != deliver.SourceFlag {
		t.Fatalf("local: %+v %v", rec, err)
	}

	for _, flag := range []string{"draft-pr", "pr", "update-pr"} {
		rec, _, err := e.run(TaskRequest{Bench: benchRef(), Deliver: flag})
		if rec != nil || !errors.Is(err, ErrUsage) || !strings.Contains(err.Error(), "report or local") {
			t.Errorf("--deliver %s: %+v %v", flag, rec, err)
		}
	}
	if err := e.engine.Preflight(context.Background(), TaskRequest{FactoryDir: e.dir, Task: "x", Bench: benchRef(), Deliver: "pr"}); !errors.Is(err, ErrUsage) {
		t.Errorf("preflight --deliver pr: %v", err)
	}
}

// noAsk fails the test when a trial asks a person.
type noAsk struct{ t *testing.T }

func (n noAsk) Ask(context.Context, GateQuestion) (Answer, error) {
	n.t.Error("a trial asked a person")
	return Answer{}, ErrNoAnswer
}

// TestBenchGateAnswers answers gates from the task's gateAnswers, and
// cancels the trial at a gate with no answer.
func TestBenchGateAnswers(t *testing.T) {
	rt := &router.Fake{Gates: map[string][]bool{"schema": {true}}, Edges: map[string][]string{"spec": {"build"}}}
	e := gatedEnv(t, rt, noAsk{t})
	e.harness.Scripts = []hfake.Script{stage("Adds orders.created_by.", "s1"), stage("Built it.", "s2")}
	rec, evs, err := e.run(TaskRequest{Bench: benchRef(), GateAnswers: map[string]string{"schema": "approved", "review": " Ship it. "}})
	if err != nil {
		t.Fatal(err)
	}
	var answered []string
	for _, ev := range evs {
		if d, ok := ev.Data.(events.GateData); ok && ev.Type == events.GateAnswered {
			answered = append(answered, d.Gate+"="+d.Answer+" ("+d.Source+")")
		}
	}
	if !slices.Equal(answered, []string{"schema=approved (bench)", "review=Ship it. (bench)"}) || rec.Status != store.StatusSucceeded {
		t.Fatalf("answers %v, status %s", answered, rec.Status)
	}

	rt = &router.Fake{Gates: map[string][]bool{"schema": {true}}, Edges: map[string][]string{"spec": {"build"}}}
	e = gatedEnv(t, rt, noAsk{t})
	e.harness.Scripts = []hfake.Script{stage("Adds orders.created_by.", "s1")}
	rec, _, err = e.run(TaskRequest{Bench: benchRef(), GateAnswers: map[string]string{"schema": "approved"}})
	if err == nil || rec.Status != store.StatusCancelled || rec.Reason != ReasonBenchGate || rec.Gate != "" {
		t.Fatalf("unanswered gate: %+v %v", rec, err)
	}
	if !strings.Contains(rec.Error, "gate review of stage spec") {
		t.Errorf("error %q", rec.Error)
	}
	e.noLeftovers()

	// A trial is not resumed on its own.
	if _, err := e.engine.Resume(context.Background(), rec.ID, ResumeOptions{}); !errors.Is(err, ErrNotResumable) || !strings.Contains(err.Error(), "bench run --resume") {
		t.Errorf("resume: %v", err)
	}
}
