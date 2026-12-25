package main

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ringmaster217/fctl/internal/golden"
	"github.com/ringmaster217/fctl/pkg/auth"
	"github.com/ringmaster217/fctl/pkg/engine"
	"github.com/ringmaster217/fctl/pkg/events"
	"github.com/ringmaster217/fctl/pkg/store"
)

const goldenRunID = "0abcdefghjkmnpqr"

// fakeRunner publishes a scripted run on the bus.
type fakeRunner struct {
	bus  *events.Bus
	evs  []events.Event
	rec  *store.Run
	err  error
	req  engine.TaskRequest
	wait bool // block until ctx is cancelled

	resumed, cancelled string
	opts               engine.ResumeOptions
}

func (f *fakeRunner) Run(ctx context.Context, req engine.TaskRequest) (*store.Run, error) {
	f.req = req
	for _, ev := range f.evs {
		ev.RunID = goldenRunID
		f.bus.Publish(ev)
	}
	if f.wait {
		<-ctx.Done()
	}
	return f.rec, f.err
}

func (f *fakeRunner) Resume(ctx context.Context, runID string, opts engine.ResumeOptions) (*store.Run, error) {
	f.resumed, f.opts = runID, opts
	return f.Run(ctx, engine.TaskRequest{})
}

func (f *fakeRunner) Cancel(_ context.Context, runID string) (*store.Run, error) {
	f.cancelled = runID
	return f.rec, f.err
}

func useRunner(t *testing.T, f *fakeRunner) {
	t.Helper()
	old := newTaskRunner
	newTaskRunner = func(_ context.Context, _ *globalFlags, bus *events.Bus, _ io.Writer, _ engine.GateResponder) (taskRunner, func(), error) {
		start := time.Date(2026, 12, 21, 10, 0, 0, 0, time.UTC)
		n := 0
		bus.Now = func() time.Time { n++; return start.Add(time.Duration(n) * time.Second) }
		f.bus = bus
		return f, func() {}, nil
	}
	t.Cleanup(func() { newTaskRunner = old })
}

func scriptedRun() []events.Event {
	ph := func(t events.Type, p events.Phase, note string) events.Event {
		return events.Event{Type: t, Data: events.PhaseData{Phase: p, Note: note}}
	}
	u := events.Usage{InputTokens: 1200, OutputTokens: 340, CacheReadTokens: 9000, CostUSD: 0.0412}
	return []events.Event{
		{Type: events.RunStarted, Data: events.RunStartedData{Factory: "widget factory", Worker: "foreman", Mode: "draft-pr", ModeSource: "default", Task: "Fix the failing test"}},
		ph(events.PhaseStarted, events.PhasePreflight, ""), ph(events.PhaseFinished, events.PhasePreflight, ""),
		ph(events.PhaseStarted, events.PhaseClone, ""), ph(events.PhaseFinished, events.PhaseClone, "1 repository"),
		ph(events.PhaseStarted, events.PhaseSetup, ""),
		{Type: events.SetupOutput, Data: events.OutputData{Index: 0, Command: "npm ci", Stream: "stdout", Line: "added 12 packages"}},
		ph(events.PhaseFinished, events.PhaseSetup, "1 command"),
		ph(events.PhaseStarted, events.PhaseAgent, ""),
		{Type: events.ToolStarted, Data: events.ToolData{ID: "t1", Name: "Bash", Input: "npm test"}},
		{Type: events.ToolFinished, Data: events.ToolData{ID: "t1", Name: "Bash", Output: "1 failing", IsError: true}},
		{Type: events.UsageUpdated, Data: events.UsageData{Usage: u, Turns: 3}},
		{Type: events.HarnessMessage, Data: events.MessageData{Role: "assistant", Text: "The test compared against a stale fixture.\nI updated it."}},
		{Type: events.ResultCollected, Data: events.ResultData{Summary: "Updated the stale fixture.", Source: "result.json"}},
		ph(events.PhaseFinished, events.PhaseAgent, ""),
		ph(events.PhaseStarted, events.PhaseCommit, ""), ph(events.PhaseFinished, events.PhaseCommit, "1 of 1 repository changed"),
		ph(events.PhaseStarted, events.PhaseDeliver, ""),
		{Type: events.DeliveryDone, Data: events.DeliveryData{Mode: "draft-pr", Outcome: "opened", PRs: []string{"https://github.com/acme/widget/pull/7"}}},
		ph(events.PhaseFinished, events.PhaseDeliver, "opened"),
		{Type: events.RunFinished, Data: events.RunFinishedData{Status: "succeeded", Usage: u}},
	}
}

