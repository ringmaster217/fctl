package engine

import (
	"context"
	"fmt"

	"github.com/ringmaster217/fctl/pkg/events"
	"github.com/ringmaster217/fctl/pkg/resolve"
	"github.com/ringmaster217/fctl/pkg/score"
	"github.com/ringmaster217/fctl/pkg/spec"
	"github.com/ringmaster217/fctl/pkg/store"
)

// autoScore runs the scoring pass after a run that succeeded or failed,
// unless --no-score. An ordinary run gets the automatic pass (sampled; none
// when the factory has no scorers). A benchmark trial gets its judging
// instead: the correctness scorer on the whole trial, then the factory's
// scorers that target the suite's worker or stage, ignoring sampling.
// Judges take their models from the configuration-free resolution, so a
// configuration never changes its own judges. Scoring never changes the
// run's status, reason or totals: a judge error is recorded on its score,
// and a pass that cannot finish is recorded on the pass.
func (r *run) autoScore(ctx context.Context) {
	rec := r.rec
	if r.req.NoScore || r.p == nil || ctx.Err() != nil {
		return
	}
	if rec.Status != store.StatusSucceeded && rec.Status != store.StatusFailed {
		return
	}
	res := r.p.rsl
	if r.req.Overrides != nil {
		res = resolve.Resolve(r.p.f)
	}
	opts := score.PassOptions{Trigger: store.TriggerAuto, FactoryHash: rec.FactoryHash, Sample: true}
	if b := r.req.Bench; b != nil {
		c, err := benchJudging(r.p.f, b)
		if err != nil {
			r.emit(context.WithoutCancel(ctx), events.PhaseFailed, events.PhaseData{Phase: events.PhaseScore, Error: fmt.Sprintf("scoring: %v", err)})
			return
		}
		opts = score.PassOptions{Trigger: store.TriggerBench, FactoryHash: rec.FactoryHash, Correctness: c, Only: score.BenchScorers(r.p.f, res, c.Suite)}
	} else if len(r.p.f.Scorers()) == 0 {
		return
	}
	agents := &JudgeAgents{E: r.e, F: r.p.f, Res: res}
	var j score.Judge
	switch {
	case r.e.Judge != nil:
		j = r.e.Judge(r.model, agents)
	case r.model != nil:
		j = score.Judges{Classification: score.Classifier{C: r.model}, Sandboxed: score.Sandboxed{Runner: agents}}
	default:
		j = score.Judges{Sandboxed: score.Sandboxed{Runner: agents}, Classification: noModel{}}
	}
	snapshot := *rec
	_, err := score.RunPass(ctx, score.PassDeps{Store: r.e.Store, Factory: r.p.f, Res: res, Judge: j, Masker: r.masker, Now: r.e.now,
		Emit: func(ctx context.Context, t events.Type, d events.Data) { r.emit(ctx, t, d) }},
		&snapshot, opts)
	if err != nil {
		r.emit(context.WithoutCancel(ctx), events.PhaseFailed, events.PhaseData{Phase: events.PhaseScore, Error: fmt.Sprintf("scoring: %v", err)})
	}
}

// benchJudging finds a trial's suite and task in the run's factory.
func benchJudging(f *spec.Factory, b *store.BenchRef) (*score.Correctness, error) {
	s, ok := f.Suite(b.Suite)
	if !ok {
		return nil, fmt.Errorf("the factory has no benchmark suite %q", b.Suite)
	}
	for _, t := range f.Tasks(s.Slug) {
		if t.Slug == b.Task {
			return &score.Correctness{Suite: s, Task: t}, nil
		}
	}
	return nil, fmt.Errorf("suite %s has no task %q", s.Slug, b.Task)
}

// noModel is the classification judge of a run with no utility container.
type noModel struct{}

func (noModel) Judge(_ context.Context, req score.JudgeRequest) (score.Verdict, error) {
	return score.Verdict{Model: req.Model, Judge: store.JudgeClassification}, fmt.Errorf("no model container is available for classification calls")
}
