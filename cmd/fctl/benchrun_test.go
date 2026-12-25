package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ringmaster217/fctl/internal/golden"
	"github.com/ringmaster217/fctl/pkg/bench"
	"github.com/ringmaster217/fctl/pkg/engine"
	"github.com/ringmaster217/fctl/pkg/events"
	"github.com/ringmaster217/fctl/pkg/score"
	"github.com/ringmaster217/fctl/pkg/store"
	"github.com/ringmaster217/fctl/pkg/store/sqlite"
)

const trioFactoryYAML = `schemaVersion: "0.2.0"
name: trio
repositories:
  - owner: acme
    name: widget
workerDefaults:
  harness:
    type: claude-code
    model: claude-sonnet-5-5
  runner: linux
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

const trioSuiteYAML = `name: Trio
worker: implementer
configurations:
  - name: sonnet
    workers:
      - worker: implementer
        model: claude-sonnet-5-5
  - name: opus
    workers:
      - worker: implementer
        harness:
          type: claude-code
          model: claude-opus-5-5
tasks:
  - alpha
  - beta
  - gamma
`

func trioTaskYAML(title, tags, extra string) string {
	return "title: " + strings.ToUpper(title[:1]) + title[1:] + "\nprompt: Do " + title + ".\nsuccessCriteria: " + title + " is done.\ntags: [" + tags + "]\nstartingRepoRefs:\n  - github.com:acme/widget@" + benchPin + "\n" + extra
}

// trioFactoryDir is a three-task suite with two configurations and a
// scorer on its worker.
func trioFactoryDir(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	for p, c := range map[string]string{
		"factory.yaml":                     trioFactoryYAML,
		"runners/linux.yaml":               "description: test\nplatform:\n  os: linux\n  linux:\n    dockerImage: runner:test\n",
		"workers/foreman/worker.md":        "---\nworkerRole: foreman\n---\nYou coordinate.\n",
		"workers/implementer/worker.md":    "---\nworkerRole: implement\n---\nYou build.\n",
		"benchmarks/trio/suite.yaml":       trioSuiteYAML,
		"benchmarks/trio/tasks/alpha.yaml": trioTaskYAML("alpha", "quick", "x-fctl:\n  gateAnswers:\n    signoff: approved\n"),
		"benchmarks/trio/tasks/beta.yaml":  trioTaskYAML("beta", "quick, api", ""),
		"benchmarks/trio/tasks/gamma.yaml": trioTaskYAML("gamma", "slow", ""),
		"scorers/care/scorer.md":           "---\nname: Care\nworkers: [implementer]\nlabels:\n  - value: good\n    score: 1\n  - value: bad\n    score: 0\npassingScore: 1\n---\nJudge.\n",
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

// cliBenchEngine writes each trial's run and bench pass to the store, with
// deterministic run IDs, as the engine would.
type cliBenchEngine struct {
	state    string
	outcomes map[string]string // by configuration/task/trial: pass (default), partial, gate, no-start, judge-error
	preflt   error

	mu   sync.Mutex
	n    int
	reqs []engine.TaskRequest
}

func (e *cliBenchEngine) Preflight(context.Context, engine.TaskRequest) error { return e.preflt }

func (e *cliBenchEngine) Run(ctx context.Context, req engine.TaskRequest) (*store.Run, error) {
	b := req.Bench
	key := fmt.Sprintf("%s/%s/%d", b.Configuration, b.Task, b.Trial)
	e.mu.Lock()
	e.n++
	id := fmt.Sprintf("0t%02dr00000000000", e.n)
	e.reqs = append(e.reqs, req)
	o := e.outcomes[key]
	e.mu.Unlock()
	if o == "no-start" {
		return nil, errors.New("pulling runner:test: not found")
	}
	st, err := sqlite.Open(ctx, e.state)
	if err != nil {
		return nil, err
	}
	defer func() { _ = st.Close() }()
	at := time.Date(2026, 12, 23, 9, 0, 0, 0, time.UTC)
	r := &store.Run{ID: id, Task: req.Task, TaskSource: req.TaskSource, Worker: req.Worker, Status: store.StatusSucceeded, StartedAt: at, EndedAt: at.Add(time.Minute),
		Bench: b, Usage: events.Usage{CostUSD: 0.25}}
	if o == "gate" {
		r.Status, r.Reason, r.Error = store.StatusCancelled, engine.ReasonBenchGate, "gate signoff of implement has no answer in the task's x-fctl.gateAnswers"
	}
	if err := st.CreateRun(ctx, r); err != nil {
		return nil, err
	}
	if r.Status != store.StatusSucceeded {
		return r, errors.New(r.Error)
	}
	p := &store.ScoringPass{RunID: id, Trigger: store.TriggerBench, Status: store.PassDone, StartedAt: at, EndedAt: at}
	if err := st.BeginScoringPass(ctx, p); err != nil {
		return nil, err
	}
	s := &store.Score{PassID: p.ID, RunID: id, Scorer: score.CorrectnessName, ScorerSlug: score.CorrectnessSlug, Target: store.TargetTask, Judge: store.JudgeSandboxed,
		Label: "pass", Score: 1, Passed: true, Reason: "every criterion holds", CreatedAt: at}
	switch o {
	case "partial":
		s.Label, s.Score, s.Passed, s.Reason = "partial", 0.5, false, "the test is missing"
	case "judge-error":
		s.Label, s.Score, s.Passed, s.Reason, s.Error = "", 0, false, "", "the sandbox would not start"
	}
	return r, st.AddScore(ctx, s)
}

func useBenchEngine(t *testing.T, e *cliBenchEngine) {
	t.Helper()
	oldE, oldID := newBenchEngine, newBenchID
	newBenchEngine = func(context.Context, *globalFlags, *events.Bus, io.Writer) (bench.Engine, func(), error) {
		return e, func() {}, nil
	}
	newBenchID = func() string { return "0bench0000000001" }
	t.Cleanup(func() { newBenchEngine, newBenchID = oldE, oldID })
}

func TestBenchRunDryRunGolden(t *testing.T) {
	factory := trioFactoryDir(t)
	for _, c := range []struct {
		name string
		args []string
	}{
		{"dry-run", nil},
		{"dry-run-filtered", []string{"--config", "opus", "--tag", "quick", "--trials", "2"}},
	} {
		for _, format := range []string{"text", "json"} {
			t.Run(c.name+"-"+format, func(t *testing.T) {
				e := &cliBenchEngine{state: t.TempDir()}
				useBenchEngine(t, e)
				args := append([]string{"--state-dir", e.state, "--factory", factory, "--output", format, "bench", "run", "trio", "--dry-run"}, c.args...)
				code, out, errs := runIn(t, "", args...)
				if code != 0 {
					t.Fatalf("exit %d: %s", code, errs)
				}
				ext := ".txt"
				if format == "json" {
					ext = ".json"
				}
				golden.Assert(t, filepath.Join("testdata", "bench", "run-"+c.name+ext), []byte(out))
				if len(e.reqs) != 0 {
					t.Errorf("--dry-run started %d trials", len(e.reqs))
				}
			})
		}
	}
}

func TestBenchRun(t *testing.T) {
	factory := trioFactoryDir(t)
	e := &cliBenchEngine{state: t.TempDir(), outcomes: map[string]string{"opus/alpha/1": "partial", "sonnet/beta/1": "gate", "opus/gamma/1": "judge-error"}}
	useBenchEngine(t, e)
	code, out, errs := runIn(t, "", "--state-dir", e.state, "--factory", factory, "bench", "run", "Trio")
	if code != 1 || !strings.Contains(errs, "1 of 6 trials errored") {
		t.Fatalf("exit %d\n%s\n%s", code, out, errs)
	}
	golden.Assert(t, filepath.Join("testdata", "bench", "run.txt"), []byte(out))
	golden.Assert(t, filepath.Join("testdata", "bench", "run-progress.txt"), []byte(errs))
	if r := e.reqs[0]; r.Worker != "implementer" || r.Deliver != "" || r.Bench.BenchID != "0bench0000000001" || r.GateAnswers["signoff"] != "approved" || r.Overrides == nil {
		t.Errorf("request %+v", r)
	}
	st, err := sqlite.Open(context.Background(), e.state)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = st.Close() }()
	b, err := st.GetBenchRun(context.Background(), "0bench0")
	if err != nil || b.Status != store.BenchFinished || b.Deliver != "report" || b.FactoryHash == "" || b.Suite != "trio" {
		t.Fatalf("bench %+v %v", b, err)
	}
	// A finished bench run cannot be resumed.
	if code, _, errs := runIn(t, "", "--state-dir", e.state, "--factory", factory, "bench", "run", "--resume", "0bench0"); code != 2 || !strings.Contains(errs, "already finished") {
		t.Errorf("resume finished: %d %q", code, errs)
	}
}

func TestBenchRunResume(t *testing.T) {
	factory := trioFactoryDir(t)
	e := &cliBenchEngine{state: t.TempDir()}
	useBenchEngine(t, e)
	// A cancelled bench run with two trials done and four to go.
	ctx := context.Background()
	st, err := sqlite.Open(ctx, e.state)
	if err != nil {
		t.Fatal(err)
	}
	hash, _ := engine.FactoryHash(factory)
	b := &store.BenchRun{ID: "0bench0000000002", Suite: "trio", SuiteName: "Trio", Factory: "trio", FactoryHash: hash, Configurations: []string{"sonnet", "opus"},
		Tasks: []string{"alpha", "beta", "gamma"}, Trials: 1, Deliver: "report", Status: store.BenchCancelled, StartedAt: time.Date(2026, 12, 23, 8, 0, 0, 0, time.UTC)}
	if err := st.CreateBenchRun(ctx, b); err != nil {
		t.Fatal(err)
	}
	for i, k := range []string{"sonnet/alpha", "opus/alpha", "sonnet/beta", "opus/beta", "sonnet/gamma", "opus/gamma"} {
		c, task, _ := strings.Cut(k, "/")
		status := store.TrialPending
		if i < 2 {
			status = store.TrialPassed
		}
		if err := st.AddBenchTrial(ctx, &store.BenchTrial{BenchID: b.ID, Configuration: c, Task: task, Trial: 1, Status: status}); err != nil {
			t.Fatal(err)
		}
	}
	_ = st.Close()

	code, out, errs := runIn(t, "", "--state-dir", e.state, "--factory", factory, "bench", "run", "--resume", "0bench0000000002", "--dry-run")
	if code != 0 || !strings.Contains(out, "Matrix (4 trials)") || strings.Contains(out, "alpha  #1") {
		t.Fatalf("resume --dry-run: %d\n%s\n%s", code, out, errs)
	}
	code, out, errs = runIn(t, "", "--state-dir", e.state, "--factory", factory, "bench", "run", "trio", "--resume", "0bench0000000002")
	if code != 0 || len(e.reqs) != 4 || e.reqs[0].Bench.Task != "beta" {
		t.Fatalf("resume: %d %d runs\n%s\n%s", code, len(e.reqs), out, errs)
	}
	if !strings.Contains(out, "4 trials: 4 passed") {
		t.Errorf("summary:\n%s", out)
	}

	// The factory changed: the resume is refused.
	if err := os.WriteFile(filepath.Join(factory, "benchmarks", "trio", "tasks", "gamma.yaml"), []byte(trioTaskYAML("gamma", "slow, changed", "")), 0o644); err != nil {
		t.Fatal(err)
	}
	code, _, errs = runIn(t, "", "--state-dir", e.state, "--factory", factory, "bench", "run", "--resume", "0bench0000000002")
	if code != 1 || !strings.Contains(errs, "the factory changed since the bench run started") {
		t.Errorf("changed factory: %d %q", code, errs)
	}
}

func TestBenchRunRefusals(t *testing.T) {
	factory := trioFactoryDir(t)
	e := &cliBenchEngine{state: t.TempDir()}
	useBenchEngine(t, e)
	for _, c := range []struct {
		args []string
		code int
		err  string
	}{
		{[]string{"bench", "run", "trio", "--trials", "4"}, 2, "starts 24 trials (at least 48 judges); pass --yes"},
		{[]string{"bench", "run", "trio", "--deliver", "draft-pr"}, 2, "delivers as report or local"},
		{[]string{"bench", "run", "trio", "--out", "x"}, 2, "--out is only used with --deliver local"},
		{[]string{"bench", "run", "trio", "--jobs", "0"}, 2, "--jobs must be at least 1"},
		{[]string{"bench", "run", "nope"}, 2, `no suite "nope" (suites: trio)`},
		{[]string{"bench", "run", "trio", "--config", "haiku"}, 2, `no configuration "haiku"`},
		{[]string{"bench", "run", "--resume", "0zzz"}, 1, "0zzz"},
		{[]string{"bench", "run", "--resume", "0bench", "--task", "alpha"}, 2, "--resume runs the bench run as it was planned"},
		{[]string{"bench", "run"}, 2, "accepts 1 arg"},
	} {
		code, _, errs := runIn(t, "", append([]string{"--state-dir", e.state, "--factory", factory}, c.args...)...)
		if code != c.code || !strings.Contains(errs, c.err) {
			t.Errorf("%v: exit %d %q, want %d %q", c.args, code, errs, c.code, c.err)
		}
	}
	if len(e.reqs) != 0 {
		t.Errorf("%d trials started", len(e.reqs))
	}
	e.preflt = errors.New("no Claude token for worker implementer")
	code, _, errs := runIn(t, "", "--state-dir", e.state, "--factory", factory, "bench", "run", "trio", "--config", "opus")
	if code != 1 || !strings.Contains(errs, "configuration opus: no Claude token") {
		t.Errorf("preflight: %d %q", code, errs)
	}
	st, _ := sqlite.Open(context.Background(), e.state)
	defer func() { _ = st.Close() }()
	if bs, _ := st.ListBenchRuns(context.Background(), ""); len(bs) != 0 {
		t.Errorf("a failed preflight recorded %d bench runs", len(bs))
	}
}

func TestBenchRunJobs(t *testing.T) {
	factory := trioFactoryDir(t)
	e := &cliBenchEngine{state: t.TempDir()}
	useBenchEngine(t, e)
	code, out, errs := runIn(t, "", "--state-dir", e.state, "--factory", factory, "--output", "json", "bench", "run", "trio", "--jobs", "2", "--trials", "2")
	if code != 0 || len(e.reqs) != 12 || !strings.Contains(out, `"status": "finished"`) {
		t.Fatalf("exit %d, %d runs\n%s\n%s", code, len(e.reqs), out, errs)
	}
}
