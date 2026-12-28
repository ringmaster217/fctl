package engine

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/ringmaster217/fctl/pkg/backlog"
	"github.com/ringmaster217/fctl/pkg/events"
	"github.com/ringmaster217/fctl/pkg/fault"
	"github.com/ringmaster217/fctl/pkg/harness"
	"github.com/ringmaster217/fctl/pkg/sandbox"
	"github.com/ringmaster217/fctl/pkg/store"
)

// ResumeOptions are fctl runs resume's flags.
type ResumeOptions struct {
	// Answer answers the gate the run is waiting at.
	Answer *Answer
	// AllowFactoryChange resumes on a changed factory when every stage on
	// the run's path still exists.
	AllowFactoryChange bool
	// Timeout limits the resumed run; 0 means what the run had left of its
	// own timeout (or all of it again, when it had run out).
	Timeout     time.Duration
	KeepSandbox bool
	// NoScore skips the automatic scoring pass after the run.
	NoScore bool
}

// Resume errors.
var (
	// ErrNotResumable is wrapped when the run succeeded.
	ErrNotResumable = errors.New("the run cannot be resumed")
	// ErrFactoryChanged is wrapped when the factory differs from the one
	// the run started with and AllowFactoryChange was not given.
	ErrFactoryChanged = errors.New("the factory changed since the run started")
)

// resumeState is what a resumed run starts from.
type resumeState struct {
	events  []events.Event
	from    store.Status
	reason  string
	changed bool
}

// Resume continues a run that did not succeed: it takes the run's lock,
// checks the factory, replays the event log to rebuild the walk, restarts a
// stage that was mid-flight from its starting bundle (a new attempt, not a
// new visit), re-asks an open gate or takes opts.Answer, and walks on.
// Preflight runs again. Errors before the walk restarts leave the record as
// it was.
func (e *Engine) Resume(ctx context.Context, runID string, opts ResumeOptions) (*store.Run, error) {
	// A lock seen held for a moment can be a child process forked
	// elsewhere in this process that has not exec'd yet (flock follows the
	// open file); a live fctl holds it for good.
	unlock, err := e.Store.Lock(ctx, runID)
	for i := 0; i < 10 && errors.Is(err, store.ErrLocked); i++ {
		time.Sleep(50 * time.Millisecond)
		unlock, err = e.Store.Lock(ctx, runID)
	}
	if err != nil {
		if errors.Is(err, store.ErrLocked) {
			return nil, fault.New(fault.StateLocked,
				fmt.Sprintf("Wait for that process to finish, or stop the run with `fctl runs cancel %s`.", events.ShortID(runID)),
				fmt.Errorf("%w: run %s is still running in another fctl process", ErrUsage, events.ShortID(runID)))
		}
		return nil, err
	}
	defer func() { _ = unlock() }()
	rec, err := e.Store.GetRun(ctx, runID)
	if err != nil {
		return nil, err
	}
	st := &resumeState{from: rec.Status, reason: rec.Reason}
	switch {
	case rec.Status == store.StatusRunning:
		// Its process died without recording it (the lock was free).
		st.from, st.reason = store.StatusFailed, "interrupted"
		sctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), sweepTimeout)
		_ = e.Backend.Sweep(sctx, rec.ID, sandbox.SweepOptions{KeepMarked: true})
		cancel()
	case rec.Status == store.StatusSucceeded:
		return nil, fmt.Errorf("%w: run %s succeeded; there is nothing to resume", ErrNotResumable, events.ShortID(rec.ID))
	case rec.Bench != nil:
		// Its pins, gate answers and report-only delivery belong to the
		// bench run, which reruns unfinished trials whole.
		return nil, fmt.Errorf("%w: run %s is a trial of bench run %s; fctl bench run --resume %s reruns its unfinished trials",
			ErrNotResumable, events.ShortID(rec.ID), rec.Bench.BenchID, rec.Bench.BenchID)
	case !rec.Status.Resumable():
		return nil, fmt.Errorf("%w: run %s is %s", ErrNotResumable, events.ShortID(rec.ID), rec.Status)
	}
	if opts.Answer != nil && rec.Status != store.StatusAwaitingGate {
		return nil, fmt.Errorf("%w: --answer answers a gate, but run %s is %s, not waiting at one", ErrUsage, events.ShortID(rec.ID), rec.Status)
	}
	hash, err := FactoryHash(rec.FactoryDir)
	if err != nil {
		return nil, err
	}
	if rec.FactoryHash != "" && hash != rec.FactoryHash {
		if !opts.AllowFactoryChange {
			return nil, fmt.Errorf("%w: %s differs from the factory run %s started with; resuming would replay the run against a different blueprint (pass --allow-factory-change to resume anyway)",
				ErrFactoryChanged, rec.FactoryDir, events.ShortID(rec.ID))
		}
		st.changed = true
	}
	if st.events, err = e.Store.Events(ctx, rec.ID, 0); err != nil {
		return nil, err
	}
	if n := len(st.events); n > 0 {
		e.Bus.Continue(rec.ID, st.events[n-1].Seq)
	}

	total := time.Duration(rec.Request.Timeout) * time.Millisecond
	if total <= 0 {
		total = DefaultTimeout
	}
	timeout := opts.Timeout
	if timeout <= 0 {
		timeout = total - activeTime(st.events)
		if timeout <= 0 {
			timeout = total
		}
	}
	parent := ctx
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	q := rec.Request
	req := TaskRequest{FactoryDir: rec.FactoryDir, Task: rec.Task, TaskSource: rec.TaskSource, Worker: q.Worker, Deliver: q.Deliver, PR: q.PR,
		OutDir: q.OutDir, Stage: q.Stage, StartAt: q.StartAt, Skip: q.Skip, Timeout: total, KeepSandbox: opts.KeepSandbox || rec.KeepSandbox, RunID: rec.ID,
		Overrides: rec.Overrides, NoScore: opts.NoScore, Issue: rec.Issue}
	r := &run{e: e, req: req, rec: rec, stored: true, resume: st, answer: opts.Answer, usageDone: rec.Usage,
		prepared: map[string]harness.Install{}, pulled: map[string]bool{}, homes: map[string]bool{}}
	defer r.closeModel(ctx)
	p, err := e.plan(ctx, r, req)
	if err != nil {
		_, err = r.redact(nil, err)
		return nil, err
	}
	r.p = p
	e.Store.RegisterSecrets(rec.ID, r.masker)
	if st.changed {
		rec.FactoryHash = hash
	}
	rec.FactoryCommit, rec.FactoryDirty = factoryVersion(ctx, rec.FactoryDir)
	rec.Status, rec.Reason, rec.Error, rec.EndedAt = store.StatusRunning, "", "", time.Time{}
	rec.Hint, rec.Docs = "", ""
	r.save(ctx)
	r.markIssue(ctx, backlog.Running, "")
	return r.execute(parent, ctx)
}

