package engine

import (
	"context"
	"fmt"

	"github.com/ringmaster217/fctl/pkg/events"
	"github.com/ringmaster217/fctl/pkg/score"
	"github.com/ringmaster217/fctl/pkg/store"
)

// autoScore runs the automatic scoring pass after a run that succeeded or
// failed, unless --no-score or the factory has no scorers. Scoring never
// changes the run's status, reason or totals: a judge error is recorded on
// its score, and a pass that cannot finish is recorded on the pass.
func (r *run) autoScore(ctx context.Context) {
	rec := r.rec
	if r.req.NoScore || r.p == nil || len(r.p.f.Scorers()) == 0 || ctx.Err() != nil {
		return
	}
	if rec.Status != store.StatusSucceeded && rec.Status != store.StatusFailed {
		return
	}
	agents := &JudgeAgents{E: r.e, F: r.p.f, Res: r.p.rsl}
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
	_, err := score.RunPass(ctx, score.PassDeps{Store: r.e.Store, Factory: r.p.f, Res: r.p.rsl, Judge: j, Masker: r.masker, Now: r.e.now,
		Emit: func(ctx context.Context, t events.Type, d events.Data) { r.emit(ctx, t, d) }},
		&snapshot, score.PassOptions{Trigger: store.TriggerAuto, FactoryHash: rec.FactoryHash, Sample: true})
	if err != nil {
		r.emit(context.WithoutCancel(ctx), events.PhaseFailed, events.PhaseData{Phase: events.PhaseScore, Error: fmt.Sprintf("scoring: %v", err)})
	}
}

// noModel is the classification judge of a run with no utility container.
type noModel struct{}

func (noModel) Judge(_ context.Context, req score.JudgeRequest) (score.Verdict, error) {
	return score.Verdict{Model: req.Model, Judge: store.JudgeClassification}, fmt.Errorf("no model container is available for classification calls")
}
