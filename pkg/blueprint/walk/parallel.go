package walk

import (
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/ringmaster217/fctl/pkg/blueprint"
	"github.com/ringmaster217/fctl/pkg/events"
	"github.com/ringmaster217/fctl/pkg/spec"
)

// parallel is the state of a parallel scope: every direct child is a job
// started at once from the scope's starting bundle, ignoring the chain
// order. A job that is a nested scope walks its own stages in its own
// thread.
type parallel struct {
	start      string
	startHeads map[string]string
	jobs       []*job // document order
}

type jobState uint8

const (
	jobPending jobState = iota
	jobRunning
	jobFinished
	jobFailed
)

type job struct {
	stage  *spec.Stage
	n      int // the latest attempt
	visit  int
	state  jobState
	th     *thread // a nested-scope job's thread
	res    Result
	bundle string
	heads  map[string]string
}

func newParallel(t *thread, sc *blueprint.Scope) *parallel {
	p := &parallel{start: t.bundle, startHeads: maps.Clone(t.heads)}
	for _, s := range sc.Stages() {
		p.jobs = append(p.jobs, &job{stage: s})
	}
	return p
}

func (p *parallel) job(name string) *job {
	for _, j := range p.jobs {
		if j.stage.Name == name {
			return j
		}
	}
	return nil
}

func (p *parallel) results() map[string]Result {
	out := map[string]Result{}
	for _, j := range p.jobs {
		out[j.stage.Name] = j.res
	}
	return out
}

// writerBundle returns the bundle of the one job that may write.
func (p *parallel) writerBundle(g *blueprint.Graph) (string, map[string]string) {
	for _, j := range p.jobs {
		if g.Writes(j.stage) && j.bundle != "" {
			return j.bundle, maps.Clone(j.heads)
		}
	}
	return "", nil
}

func jobsSummary(jobs map[string]Result) string {
	var b strings.Builder
	for _, name := range slices.Sorted(maps.Keys(jobs)) {
		fmt.Fprintf(&b, "%s: %s\n", name, strings.TrimSpace(jobs[name].Result.Summary))
	}
	return strings.TrimSpace(b.String())
}

// nextParallel returns one action per runnable job of the parallel frame f
// in thread t, or the scope's exit once every job finished. Job actions are
// Concurrent; the exit and a visit-limit failure are Concurrent only inside
// a job's own thread.
func (w *Walk) nextParallel(t *thread, f *frame) []Action {
	inJob := t != w.main
	var out []Action
	done := true
	for _, j := range f.par.jobs {
		switch j.state {
		case jobFinished:
			continue
		case jobPending:
			done = false
			if w.visits[j.stage.Name] >= w.limit {
				return []Action{{Kind: ActFail, Stage: j.stage.Name, Scope: f.scope.Path(), Reason: ReasonVisitLimit, Concurrent: inJob,
					Error: fmt.Sprintf("stage %s would start for visit %d, beyond the limit of %d (x-fctl.maxStageVisits)", j.stage.Name, w.visits[j.stage.Name]+1, w.limit)}}
			}
			out = append(out, w.jobStart(f, j, w.visits[j.stage.Name]+1, 0))
		case jobRunning, jobFailed:
			done = false
			if j.th != nil && j.state == jobRunning {
				for _, a := range w.nextIn(j.th) {
					a.Concurrent = true
					out = append(out, a)
				}
				continue
			}
			out = append(out, w.jobStart(f, j, j.visit, j.n))
		}
	}
	if done {
		return []Action{{Kind: ActExitScope, Stage: f.scope.Name(), Scope: f.scope.Parent().Path(), Attempt: f.attempt, Concurrent: inJob}}
	}
	return out
}

func (w *Walk) jobStart(f *frame, j *job, visit, restarts int) Action {
	kind := events.KindChild
	switch {
	case j.stage.Kind == spec.StageScope:
		kind = events.KindScope
	case w.g.IsScript(j.stage):
		kind = events.KindScript
	}
	return Action{Kind: ActStart, Stage: j.stage.Name, Scope: f.scope.Path(), StageKind: kind, Worker: w.worker(j.stage),
		Visit: visit, Restarts: restarts, From: f.par.start, FromHeads: maps.Clone(f.par.startHeads), Job: true, Parent: f.attempt, Concurrent: true}
}

// parFrame returns the parallel frame started as attempt n.
func (w *Walk) parFrame(n int) *frame {
	for _, t := range w.threads() {
		for _, f := range t.frames {
			if f.par != nil && f.attempt == n {
				return f
			}
		}
	}
	return nil
}

func (w *Walk) jobStarted(at *attempt) {
	f := w.parFrame(at.parent)
	if f == nil {
		return
	}
	j := f.par.job(at.stage.Name)
	if j == nil {
		return
	}
	j.n, j.visit, j.state = at.n, at.visit, jobRunning
	j.th = nil
	if at.kind == events.KindScope {
		th := &thread{bundle: f.par.start, heads: maps.Clone(f.par.startHeads)}
		if nf := w.scopeFrame(th, at.stage, at.n); nf != nil {
			th.frames = []*frame{nf}
			j.th = th
		}
		at.th = th
	}
}

func (w *Walk) jobOf(at *attempt) *job {
	if f := w.parFrame(at.parent); f != nil {
		if j := f.par.job(at.stage.Name); j != nil && j.n == at.n {
			return j
		}
	}
	return nil
}

func (w *Walk) jobFinished(at *attempt, d events.StageFinishedData) {
	j := w.jobOf(at)
	if j == nil {
		return
	}
	j.state, j.res = jobFinished, at.res
	if d.Bundle != "" && !d.Discarded {
		j.bundle, j.heads = d.Bundle, maps.Clone(d.Heads)
	}
}

func (w *Walk) jobFailed(at *attempt) {
	if j := w.jobOf(at); j != nil {
		j.state = jobFailed
	}
}

// jobScopeDone finishes a job that is a nested scope whose thread t reached
// end.
func (w *Walk) jobScopeDone(at *attempt, t *thread, f *frame) {
	pf := w.parFrame(at.parent)
	j := w.jobOf(at)
	if j == nil || pf == nil {
		return
	}
	at.finished = true
	at.res = Result{Stage: at.stage.Name, Scope: at.scope, Attempt: at.n, Source: "scope"}
	if f.par != nil {
		at.res.Jobs = f.par.results()
		at.res.Result.Summary = jobsSummary(at.res.Jobs)
		if b, heads := f.par.writerBundle(w.g); b != "" {
			t.bundle, t.heads = b, heads
		}
	} else if last := w.byN[f.last]; last != nil {
		at.res.Result, at.res.Changed = last.res.Result, last.res.Changed
	}
	w.setStep(at.n, StepFinished)
	j.state, j.res, j.th = jobFinished, at.res, nil
	if t.bundle != "" && t.bundle != pf.par.start {
		j.bundle, j.heads = t.bundle, maps.Clone(t.heads)
	}
}
