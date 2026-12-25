package bench

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ringmaster217/fctl/pkg/engine"
	"github.com/ringmaster217/fctl/pkg/events"
	"github.com/ringmaster217/fctl/pkg/resolve"
	"github.com/ringmaster217/fctl/pkg/score"
	"github.com/ringmaster217/fctl/pkg/spec"
	"github.com/ringmaster217/fctl/pkg/store"
	"github.com/ringmaster217/fctl/pkg/store/sqlite"
)

const trioFactory = `schemaVersion: "0.2.0"
name: trio
repositories:
  - owner: acme
    name: widget
workerDefaults:
  harness:
    type: claude-code
    model: claude-sonnet-4-5
blueprint:
  worker: foreman
  start:
    to: implement
  stages:
    implement:
      worker: implementer
      prompt: Implement it.
      gates:
        signoff:
          when: Always.
          prompt: Is it right?
          outputs: approved or revise
      to: end
`

const trioSuite = `name: Trio
worker: implementer
configurations:
  - name: sonnet
    workers:
      - worker: implementer
        model: claude-sonnet-4-5
  - name: opus
    workers:
      - worker: implementer
        harness:
          type: claude-code
          model: claude-opus-4-6
tasks:
  - alpha
  - beta
  - gamma
`

func trioTask(title, tags, extra string) string {
	return "title: " + title + "\nprompt: Do " + title + ".\nsuccessCriteria: " + title + " is done.\ntags: [" + tags + "]\nstartingRepoRefs:\n  - github.com:acme/widget@" + sha1 + "\n" + extra
}