func succeededRecord() *store.Run {
	start := time.Date(2026, 12, 21, 10, 0, 0, 0, time.UTC)
	return &store.Run{ID: goldenRunID, Factory: "widget factory", Task: "Fix the failing test", TaskSource: "argument", Worker: "foreman",
		Mode: "draft-pr", ModeSource: "default", Status: store.StatusSucceeded, Phase: "deliver", StartedAt: start, EndedAt: start.Add(83 * time.Second),
		Usage: events.Usage{InputTokens: 1200, OutputTokens: 340, CacheReadTokens: 9000, CostUSD: 0.0412}, Turns: 3, ResultSource: "result.json",
		Delivery: store.Delivery{Outcome: "opened", PRs: []string{"https://github.com/acme/widget/pull/7"}, Changed: true}}
}

func TestRunGolden(t *testing.T) {
	dir := initFactory(t, nil)
	for _, c := range []struct {
		name string
		args []string
	}{
		{"lines", nil},
		{"json", []string{"--output", "json"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := &fakeRunner{evs: scriptedRun(), rec: succeededRecord()}
			useRunner(t, f)
			args := append(append([]string{"--factory", dir}, c.args...), "run", "Fix the failing test")
			code, out, errs := runIn(t, "", args...)
			if code != 0 {
				t.Fatalf("exit %d: %s", code, errs)
			}
			golden.Assert(t, filepath.Join("testdata", "run", c.name+".stdout"), []byte(out))
			golden.Assert(t, filepath.Join("testdata", "run", c.name+".stderr"), []byte(errs))
			if f.req.Task != "Fix the failing test" || f.req.TaskSource != "argument" || f.req.FactoryDir != dir || f.req.Timeout != engine.DefaultTimeout {
				t.Fatalf("request %+v", f.req)
			}
		})
	}
}

