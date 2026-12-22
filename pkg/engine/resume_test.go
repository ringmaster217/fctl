package engine

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/ringmaster217/fctl/pkg/events"
	"github.com/ringmaster217/fctl/pkg/harness"
	hfake "github.com/ringmaster217/fctl/pkg/harness/fake"
	"github.com/ringmaster217/fctl/pkg/llm"
	"github.com/ringmaster217/fctl/pkg/router"
	"github.com/ringmaster217/fctl/pkg/sandbox"
	"github.com/ringmaster217/fctl/pkg/store"
)

// fixedRouter answers by stage and gate, the same every time, so a resumed
// run asks it again without a script running out.
type fixedRouter struct {
	edges map[string]string
	gates map[string]bool
}

func (f fixedRouter) Choose(_ context.Context, d router.EdgeDecision) (router.Choice, error) {
	t, ok := f.edges[d.Stage]
	if !ok {
		return router.Choice{}, fmt.Errorf("no route for %s", d.Stage)
	}
	return router.Choice{Target: t, Reason: "fixed", Model: "fake", Usage: events.Usage{OutputTokens: 1}}, nil
}

func (f fixedRouter) GateOpens(_ context.Context, d router.GateDecision) (router.Verdict, error) {
	return router.Verdict{Opens: f.gates[d.Gate], Reason: "fixed", Model: "fake", Usage: events.Usage{OutputTokens: 1}}, nil
}

// approver approves every gate.
type approver struct{}

func (approver) Ask(context.Context, GateQuestion) (Answer, error) {
	return Answer{Text: "approved", Source: events.AnswerTerminal}, nil
}

// byStage picks a README stage's script from its prompt.
func byStage(scripts map[string]hfake.Script) func(harness.SessionRequest) hfake.Script {
	prompts := map[string]string{
		"triage":    "Research and assess the scope",
		"spec":      "Work with the requester to draft",
		"implement": "Implement the ask, run tests",
		"handoff":   "Respond with the result",
	}
	return func(req harness.SessionRequest) hfake.Script {
		for stage, p := range prompts {
			if strings.Contains(req.Prompt, p) {
				return scripts[stage]
			}
		}
		return hfake.Script{WaitErr: errors.New("unknown stage prompt")}
	}
}

var readmeRouter = fixedRouter{edges: map[string]string{"triage": "spec", "spec": "implement"}, gates: map[string]bool{"schema_signoff": true}}

func readmeScripts() map[string]hfake.Script {
	return map[string]hfake.Script{
		"triage":    childScript("Needs a spec.", ""),
		"spec":      childScript("Spec: add orders.created_by.", "spec.md"),
		"implement": childScript("Implemented; tests pass.", "main.go"),
		"handoff":   stage("Done: see the pull request.", "f1"),
	}
}

func decisions(evs []events.Event) []string {
	var out []string
	for _, ev := range evs {
		switch d := ev.Data.(type) {
		case events.RouteData:
			out = append(out, "route "+d.Stage+"→"+d.Target)
		case events.GateData:
			if ev.Type == events.GateAnswered {
				out = append(out, "answer "+d.Gate+": "+d.Answer)
			}
		}
	}
	return out
}

