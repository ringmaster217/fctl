package score

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/ringmaster217/fctl/pkg/events"
	"github.com/ringmaster217/fctl/pkg/resolve"
	"github.com/ringmaster217/fctl/pkg/secrets"
	"github.com/ringmaster217/fctl/pkg/spec"
	"github.com/ringmaster217/fctl/pkg/store"
)

// PassDeps are what a scoring pass uses.
type PassDeps struct {
	Store   store.Store
	Factory *spec.Factory
	Res     *resolve.Resolution
	Judge   Judge
	// Emit publishes an event on the judged run (see StoreEmitter); nil
	// emits nothing.
	Emit func(ctx context.Context, t events.Type, d events.Data)
	// Masker redacts secrets from dossiers; nil redacts nothing (the store
	// still masks what it saves for a run it knows).
	Masker *secrets.Masker
	Now    func() time.Time
}

func (d PassDeps) now() time.Time {
	if d.Now != nil {
		return d.Now().UTC()
	}
	return time.Now().UTC()
}

func (d PassDeps) emit(ctx context.Context, t events.Type, data events.Data) {
	if d.Emit != nil {
		d.Emit(context.WithoutCancel(ctx), t, data)
	}
}

// PassOptions adjust a pass.
type PassOptions struct {
	Trigger     string // store.TriggerAuto, TriggerScore or TriggerBench
	FactoryHash string
	Sample      bool
	Only        func(*spec.Scorer) bool
	// Correctness, for a benchmark trial, judges the trial with the
	// built-in correctness scorer before the factory's scorers.
	Correctness *Correctness
	// OnScore, when set, sees each score as it is recorded.
	OnScore func(*store.Score)
}

// Planned is one target a pass will judge, and how.
type Planned struct {
	Target
	Judge        string // store.JudgeClassification or JudgeSandboxed
	Model        string
	ModelSource  string
	Runner       string
	RunnerSource string
	Rubric       Rubric `json:"-"`
}

// Plan lists what a pass would judge, with each judge's kind and model,
// and what it would leave out: fctl score --dry-run, and the first step of
// every pass.
func Plan(f *spec.Factory, res *resolve.Resolution, h *History, opts PassOptions) ([]Planned, Selection) {
	sel := Targets(f, h, SelectOptions{Sample: opts.Sample, Only: opts.Only})
	var out []Planned
	if opts.Correctness != nil {
		out = append(out, opts.Correctness.plan(f, res))
	}
	for _, t := range sel.Targets {
		p := Planned{Target: t, Judge: store.JudgeClassification, Rubric: sel.Rubrics[t.ScorerSlug]}
		p.Model, p.ModelSource = JudgeModel(res, t.ScorerSlug)
		if p.Runner, p.RunnerSource = JudgeRunner(res, t.ScorerSlug); p.Runner != "" {
			p.Judge = store.JudgeSandboxed
		}
		out = append(out, p)
	}
	return out, sel
}

// PassResult is a finished pass.
type PassResult struct {
	Pass    *store.ScoringPass
	Scores  []*store.Score // judged targets, in order
	Skipped []*store.Score
	Errored int // judges that gave no verdict
}

// RunPass scores a stored run: it opens a scoring pass, records every
// target left out, judges the rest one at a time and records each verdict
// or judge error, emitting an event for each. Ctrl-C (ctx cancelled) stops
// it and records the pass as cancelled. A judge error is recorded on its
// score, never as a fail, and never changes the run.
func RunPass(ctx context.Context, d PassDeps, run *store.Run, opts PassOptions) (*PassResult, error) {
	st := d.Store
	h, err := Load(ctx, st, run)
	if err != nil {
		return nil, err
	}
	planned, sel := Plan(d.Factory, d.Res, h, opts)
	p := &store.ScoringPass{RunID: run.ID, Trigger: opts.Trigger, FactoryHash: opts.FactoryHash, Status: store.PassRunning, StartedAt: d.now()}
	if err := st.BeginScoringPass(ctx, p); err != nil {
		return nil, err
	}
	res := &PassResult{Pass: p}
	finish := func(status string, err error) (*PassResult, error) {
		p.Status, p.EndedAt = status, d.now()
		if err != nil {
			p.Error = d.Masker.String(err.Error())
		}
		if uerr := st.UpdateScoringPass(context.WithoutCancel(ctx), p); uerr != nil && err == nil {
			err = uerr
		}
		return res, err
	}
	d.emit(ctx, events.ScoreStarted, events.ScorePassData{Pass: p.N, PassID: p.ID, Trigger: p.Trigger, FactoryHash: p.FactoryHash,
		Targets: len(planned), Skipped: len(sel.Skipped)})

	for _, sk := range sel.Skipped {
		s := scoreOf(p, run, sk.Target)
		s.Skip, s.SampledOut, s.CreatedAt = sk.Reason, sk.SampledOut, d.now()
		if err := st.AddScore(ctx, s); err != nil {
			return finish(store.PassFailed, err)
		}
		res.Skipped = append(res.Skipped, s)
		d.emit(ctx, events.ScoreSkipped, scoreData(p, s))
	}
	for _, pt := range planned {
		if ctx.Err() != nil {
			return finish(store.PassCancelled, nil)
		}
		s := scoreOf(p, run, pt.Target)
		s.Judge, s.Model, s.ModelSource = pt.Judge, pt.Model, pt.ModelSource
		v, jerr := d.judge(ctx, h, run, p, pt)
		if ctx.Err() != nil && jerr != nil {
			// Stopped mid-judge: nothing to record for this target.
			p.Usage = p.Usage.Add(v.Usage)
			return finish(store.PassCancelled, nil)
		}
		s.Usage, s.CreatedAt = v.Usage, d.now()
		if v.Judge != "" {
			s.Judge = v.Judge
		}
		// Masked here, not only by the store: the score is also printed
		// (OnScore, the emitted event, the returned result).
		if jerr != nil {
			s.Error = d.Masker.String(jerr.Error())
			res.Errored++
		} else {
			s.Label, s.Score, s.Passed, s.Reason = v.Label, v.Score, v.Passed, d.Masker.String(v.Reason)
		}
		p.Usage = p.Usage.Add(v.Usage)
		if err := st.AddScore(ctx, s); err != nil {
			return finish(store.PassFailed, err)
		}
		res.Scores = append(res.Scores, s)
		if opts.OnScore != nil {
			opts.OnScore(s)
		}
		typ := events.ScoreRecorded
		if s.Errored() {
			typ = events.ScoreFailed
		}
		d.emit(ctx, typ, scoreData(p, s))
	}
	return finish(store.PassDone, nil)
}