// replay rebuilds the walk from the stored events, checks that the
// factory still has every stage the run went through, and records the
// resume.
func (r *run) replay(p *plan) error {
	st := r.resume
	for _, ev := range st.events {
		if d, ok := ev.Data.(events.StageStartedData); ok {
			if _, found := p.g.StageByName(d.Stage); !found {
				return fmt.Errorf("%w: the run went through stage %s, which the factory no longer has", ErrFactoryChanged, d.Stage)
			}
		}
	}
	r.mu.Lock()
	for _, ev := range st.events {
		r.w.Apply(ev)
	}
	r.rebuildRecord(st.events, p.single)
	r.mu.Unlock()
	r.emit(context.Background(), events.RunResumed, events.RunResumedData{From: string(st.from), Reason: st.reason, FactoryChanged: st.changed, Blueprint: !p.single})
	return nil
}

// rebuildRecord sets the record's per-stage usage, deliveries and totals
// from the event log: a process that died may have stored events after its
// last record update. r.mu is held.
func (r *run) rebuildRecord(evs []events.Event, single bool) {
	if single {
		return // a run without a blueprint keeps M1's record
	}
	rec := r.rec
	rec.Stages, rec.Deliveries = nil, nil
	var total events.Usage
	for _, ev := range evs {
		switch d := ev.Data.(type) {
		case events.StageFinishedData:
			rec.Stages = append(rec.Stages, store.StageUsage{Attempt: d.Attempt, Stage: d.Stage, Scope: d.Scope, Usage: d.Usage})
			total = total.Add(d.Usage)
		case events.StageFailedData:
			rec.Stages = append(rec.Stages, store.StageUsage{Attempt: d.Attempt, Stage: d.Stage, Scope: d.Scope, Usage: d.Usage})
			total = total.Add(d.Usage)
		case events.RouteData:
			total = total.Add(d.Usage)
		case events.GateData:
			total = total.Add(d.Usage)
		case events.DeliveryData:
			if d.Stage == "" && d.Attempt == 0 {
				continue
			}
			del := store.Delivery{Outcome: d.Outcome, PRs: d.PRs, Branches: d.Branches, PatchDir: d.PatchDir, Note: d.Note, Changed: rec.Delivery.Changed}
			rec.Deliveries = append(rec.Deliveries, store.StageDelivery{Stage: d.Stage, Attempt: d.Attempt, Mode: d.Mode, Delivery: del})
		}
	}
	if n := len(rec.Deliveries); n > 0 {
		last := rec.Deliveries[n-1].Delivery
		if last.Outcome != rec.Delivery.Outcome || !slices.Equal(last.PRs, rec.Delivery.PRs) {
			rec.Delivery = last
		}
	}
	rec.Usage = total
	r.usageDone = total
}

// activeTime is how long a run has spent walking across its processes:
// from each start or resume to the pause, finish or last event after it.
// Time spent waiting at a gate between processes does not count.
func activeTime(evs []events.Event) time.Duration {
	var total time.Duration
	var from, last time.Time
	for _, ev := range evs {
		switch ev.Type {
		case events.RunStarted, events.RunResumed:
			if !from.IsZero() {
				total += last.Sub(from)
			}
			from = ev.Time
		case events.RunPaused, events.RunFinished:
			if !from.IsZero() {
				total += ev.Time.Sub(from)
				from = time.Time{}
			}
		}
		last = ev.Time
	}
	if !from.IsZero() {
		total += last.Sub(from)
	}
	return total
}