func TestResumeAfterPause(t *testing.T) {
	rt := &router.Fake{Gates: map[string][]bool{"schema": {true}}, Edges: map[string][]string{"spec": {"build"}}}
	e := gatedEnv(t, rt, nil)
	e.harness.Scripts = []hfake.Script{stage("Adds a column.", "s1"), stage("Built it.", "s2")}
	rec, _, err := e.run(TaskRequest{Deliver: "report"})
	if !errors.Is(err, ErrPaused) {
		t.Fatal(err)
	}
	e.dumpStore("paused", rec.ID, "1gate00000000000")
	ctx := context.Background()
	// Resuming without an answer, with nobody to ask, pauses again.
	if _, err := e.engine.Resume(ctx, rec.ID, ResumeOptions{}); !errors.Is(err, ErrPaused) {
		t.Fatalf("resume without an answer: %v", err)
	}
	// review has no when, so it is asked next: a terminal answers it.
	e.engine.Gates = &responder{answers: []string{"ship it"}}
	rec, err = e.engine.Resume(ctx, rec.ID, ResumeOptions{Answer: &Answer{Text: "approved", Source: events.AnswerFlag}})
	if err != nil {
		t.Fatal(err)
	}
	if rec.Status != store.StatusSucceeded || !slices.Equal(stagePath(rec), []string{"spec", "build"}) || rec.Gate != "" {
		t.Fatalf("record %+v, path %v", rec, stagePath(rec))
	}
	evs, _ := e.store.Events(ctx, rec.ID, 0)
	for i, ev := range evs {
		if ev.Seq != int64(i+1) {
			t.Fatalf("event %d has seq %d", i, ev.Seq)
		}
	}
	var sources []string
	resumes := 0
	for _, ev := range evs {
		if d, ok := ev.Data.(events.GateData); ok && ev.Type == events.GateAnswered {
			sources = append(sources, d.Gate+" "+d.Source)
		}
		if d, ok := ev.Data.(events.RunResumedData); ok {
			resumes++
			if d.From != string(store.StatusAwaitingGate) {
				t.Errorf("resumed from %q", d.From)
			}
		}
	}
	if !slices.Equal(sources, []string{"schema flag", "review terminal"}) || resumes != 2 {
		t.Fatalf("answers %v, %d resumes", sources, resumes)
	}
	// The build stage resumed the spec stage's session (inline on the
	// foreman), across both pauses.
	reqs := e.harness.Requests()
	if len(reqs) != 2 || reqs[1].ResumeID != "s1" {
		t.Fatalf("requests %+v", reqs)
	}
	e.noLeftovers()
	e.dumpStore("resumed", rec.ID, "1back00000000000")
	// A succeeded run is not resumed.
	if _, err := e.engine.Resume(ctx, rec.ID, ResumeOptions{}); !errors.Is(err, ErrNotResumable) {
		t.Fatalf("resume a succeeded run: %v", err)
	}
}

func TestResumeAfterCtrlC(t *testing.T) {
	e := readmeEnv(t, &router.Fake{}, approver{}, "")
	scripts := readmeScripts()
	started := make(chan struct{})
	blocking := scripts["implement"]
	blocking.Block, blocking.Started = true, started
	var mu sync.Mutex
	block := true
	e.harness.Choose = func(req harness.SessionRequest) hfake.Script {
		sc := byStage(scripts)(req)
		mu.Lock()
		defer mu.Unlock()
		if block && strings.Contains(req.Prompt, "Implement the ask") {
			block = false
			return blocking
		}
		return sc
	}
	e.engine.Router = func(llm.Completer, router.Config) router.Router { return readmeRouter }
	ctx, cancel := context.WithCancel(context.Background())
	go func() { <-started; cancel() }()
	rec, err := e.engine.Run(ctx, TaskRequest{FactoryDir: e.dir, Task: "Track who created each order.", TaskSource: "argument"})
	if err == nil || rec.Status != store.StatusCancelled || rec.Stage != "implement" {
		t.Fatalf("%v %+v", err, rec)
	}
	rec, err = e.engine.Resume(context.Background(), rec.ID, ResumeOptions{})
	if err != nil {
		t.Fatal(err)
	}
	// The cancelled attempt is in the record, then its restart.
	if rec.Status != store.StatusSucceeded || !slices.Equal(stagePath(rec), []string{"triage", "spec", "implement", "implement", "handoff"}) {
		t.Fatalf("record %+v, path %v", rec, stagePath(rec))
	}
	// The interrupted implement attempt restarted as a new attempt of the
	// same visit.
	evs, _ := e.store.Events(context.Background(), rec.ID, 0)
	var starts []string
	for _, ev := range evs {
		if d, ok := ev.Data.(events.StageStartedData); ok && d.Stage == "implement" {
			starts = append(starts, fmt.Sprintf("%d v%d r%d", d.Attempt, d.Visit, d.Restarts))
		}
	}
	if len(starts) != 2 || !strings.HasSuffix(starts[1], "v1 r"+strings.Fields(starts[0])[0]) {
		t.Fatalf("implement starts %v", starts)
	}
	if len(e.forge.Created) != 1 {
		t.Fatalf("opened %d pull requests", len(e.forge.Created))
	}
	e.noLeftovers()
}