func TestRunTaskSources(t *testing.T) {
	dir := initFactory(t, nil)
	task := filepath.Join(t.TempDir(), "task.md")
	if err := os.WriteFile(task, []byte("  Do the thing\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		stdin string
		args  []string
		code  int
		task  string
		src   string
		err   string
	}{
		{"", []string{"--file", task}, 0, "Do the thing", "file " + task, ""},
		{"from stdin\n", nil, 0, "from stdin", "stdin", ""},
		{"from dash", []string{"-"}, 0, "from dash", "stdin", ""},
		{"ignored", []string{"arg task"}, 0, "arg task", "argument", ""},
		{"", []string{"--file", task, "arg"}, 2, "", "", "not both"},
		{"", nil, 2, "", "", "is empty"},
		{"", []string{"a", "b"}, 2, "", "", "accepts at most 1 arg"},
		{"", []string{"x", "--deliver", "report", "--worker", "w", "--pr", "", "--out", "o", "--timeout", "5m", "--keep-sandbox"}, 0, "x", "argument", ""},
	} {
		f := &fakeRunner{rec: succeededRecord()}
		useRunner(t, f)
		code, _, errs := runIn(t, c.stdin, append([]string{"--factory", dir, "run"}, c.args...)...)
		if code != c.code || (c.err != "" && !strings.Contains(errs, c.err)) {
			t.Errorf("%v: exit %d %q", c.args, code, errs)
			continue
		}
		if c.code == 0 && (f.req.Task != c.task || f.req.TaskSource != c.src) {
			t.Errorf("%v: request %+v", c.args, f.req)
		}
	}
	// Flags reach the request.
	f := &fakeRunner{rec: succeededRecord()}
	useRunner(t, f)
	runIn(t, "", "--factory", dir, "run", "x", "--deliver", "local", "--worker", "w", "--out", "o", "--timeout", "5m", "--keep-sandbox")
	if f.req.Deliver != "local" || f.req.Worker != "w" || f.req.OutDir != "o" || f.req.Timeout != 5*time.Minute || !f.req.KeepSandbox {
		t.Fatalf("%+v", f.req)
	}
	runIn(t, "", "--factory", dir, "run", "x", "--start-at", "implement", "--skip", "spec,review", "--skip", "docs")
	if f.req.StartAt != "implement" || !slices.Equal(f.req.Skip, []string{"spec", "review", "docs"}) || f.req.Stage != "" {
		t.Fatalf("%+v", f.req)
	}
	runIn(t, "", "--factory", dir, "run", "x", "--stage", "review")
	if f.req.Stage != "review" {
		t.Fatalf("%+v", f.req)
	}
}

func TestRunOutcomes(t *testing.T) {
	dir := initFactory(t, nil)
	failedRec := succeededRecord()
	failedRec.Status, failedRec.Reason, failedRec.Error = store.StatusFailed, "setup-failed", "setup command 1 exited 7"
	failedRec.Delivery = store.Delivery{}
	cancelled := succeededRecord()
	cancelled.Status = store.StatusCancelled
	local := succeededRecord()
	local.Delivery = store.Delivery{Outcome: "exported", PatchDir: "/tmp/out", Note: "fetch the commits:\n  git fetch ...", Changed: true}
	paused := succeededRecord()
	paused.Status, paused.Gate, paused.Stage, paused.Delivery = store.StatusAwaitingGate, "schema_signoff", "spec", store.Delivery{}
	report := succeededRecord()
	report.Delivery = store.Delivery{Outcome: "reported", Report: "The answer is 42.", Note: "the agent changed code anyway"}
	for _, c := range []struct {
		name   string
		f      *fakeRunner
		code   int
		stdout string
		stderr string
	}{
		{"failed", &fakeRunner{rec: failedRec, err: errors.New("setup command 1 exited 7")}, 1, "", "run 0abcdef failed (setup-failed): setup command 1 exited 7"},
		{"cancelled", &fakeRunner{rec: cancelled, err: context.Canceled}, 130, "", "run 0abcdef was cancelled"},
		{"paused", &fakeRunner{rec: paused, err: engine.ErrPaused}, 3, "", "gate schema_signoff of stage spec\nfctl: answer it with: fctl runs resume 0abcdef --answer"},
		{"preflight", &fakeRunner{err: &engine.PreflightError{Report: auth.Report{{Name: "secrets", Detail: "no value for API_KEY"}}}}, 1, "", "FAIL  secrets  no value for API_KEY"},
		{"usage", &fakeRunner{err: errors.Join(engine.ErrUsage, errors.New("--pr is only used with --deliver update-pr"))}, 2, "", "--pr is only used"},
		{"local", &fakeRunner{rec: local}, 0, "Exported to /tmp/out\n\nNote: fetch the commits:\n  git fetch ...\n", ""},
		{"report", &fakeRunner{rec: report}, 0, "\nThe answer is 42.\n\nNote: the agent changed code anyway\n", ""},
	} {
		useRunner(t, c.f)
		code, out, errs := runIn(t, "", "--factory", dir, "run", "x")
		if code != c.code || (c.stdout != "" && out != c.stdout) || !strings.Contains(errs, c.stderr) {
			t.Errorf("%s: exit %d\nstdout %q\nstderr %q", c.name, code, out, errs)
		}
	}
}

func TestLiveView(t *testing.T) {
	var buf strings.Builder
	start := time.Date(2026, 12, 21, 10, 0, 0, 0, time.UTC)
	clock := start
	v := newLiveView(&buf, func() time.Time { return clock })
	for _, ev := range scriptedRun()[:12] {
		ev.RunID = goldenRunID
		clock = clock.Add(5 * time.Second)
		v.event(ev)
	}
	v.done()
	out := buf.String()
	for _, want := range []string{"\r\x1b[K", "0abcdef · agent · Bash: npm test", "1m0s", "11k tokens · $0.04", "clone: done (1 repository)\n"} {
		if !strings.Contains(out, want) {
			t.Errorf("live view lacks %q:\n%q", want, out)
		}
	}
	if strings.Contains(out, "phase: started") || strings.HasSuffix(out, "\n") {
		t.Errorf("unexpected output %q", out)
	}
}
