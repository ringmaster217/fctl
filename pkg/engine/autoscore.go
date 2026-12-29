package engine

import (
	"context"
	"fmt"
	"sync"

	"github.com/ringmaster217/fctl/pkg/auth"
	"github.com/ringmaster217/fctl/pkg/events"
	"github.com/ringmaster217/fctl/pkg/llm"
	"github.com/ringmaster217/fctl/pkg/resolve"
	"github.com/ringmaster217/fctl/pkg/score"
	"github.com/ringmaster217/fctl/pkg/spec"
	"github.com/ringmaster217/fctl/pkg/store"
	"github.com/ringmaster217/fctl/pkg/workspace"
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
	model, closeModel := r.judgeModel(res)
	defer closeModel()
	var j score.Judge
	switch {
	case r.e.Judge != nil:
		j = r.e.Judge(model, agents)
	case model != nil:
		j = score.Judges{Classification: score.Classifier{C: model}, Sandboxed: score.Sandboxed{Runner: agents}}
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

// judgeModel is the model classification judges call, and how to give it
// back: the run's, unless the foreman, whose harness judges, runs on another
// harness than the run's first worker. Then a utility container for the
// foreman's starts on the first call.
func (r *run) judgeModel(res *resolve.Resolution) (llm.Completer, func()) {
	none := func() {}
	fw, ok := res.Foreman()
	if !ok || r.e.Model == nil {
		return r.model, none
	}
	h := r.e.Harnesses.DescribeOrDefault(fw.Config.Harness.Type.Value)
	if h.Type == r.p.root.desc.Type {
		return r.model, none
	}
	m := &lazyCompleter{start: func(ctx context.Context) (llm.Completer, error) {
		sr, ok := r.p.f.Runner(fw.Config.Runner.Value)
		if !ok {
			return nil, fmt.Errorf("worker %s's runner %q does not exist", fw.Name, fw.Config.Runner.Value)
		}
		rn, err := workspace.RunnerFor(sr)
		if err != nil {
			return nil, err
		}
		var a resolve.HarnessAuth
		if fw.Config.Harness.Auth.State == resolve.Set {
			a = fw.Config.Harness.Auth.Value
		}
		tok, err := auth.HarnessToken(h, a, r.e.Secrets, r.e.getenv)
		if err != nil {
			return nil, err
		}
		return r.e.Model(ctx, ModelRequest{RunID: r.rec.ID, Harness: h.Type, Runner: rn, Token: tok.Value, Egress: r.e.platformOnly(r.p, h.Type)})
	}}
	return m, m.close
}

// lazyCompleter starts its backend on the first call.
type lazyCompleter struct {
	start func(context.Context) (llm.Completer, error)
	mu    sync.Mutex
	c     llm.Completer
	err   error
}

// Complete implements llm.Completer.
func (l *lazyCompleter) Complete(ctx context.Context, req llm.Request) (llm.Response, error) {
	l.mu.Lock()
	if l.c == nil && l.err == nil {
		l.c, l.err = l.start(ctx)
	}
	c, err := l.c, l.err
	l.mu.Unlock()
	if err != nil {
		return llm.Response{}, err
	}
	return c.Complete(ctx, req)
}

func (l *lazyCompleter) close() {
	l.mu.Lock()
	defer l.mu.Unlock()
	if c, ok := l.c.(interface{ Close(context.Context) error }); ok {
		_ = c.Close(context.Background())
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