// judge builds one target's dossier and asks the judge.
func (d PassDeps) judge(ctx context.Context, h *History, run *store.Run, p *store.ScoringPass, pt Planned) (Verdict, error) {
	if pt.Judge == store.JudgeSandboxed && pt.Runner == "" {
		return Verdict{Model: pt.Model, Judge: pt.Judge}, errors.New("the correctness judge has no runner: set the suite's correctnessScorer.runner, scorerDefaults.runner or a runner on the worker it benchmarks")
	}
	opts := DossierOptions{Masker: d.Masker}
	if pt.Runner != "" {
		opts.DiffNote = SandboxDiffNote(run)
	}
	dos, err := BuildDossier(ctx, d.Store, h, pt.Target, opts)
	if err != nil {
		return Verdict{Model: pt.Model, Judge: pt.Judge}, fmt.Errorf("building the dossier: %w", err)
	}
	req := JudgeRequest{Rubric: pt.Rubric, Target: pt.Target, Model: pt.Model, ModelSource: pt.ModelSource, Dossier: dos.Text,
		Runner: pt.Runner, RunnerSource: pt.RunnerSource}
	if pt.Runner != "" {
		req.Run, req.From, req.Artifact = run, h.CodeAfter(pt.Target), JudgePrefix(int64(p.N), pt.ScorerSlug, pt.Target)
		if s, ok := d.Res.Scorer(pt.ScorerSlug); ok {
			req.Secrets, req.MCPServers = s.Config.Secrets.Value, s.Config.MCPServers.Value
		}
	}
	if d.Judge == nil {
		return Verdict{Model: pt.Model, Judge: pt.Judge}, errors.New("no judge is available")
	}
	return d.Judge.Judge(ctx, req)
}

func scoreOf(p *store.ScoringPass, run *store.Run, t Target) *store.Score {
	return &store.Score{PassID: p.ID, RunID: run.ID, Scorer: t.Scorer, ScorerSlug: t.ScorerSlug, Target: t.Kind,
		Stage: t.Stage, Scope: t.Scope, Attempt: t.Attempt, Worker: t.Worker}
}

func scoreData(p *store.ScoringPass, s *store.Score) events.ScoreData {
	return events.ScoreData{Pass: p.N, Scorer: s.Scorer, Target: s.Target, Stage: s.Stage, Scope: s.Scope, Attempt: s.Attempt, Worker: s.Worker,
		Judge: s.Judge, Label: s.Label, Score: s.Score, Passed: s.Passed, Reason: s.Reason, Error: s.Error, Skip: s.Skip, Model: s.Model, Usage: s.Usage}
}

// StoreEmitter emits a pass's events on a stored run from outside the
// engine (fctl score): numbered after the run's last stored event,
// published on bus (may be nil) and appended to the store.
func StoreEmitter(ctx context.Context, st store.Store, bus *events.Bus, runID string) (func(context.Context, events.Type, events.Data), error) {
	evs, err := st.Events(ctx, runID, 0)
	if err != nil {
		return nil, err
	}
	var seq int64
	if n := len(evs); n > 0 {
		seq = evs[n-1].Seq
	}
	if bus == nil {
		bus = events.NewBus()
	}
	bus.Continue(runID, seq)
	return func(ctx context.Context, t events.Type, d events.Data) {
		ev := bus.Publish(events.Event{Type: t, RunID: runID, Data: d})
		_ = st.AppendEvents(ctx, ev)
	}, nil
}