func TestResumeRefusesChangedFactory(t *testing.T) {
	rt := &router.Fake{Gates: map[string][]bool{"schema": {true, true}}, Edges: map[string][]string{"spec": {"build"}}}
	e := gatedEnv(t, rt, nil)
	e.harness.Scripts = []hfake.Script{stage("Adds a column.", "s1"), stage("Built it.", "s2")}
	rec, _, err := e.run(TaskRequest{Deliver: "report"})
	if !errors.Is(err, ErrPaused) {
		t.Fatal(err)
	}
	ctx := context.Background()
	write(t, e.dir, map[string]string{"workers/foreman/worker.md": workerMD + "Be brief.\n"})
	ans := &Answer{Text: "approved", Source: events.AnswerFlag}
	if _, err := e.engine.Resume(ctx, rec.ID, ResumeOptions{Answer: ans}); !errors.Is(err, ErrFactoryChanged) || !strings.Contains(err.Error(), "--allow-factory-change") {
		t.Fatalf("changed factory: %v", err)
	}
	if got, _ := e.store.GetRun(ctx, rec.ID); got.Status != store.StatusAwaitingGate {
		t.Fatalf("a refused resume changed the record: %+v", got)
	}
	// A factory without a stage the run went through is refused even with
	// --allow-factory-change.
	saved, _ := os.ReadFile(filepath.Join(e.dir, "factory.yaml"))
	write(t, e.dir, map[string]string{"factory.yaml": factoryYAML + strings.ReplaceAll(strings.ReplaceAll(gatedBlueprint, "    to: spec", "    to: build"), "spec", "specx")})
	if _, err := e.engine.Resume(ctx, rec.ID, ResumeOptions{Answer: ans, AllowFactoryChange: true}); !errors.Is(err, ErrFactoryChanged) || !strings.Contains(err.Error(), "no longer has") {
		t.Fatalf("missing stage: %v", err)
	}
	write(t, e.dir, map[string]string{"factory.yaml": string(saved)})
	e.engine.Gates = &responder{answers: []string{"ok"}}
	rec, err = e.engine.Resume(ctx, rec.ID, ResumeOptions{Answer: ans, AllowFactoryChange: true})
	if err != nil || rec.Status != store.StatusSucceeded {
		t.Fatalf("%v %+v", err, rec)
	}
	evs, _ := e.store.Events(ctx, rec.ID, 0)
	for _, ev := range evs {
		if d, ok := ev.Data.(events.RunResumedData); ok && !d.FactoryChanged {
			t.Error("the resume did not record the factory change")
		}
	}
	// --answer is only for a run waiting at a gate.
	if _, err := e.engine.Resume(ctx, rec.ID, ResumeOptions{Answer: ans}); err == nil {
		t.Fatal("answer for a succeeded run")
	}
}

// crash makes the engine stop as a killed process would, right after the
// limit-th event is stored: every later store write and sandbox call is
// dropped, nothing is cleaned up, and the run's context is cancelled so
// the engine returns.
type crash struct {
	mu     sync.Mutex
	limit  int
	n      int
	dead   bool
	cancel func()
}

func (c *crash) isDead() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.dead
}

type crashStore struct {
	store.Store
	c *crash
}

func (s crashStore) AppendEvents(ctx context.Context, evs ...events.Event) error {
	c := s.c
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.dead {
		return nil
	}
	if room := c.limit - c.n; len(evs) > room {
		evs = evs[:room]
	}
	c.n += len(evs)
	err := s.Store.AppendEvents(ctx, evs...)
	if c.n >= c.limit {
		c.dead = true
		c.cancel()
	}
	return err
}

func (s crashStore) UpdateRun(ctx context.Context, r *store.Run) error {
	if s.c.isDead() {
		return nil
	}
	return s.Store.UpdateRun(ctx, r)
}

type nopWriter struct{}

func (nopWriter) Write(p []byte) (int, error) { return len(p), nil }
func (nopWriter) Close() error                { return nil }

func (s crashStore) CreateArtifact(ctx context.Context, runID, name string) (io.WriteCloser, error) {
	if s.c.isDead() {
		return nopWriter{}, nil
	}
	return s.Store.CreateArtifact(ctx, runID, name)
}

type crashBackend struct {
	sandbox.Backend
	c *crash
}

var errDead = errors.New("the process is dead")

func (b crashBackend) Start(ctx context.Context, spec sandbox.Spec) (sandbox.Sandbox, error) {
	if b.c.isDead() {
		return nil, errDead
	}
	return b.Backend.Start(ctx, spec)
}

func (b crashBackend) RunOnce(ctx context.Context, spec sandbox.Spec, s sandbox.Streams) (int, error) {
	if b.c.isDead() {
		return 0, errDead
	}
	return b.Backend.RunOnce(ctx, spec, s)
}

func (b crashBackend) RemoveVolume(ctx context.Context, name string) error {
	if b.c.isDead() {
		return nil
	}
	return b.Backend.RemoveVolume(ctx, name)
}