// trio is a three-task suite with two configurations, plus scorers: one on
// the suite's worker, one on the foreman and one task-scope.
func trio(t *testing.T) (string, *spec.Factory, *resolve.Resolution) {
	t.Helper()
	dir := t.TempDir()
	scorer := func(front string) string {
		return "---\n" + front + "labels:\n  - value: good\n    score: 1\n  - value: bad\n    score: 0\npassingScore: 1\n---\nJudge.\n"
	}
	for p, c := range map[string]string{
		"factory.yaml":                     trioFactory,
		"workers/foreman/worker.md":        "---\nworkerRole: foreman\n---\nYou coordinate.\n",
		"workers/implementer/worker.md":    "---\nworkerRole: implement\n---\nYou build.\n",
		"benchmarks/trio/suite.yaml":       trioSuite,
		"benchmarks/trio/tasks/alpha.yaml": trioTask("alpha", "quick", "x-fctl:\n  gateAnswers:\n    signoff: approved\n"),
		"benchmarks/trio/tasks/beta.yaml":  trioTask("beta", "quick, api", ""),
		"benchmarks/trio/tasks/gamma.yaml": trioTask("gamma", "slow", ""),
		"scorers/care/scorer.md":           scorer("name: Care\nworkers: [implementer]\nsamplingRate: 0\n"),
		"scorers/lead/scorer.md":           scorer("name: Lead\nworkers: [foreman]\n"),
		"scorers/outcome/scorer.md":        scorer("name: Outcome\nscopeMode: task\n"),
	} {
		fp := filepath.Join(dir, filepath.FromSlash(p))
		if err := os.MkdirAll(filepath.Dir(fp), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(fp, []byte(c), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	f := loadTree(t, dir)
	return dir, f, resolve.Resolve(f)
}

func cellKeys(p *Plan) []string {
	var out []string
	for _, c := range p.Cells {
		out = append(out, c.Key())
	}
	return out
}

func TestMakePlan(t *testing.T) {
	_, f, res := trio(t)
	p, err := MakePlan(f, res, PlanRequest{Suite: "Trio", Trials: 2})
	if err != nil {
		t.Fatal(err)
	}
	want := "sonnet/alpha/1 opus/alpha/1 sonnet/beta/1 opus/beta/1 sonnet/gamma/1 opus/gamma/1 sonnet/alpha/2 opus/alpha/2 sonnet/beta/2 opus/beta/2 sonnet/gamma/2 opus/gamma/2"
	if got := strings.Join(cellKeys(p), " "); got != want {
		t.Errorf("cells\n got %s\nwant %s", got, want)
	}
	if p.Worker != "implementer" || len(p.Scorers) != 1 || p.Scorers[0].Slug != "care" {
		t.Errorf("worker %q scorers %v", p.Worker, p.Scorers)
	}
	for _, tc := range []struct {
		req  PlanRequest
		want string
	}{
		{PlanRequest{Suite: "trio", Configurations: []string{"opus"}}, "opus/alpha/1 opus/beta/1 opus/gamma/1"},
		{PlanRequest{Suite: "trio", Configurations: []string{"opus", "sonnet"}, Tasks: []string{"gamma"}}, "sonnet/gamma/1 opus/gamma/1"},
		{PlanRequest{Suite: "trio", Tags: []string{"quick"}, Configurations: []string{"sonnet"}}, "sonnet/alpha/1 sonnet/beta/1"},
		{PlanRequest{Suite: "trio", Tags: []string{"api", "slow"}, Configurations: []string{"sonnet"}}, "sonnet/beta/1 sonnet/gamma/1"},
	} {
		p, err := MakePlan(f, res, tc.req)
		if err != nil {
			t.Fatal(err)
		}
		if got := strings.Join(cellKeys(p), " "); got != tc.want {
			t.Errorf("%+v: %s, want %s", tc.req, got, tc.want)
		}
	}
	for _, tc := range []struct {
		req PlanRequest
		err string
	}{
		{PlanRequest{Suite: "nope"}, `no suite "nope" (suites: trio)`},
		{PlanRequest{Suite: "trio", Configurations: []string{"haiku"}}, `no configuration "haiku" (configurations: sonnet, opus)`},
		{PlanRequest{Suite: "trio", Tasks: []string{"delta"}}, `no task "delta" (tasks: alpha, beta, gamma)`},
		{PlanRequest{Suite: "trio", Tags: []string{"none"}}, "no task of suite trio matches"},
		{PlanRequest{Suite: "trio", Trials: -1}, "--trials must be at least 1"},
	} {
		if _, err := MakePlan(f, res, tc.req); !errors.Is(err, engine.ErrUsage) || !strings.Contains(err.Error(), tc.err) {
			t.Errorf("%+v: %v, want %q", tc.req, err, tc.err)
		}
	}
}

func TestPlanRequest(t *testing.T) {
	dir, f, res := trio(t)
	p, _ := MakePlan(f, res, PlanRequest{Suite: "trio"})
	req := p.Request(f, p.Cells[1], "01jzz00000bench0", Options{FactoryDir: dir})
	if req.Worker != "implementer" || req.Stage != "" || req.Task != "Do alpha." || req.TaskSource != "benchmark trio/alpha" || req.FactoryDir != dir ||
		req.Pins["acme/widget"] != sha1 || req.GateAnswers["signoff"] != "approved" || req.NoScore || req.Deliver != "" {
		t.Errorf("request %+v", req)
	}
	if b := req.Bench; b == nil || b.BenchID != "01jzz00000bench0" || b.Suite != "trio" || b.Configuration != "opus" || b.Task != "alpha" || b.Trial != 1 {
		t.Errorf("bench %+v", req.Bench)
	}
	if o := req.Overrides; o == nil || o.Configuration != "opus" || len(o.Workers) != 1 || o.Workers[0].Harness == nil || o.Workers[0].Harness.Model != "claude-opus-4-6" {
		t.Errorf("overrides %+v", req.Overrides)
	}

	docs := loadTree(t, filepath.Join("..", "..", "testdata", "factories", "spec-examples", "docs-benchmarks"))
	dp, err := MakePlan(docs, resolve.Resolve(docs), PlanRequest{Suite: "Implementation Bench"})
	if err != nil {
		t.Fatal(err)
	}
	dreq := dp.Request(docs, dp.Cells[0], "x", Options{})
	if dreq.Stage != "implement" || dreq.Worker != "" || dp.Worker != "implementer" || dreq.Pins["acme-eng/payments-api"] != sha1 {
		t.Errorf("docs request %+v (worker %q)", dreq, dp.Worker)
	}
}

// outcome is how a fake trial ends.
type outcome string

const (
	oPass       outcome = "pass"
	oPartial    outcome = "partial"
	oRunFailed  outcome = "run-failed"
	oGate       outcome = "gate"
	oNoStart    outcome = "no-start"
	oJudgeError outcome = "judge-error"
	oBlock      outcome = "block" // waits for Ctrl-C
)

// fakeEngine records trial runs, their bench passes and correctness
// scores in the store as the engine would.
type fakeEngine struct {
	st       store.Store
	outcomes map[string]outcome // by cell key; pass by default
	preflt   error

	mu        sync.Mutex
	reqs      []engine.TaskRequest
	runs      map[string]int // by cell key
	running   int
	maxActive int
	started   chan string
}

func newFakeEngine(st store.Store, outcomes map[string]outcome) *fakeEngine {
	return &fakeEngine{st: st, outcomes: outcomes, runs: map[string]int{}}
}

func keyOf(b *store.BenchRef) string {
	return fmt.Sprintf("%s/%s/%d", b.Configuration, b.Task, b.Trial)
}

func (e *fakeEngine) Preflight(_ context.Context, req engine.TaskRequest) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.reqs = append(e.reqs, req)
	return e.preflt
}

func (e *fakeEngine) Run(ctx context.Context, req engine.TaskRequest) (*store.Run, error) {
	key := keyOf(req.Bench)
	e.mu.Lock()
	e.reqs = append(e.reqs, req)
	e.runs[key]++
	e.running++
	e.maxActive = max(e.maxActive, e.running)
	o := e.outcomes[key]
	started := e.started
	e.mu.Unlock()
	defer func() {
		e.mu.Lock()
		e.running--
		e.mu.Unlock()
	}()
	if started != nil {
		started <- key
	}
	if o == oNoStart {
		return nil, errors.New("preflight: no Claude token")
	}
	time.Sleep(5 * time.Millisecond) // lets --jobs 2 overlap
	now := time.Now().UTC()
	r := &store.Run{ID: events.NewRunID(now), Task: req.Task, Status: store.StatusSucceeded, StartedAt: now, EndedAt: now, Bench: req.Bench}
	switch o {
	case oBlock:
		<-ctx.Done()
		r.Status, r.Reason, r.Error = store.StatusCancelled, engine.ReasonCancelled, "cancelled during agent"
	case oRunFailed:
		r.Status, r.Reason, r.Error = store.StatusFailed, "agent-failed", "the agent crashed"
	case oGate:
		r.Status, r.Reason, r.Error = store.StatusCancelled, engine.ReasonBenchGate, "gate signoff has no answer"
	}
	sctx := context.WithoutCancel(ctx)
	if err := e.st.CreateRun(sctx, r); err != nil {
		return nil, err
	}
	if r.Status != store.StatusSucceeded && r.Status != store.StatusFailed {
		return r, errors.New(r.Error)
	}
	p := &store.ScoringPass{RunID: r.ID, Trigger: store.TriggerBench, Status: store.PassDone, StartedAt: now, EndedAt: now}
	if err := e.st.BeginScoringPass(sctx, p); err != nil {
		return nil, err
	}
	s := &store.Score{PassID: p.ID, RunID: r.ID, Scorer: score.CorrectnessName, ScorerSlug: score.CorrectnessSlug, Target: store.TargetTask,
		Judge: store.JudgeSandboxed, CreatedAt: now}
	switch o {
	case oPartial:
		s.Label, s.Score, s.Reason = "partial", 0.5, "one criterion holds"
	case oJudgeError:
		s.Error = "the sandbox would not start"
	case oRunFailed:
		s.Label, s.Reason = "fail", "nothing changed"
	default:
		s.Label, s.Score, s.Passed, s.Reason = "pass", 1, true, "all criteria hold"
	}
	if err := e.st.AddScore(sctx, s); err != nil {
		return nil, err
	}
	if r.Status == store.StatusFailed {
		return r, errors.New(r.Error)
	}
	return r, nil
}

func openStore(t *testing.T) store.Store {
	t.Helper()
	st, err := sqlite.Open(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	return st
}

// start plans, preflights and begins a bench run.
func start(t *testing.T, d Deps, f *spec.Factory, res *resolve.Resolution, req PlanRequest) (*Plan, *store.BenchRun, []*store.BenchTrial) {
	t.Helper()
	p, err := MakePlan(f, res, req)
	if err != nil {
		t.Fatal(err)
	}
	if err := Preflight(ctx, d, f, p, Options{}); err != nil {
		t.Fatal(err)
	}
	b := &store.BenchRun{Factory: "trio", FactoryHash: "hash-1", Deliver: "report"}
	trials, err := Begin(ctx, d, b, p)
	if err != nil {
		t.Fatal(err)
	}
	return p, b, trials
}

func statuses(t *testing.T, st store.Store, benchID string) map[string]string {
	t.Helper()
	trials, err := st.BenchTrials(ctx, benchID)
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]string{}
	for _, tr := range trials {
		out[tr.Key()] = tr.Status
	}
	return out
}

func TestExecuteTrio(t *testing.T) {
	_, f, res := trio(t)
	st := openStore(t)
	fe := newFakeEngine(st, map[string]outcome{
		"opus/alpha/1":   oPartial,
		"sonnet/beta/1":  oRunFailed,
		"opus/beta/2":    oGate,
		"sonnet/gamma/2": oNoStart,
		"opus/gamma/2":   oJudgeError,
	})
	var mu sync.Mutex
	var updates []string
	d := Deps{Engine: fe, Store: st, OnTrial: func(u TrialUpdate) {
		mu.Lock()
		defer mu.Unlock()
		updates = append(updates, u.Trial.Key()+":"+u.Trial.Status)
	}}
	p, b, trials := start(t, d, f, res, PlanRequest{Suite: "trio", Trials: 2})
	if len(fe.reqs) != 2 || fe.reqs[0].Bench.Configuration != "sonnet" || fe.reqs[1].Bench.Configuration != "opus" {
		t.Fatalf("preflight requests %+v", fe.reqs)
	}
	result, err := Execute(ctx, d, f, p, b, trials, 1, Options{})
	if err != nil {
		t.Fatal(err)
	}
	if result.Cancelled || !result.Errored() || b.Status != store.BenchFinished || b.EndedAt.IsZero() {
		t.Errorf("result %+v bench %+v", result, b)
	}
	want := map[string]string{
		"sonnet/alpha/1": store.TrialPassed, "opus/alpha/1": store.TrialFailed,
		"sonnet/beta/1": store.TrialFailed, "opus/beta/1": store.TrialPassed,
		"sonnet/gamma/1": store.TrialPassed, "opus/gamma/1": store.TrialPassed,
		"sonnet/alpha/2": store.TrialPassed, "opus/alpha/2": store.TrialPassed,
		"sonnet/beta/2": store.TrialPassed, "opus/beta/2": store.TrialIncomplete,
		"sonnet/gamma/2": store.TrialErrored, "opus/gamma/2": store.TrialErrored,
	}
	got := statuses(t, st, b.ID)
	for k, v := range want {
		if got[k] != v {
			t.Errorf("%s: %s, want %s", k, got[k], v)
		}
	}
	if result.Counts[store.TrialPassed] != 7 || result.Counts[store.TrialFailed] != 2 || result.Counts[store.TrialIncomplete] != 1 || result.Counts[store.TrialErrored] != 2 {
		t.Errorf("counts %v", result.Counts)
	}
	stored, _ := st.BenchTrials(ctx, b.ID)
	for _, tr := range stored {
		judged := tr.Status == store.TrialPassed || tr.Status == store.TrialFailed || tr.Key() == "opus/gamma/2"
		if judged && tr.PassID == 0 || tr.Status != store.TrialErrored && tr.RunID == "" || tr.EndedAt.IsZero() {
			t.Errorf("trial %+v", tr)
		}
		if tr.Key() == "sonnet/gamma/2" && !strings.Contains(tr.Error, "no Claude token") || tr.Key() == "opus/gamma/2" && !strings.Contains(tr.Error, "correctness judge: the sandbox would not start") {
			t.Errorf("trial error %+v", tr)
		}
	}
	if len(updates) != 24 || updates[0] != "sonnet/alpha/1:running" || updates[1] != "sonnet/alpha/1:passed" {
		t.Errorf("updates %v", updates)
	}
	sb, _ := st.GetBenchRun(ctx, b.ID)
	if sb.Status != store.BenchFinished || strings.Join(sb.Tasks, ",") != "alpha,beta,gamma" || sb.Trials != 2 || sb.SuiteName != "Trio" {
		t.Errorf("stored bench %+v", sb)
	}
}

func TestExecuteDocsBenchmarks(t *testing.T) {
	f := loadTree(t, filepath.Join("..", "..", "testdata", "factories", "spec-examples", "docs-benchmarks"))
	st := openStore(t)
	fe := newFakeEngine(st, nil)
	d := Deps{Engine: fe, Store: st}
	p, b, trials := start(t, d, f, resolve.Resolve(f), PlanRequest{Suite: "implementation-bench"})
	result, err := Execute(ctx, d, f, p, b, trials, 1, Options{})
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Trials) != 2 || result.Counts[store.TrialPassed] != 2 || result.Errored() {
		t.Errorf("result %+v", result.Counts)
	}
	if fe.reqs[2].Stage != "implement" || fe.reqs[2].Overrides == nil || fe.reqs[2].Overrides.Configuration != "opus-claude-code" {
		t.Errorf("request %+v", fe.reqs[2])
	}
}

func TestExecuteJobs(t *testing.T) {
	_, f, res := trio(t)
	st := openStore(t)
	fe := newFakeEngine(st, nil)
	d := Deps{Engine: fe, Store: st}
	p, b, trials := start(t, d, f, res, PlanRequest{Suite: "trio", Trials: 2})
	result, err := Execute(ctx, d, f, p, b, trials, 2, Options{})
	if err != nil {
		t.Fatal(err)
	}
	if result.Counts[store.TrialPassed] != 12 || fe.maxActive != 2 {
		t.Errorf("counts %v, at most %d at once", result.Counts, fe.maxActive)
		for _, tr := range result.Trials {
			t.Logf("%s %s %s", tr.Key(), tr.Status, tr.Error)
		}
	}
}

// TestCancelAndResume interrupts the third trial, then resumes: only the
// missing trials run, each once.
func TestCancelAndResume(t *testing.T) {
	_, f, res := trio(t)
	st := openStore(t)
	fe := newFakeEngine(st, map[string]outcome{"sonnet/beta/1": oBlock})
	fe.started = make(chan string, 20)
	d := Deps{Engine: fe, Store: st}
	p, b, trials := start(t, d, f, res, PlanRequest{Suite: "trio"})
	cctx, cancel := context.WithCancel(ctx)
	go func() {
		for k := range fe.started {
			if k == "sonnet/beta/1" {
				cancel()
				return
			}
		}
	}()
	result, err := Execute(cctx, d, f, p, b, trials, 1, Options{})
	if err != nil {
		t.Fatal(err)
	}
	if !result.Cancelled || b.Status != store.BenchCancelled {
		t.Fatalf("result %+v bench %s", result.Counts, b.Status)
	}
	got := statuses(t, st, b.ID)
	if got["sonnet/alpha/1"] != store.TrialPassed || got["opus/alpha/1"] != store.TrialPassed || got["sonnet/beta/1"] != store.TrialPending || got["opus/gamma/1"] != store.TrialPending {
		t.Fatalf("after Ctrl-C %v", got)
	}

	sb, _ := st.GetBenchRun(ctx, events.ShortID(b.ID))
	if _, _, err := ResumePlan(ctx, st, f, res, sb, "hash-2"); !errors.Is(err, ErrChanged) {
		t.Errorf("changed factory: %v", err)
	}
	rp, missing, err := ResumePlan(ctx, st, f, res, sb, "hash-1")
	if err != nil {
		t.Fatal(err)
	}
	var keys []string
	for _, m := range missing {
		keys = append(keys, m.Key())
	}
	if strings.Join(keys, " ") != "sonnet/beta/1 opus/beta/1 sonnet/gamma/1 opus/gamma/1" {
		t.Fatalf("missing %v", keys)
	}
	fe.outcomes = nil
	fe.started = nil
	result, err = Execute(ctx, d, f, rp, sb, missing, 1, Options{})
	if err != nil || result.Cancelled || sb.Status != store.BenchFinished || result.Counts[store.TrialPassed] != 4 {
		t.Fatalf("resume %+v %v", result, err)
	}
	for k, n := range fe.runs {
		if want := map[bool]int{true: 2, false: 1}[k == "sonnet/beta/1"]; n != want {
			t.Errorf("%s ran %d times, want %d", k, n, want)
		}
	}
	if _, _, err := ResumePlan(ctx, st, f, res, sb, "hash-1"); !errors.Is(err, engine.ErrUsage) {
		t.Errorf("finished bench run resumed: %v", err)
	}
}

func TestPreflightFails(t *testing.T) {
	_, f, res := trio(t)
	st := openStore(t)
	fe := newFakeEngine(st, nil)
	fe.preflt = errors.New("no Claude token")
	p, _ := MakePlan(f, res, PlanRequest{Suite: "trio"})
	if err := Preflight(ctx, Deps{Engine: fe, Store: st}, f, p, Options{}); err == nil || !strings.Contains(err.Error(), "configuration sonnet: no Claude token") {
		t.Errorf("preflight: %v", err)
	}
}