func (b crashBackend) CreateVolume(ctx context.Context, v sandbox.Volume) error {
	if b.c.isDead() {
		return errDead
	}
	return b.Backend.CreateVolume(ctx, v)
}

func (b crashBackend) Sweep(ctx context.Context, runID string, opts ...sandbox.SweepOptions) error {
	if b.c.isDead() {
		return nil
	}
	return b.Backend.Sweep(ctx, runID, opts...)
}

// crashRun runs the README blueprint (triage → spec, through its gate →
// implement → handoff, delivering a draft PR), crashing after limit events
// when limit > 0, then resumes it with a fresh engine on the same store
// and sandbox. It returns the final record and events and the env.
func crashRun(t *testing.T, limit int) (*store.Run, []events.Event, *env) {
	t.Helper()
	e := readmeEnv(t, &router.Fake{}, approver{}, "")
	e.harness.Choose = byStage(readmeScripts())
	e.engine.Router = func(llm.Completer, router.Config) router.Router { return readmeRouter }
	return crashAndResume(t, e, TaskRequest{FactoryDir: e.dir, Task: "Track who created each order.", TaskSource: "argument"}, limit)
}

// crashAndResume runs req in e, crashing after limit events when limit > 0,
// then resumes it with a fresh engine on the same store and sandbox. It
// returns nil when the run had fewer events than limit.
func crashAndResume(t *testing.T, e *env, req TaskRequest, limit int) (*store.Run, []events.Event, *env) {
	t.Helper()
	if limit == 0 {
		rec, err := e.engine.Run(context.Background(), req)
		if err != nil {
			t.Fatal(err)
		}
		evs, _ := e.store.Events(context.Background(), rec.ID, 0)
		return rec, evs, e
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	c := &crash{limit: limit, cancel: cancel}
	crashed := *e.engine
	crashed.Store, crashed.Backend = crashStore{e.store, c}, crashBackend{e.backend, c}
	rec, err := crashed.Run(ctx, req)
	if !c.isDead() {
		// The run had fewer events than limit.
		if err != nil {
			t.Fatal(err)
		}
		return nil, nil, e
	}
	if rec == nil {
		t.Fatalf("event %d: no record (%v)", limit, err)
	}
	// A new process: a fresh bus, the same store and Docker.
	e.engine.Bus = events.NewBus()
	stored, err := e.store.GetRun(context.Background(), rec.ID)
	if err != nil {
		t.Fatal(err)
	}
	if stored.Status == store.StatusSucceeded {
		evs, _ := e.store.Events(context.Background(), rec.ID, 0)
		return stored, evs, e
	}
	rec, err = e.engine.Resume(context.Background(), rec.ID, ResumeOptions{})
	if err != nil {
		t.Fatalf("event %d: resume: %v", limit, err)
	}
	evs, _ := e.store.Events(context.Background(), rec.ID, 0)
	return rec, evs, e
}

func TestCrashAtEveryEvent(t *testing.T) {
	want, wantEvs, _ := crashRun(t, 0)
	wantPath, wantDecisions := stagePath(want), decisions(wantEvs)
	n := len(wantEvs)
	if testing.Short() {
		n = min(n, 25)
	}
	for limit := 1; limit <= n; limit++ {
		t.Run(fmt.Sprint(limit), func(t *testing.T) {
			t.Parallel()
			got, evs, e := crashRun(t, limit)
			if got == nil {
				return
			}
			if got.Status != store.StatusSucceeded || got.Delivery.Outcome != want.Delivery.Outcome || len(got.Delivery.PRs) != 1 {
				t.Fatalf("record %+v", got)
			}
			if p := stagePath(got); !slices.Equal(p, wantPath) {
				t.Fatalf("path %v, want %v", p, wantPath)
			}
			if d := decisions(evs); !slices.Equal(d, wantDecisions) {
				t.Fatalf("decisions %v, want %v", d, wantDecisions)
			}
			var outcomes, wantOutcomes []string
			for _, d := range got.Deliveries {
				outcomes = append(outcomes, d.Stage+" "+d.Delivery.Outcome)
			}
			for _, d := range want.Deliveries {
				wantOutcomes = append(wantOutcomes, d.Stage+" "+d.Delivery.Outcome)
			}
			if !slices.Equal(outcomes, wantOutcomes) {
				t.Fatalf("deliveries %v, want %v", outcomes, wantOutcomes)
			}
			if len(e.forge.Created) != 1 {
				t.Fatalf("opened %d pull requests", len(e.forge.Created))
			}
			for i, ev := range evs {
				if i > 0 && ev.Seq <= evs[i-1].Seq {
					t.Fatalf("event %d has seq %d after %d", i, ev.Seq, evs[i-1].Seq)
				}
			}
			e.noLeftovers()
		})
	}
}

func TestResumeAfterInterrupted(t *testing.T) {
	e := readmeEnv(t, &router.Fake{}, approver{}, "")
	e.harness.Choose = byStage(readmeScripts())
	e.engine.Router = func(llm.Completer, router.Config) router.Router { return readmeRouter }
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	c := &crash{limit: 40, cancel: cancel}
	crashed := *e.engine
	crashed.Store, crashed.Backend = crashStore{e.store, c}, crashBackend{e.backend, c}
	rec, _ := crashed.Run(ctx, TaskRequest{FactoryDir: e.dir, Task: "Track who created each order.", TaskSource: "argument"})
	// The next fctl finds the run orphaned.
	orphans, err := RecoverOrphans(context.Background(), e.store, e.backend, nil)
	if err != nil || len(orphans) != 1 || orphans[0].Reason != "interrupted" {
		t.Fatalf("%v %+v", err, orphans)
	}
	e.engine.Bus = events.NewBus()
	rec, err = e.engine.Resume(context.Background(), rec.ID, ResumeOptions{})
	if err != nil || rec.Status != store.StatusSucceeded {
		t.Fatalf("%v %+v", err, rec)
	}
	evs, _ := e.store.Events(context.Background(), rec.ID, 0)
	for _, ev := range evs {
		if d, ok := ev.Data.(events.RunResumedData); ok && (d.From != "failed" || d.Reason != "interrupted") {
			t.Errorf("resumed %+v", d)
		}
	}
	e.noLeftovers()
}

func TestCancel(t *testing.T) {
	ctx := context.Background()
	// A stopped run: marked cancelled-by-user, its sessions removed.
	rt := &router.Fake{Gates: map[string][]bool{"schema": {true}}}
	e := gatedEnv(t, rt, nil)
	e.harness.Scripts = []hfake.Script{stage("Adds a column.", "s1")}
	rec, _, _ := e.run(TaskRequest{Deliver: "report"})
	if len(e.backend.Volumes()) == 0 {
		t.Fatal("the paused run kept no session")
	}
	rec, err := e.engine.Cancel(ctx, rec.ID)
	if err != nil || rec.Status != store.StatusCancelled || rec.Reason != ReasonCancelledByUser {
		t.Fatalf("%v %+v", err, rec)
	}
	if got, _ := e.store.GetRun(ctx, rec.ID); got.Status != store.StatusCancelled || got.Reason != ReasonCancelledByUser {
		t.Fatalf("stored %+v", got)
	}
	e.noLeftovers()

	// A live run: its process is signalled, and the run is thrown away.
	e = readmeEnv(t, &router.Fake{}, approver{}, "")
	started := make(chan struct{})
	scripts := readmeScripts()
	tr := scripts["triage"]
	tr.Block, tr.Started = true, started
	scripts["triage"] = tr
	e.harness.Choose = byStage(scripts)
	runCtx, stop := context.WithCancel(ctx)
	defer stop()
	signalled := 0
	e.engine.Signal = func(pid int) error {
		if pid != os.Getpid() {
			t.Errorf("signalled %d", pid)
		}
		signalled++
		stop()
		return nil
	}
	done := make(chan *store.Run)
	go func() {
		r, _ := e.engine.Run(runCtx, TaskRequest{FactoryDir: e.dir, Task: "x", TaskSource: "argument"})
		done <- r
	}()
	<-started
	runs, _ := e.store.ListRuns(ctx, store.ListOptions{})
	rec, err = e.engine.Cancel(ctx, runs[0].ID)
	if err != nil || signalled != 1 || rec.Status != store.StatusCancelled || rec.Reason != ReasonCancelledByUser {
		t.Fatalf("%v %d %+v", err, signalled, rec)
	}
	<-done
	e.noLeftovers()
	// A succeeded run cannot be cancelled.
	e = newEnv(t, nil)
	e.harness.Script = fix()
	ok, _, _ := e.run(TaskRequest{Deliver: "report"})
	if _, err := e.engine.Cancel(ctx, ok.ID); err == nil {
		t.Fatal("cancelled a succeeded run")
	}
}
