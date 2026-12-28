package engine

import (
	"context"
	"errors"
	"fmt"
	"slices"

	"github.com/ringmaster217/fctl/pkg/blueprint/walk"
	"github.com/ringmaster217/fctl/pkg/events"
	"github.com/ringmaster217/fctl/pkg/spec"
	"github.com/ringmaster217/fctl/pkg/store"
)

// loop walks the blueprint: it asks the walk for the next actions, performs
// them, and repeats until the walk finishes or an action fails. Every event
// an action produces is saved and folded into the walk before the next
// action starts.
func (r *run) loop(ctx context.Context) error {
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		r.mu.Lock()
		acts := r.w.Next()
		r.mu.Unlock()
		if len(acts) == 0 {
			return nil
		}
		if slices.ContainsFunc(acts, func(a walk.Action) bool { return a.Concurrent }) {
			if err := r.parallel(ctx); err != nil {
				return err
			}
			continue
		}
		done, err := r.perform(ctx, acts[0])
		if err != nil {
			return err
		}
		if done {
			return nil
		}
	}
}

// perform carries out one action. done reports that the run finished.
func (r *run) perform(ctx context.Context, a walk.Action) (done bool, err error) {
	switch a.Kind {
	case walk.ActStart:
		return false, r.start(ctx, a)
	case walk.ActSkip:
		r.startMu.Lock()
		defer r.startMu.Unlock()
		n := r.nextAttempt()
		r.emit(ctx, events.StageSkipped, events.StageSkippedData{StageRef: events.StageRef{Stage: a.Stage, Scope: a.Scope, Attempt: n}, Note: "skipped with --skip"})
		return false, nil
	case walk.ActDeliver:
		return false, r.deliver(ctx, a)
	case walk.ActExitScope:
		r.emit(ctx, events.ScopeExited, events.ScopeData{Scope: joinScope(a.Scope, a.Stage), Stage: a.Stage, Attempt: a.Attempt})
		return false, nil
	case walk.ActEvaluateGate:
		return false, r.evaluateGate(ctx, a)
	case walk.ActAskGate:
		return false, r.askGate(ctx, a)
	case walk.ActRunScript:
		return false, r.scriptGate(ctx, a)
	case walk.ActRoute:
		return false, r.route(ctx, a)
	case walk.ActFinish:
		r.removeWorkspace(ctx, r.live)
		r.noteUndelivered()
		return true, nil
	case walk.ActFail:
		return false, fail(a.Reason, "", errors.New(a.Error))
	}
	return false, fmt.Errorf("the engine cannot yet %s", a.Kind)
}

func joinScope(parent, stage string) string {
	if parent == "" {
		return stage
	}
	return parent + "/" + stage
}

// currentStage returns the stage the run is at (or last ran) and its scope.
func (r *run) currentStage() (string, string) {
	if r.w == nil {
		return "", ""
	}
	path := r.w.Path()
	if len(path) == 0 {
		return "", ""
	}
	last := path[len(path)-1]
	return last.Stage, last.Scope
}

// nextAttempt returns the number the next stage start gets. The caller
// holds startMu until the start's event is emitted, so concurrent jobs get
// distinct numbers.
func (r *run) nextAttempt() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.w.NextAttempt()
}

// start starts a stage: a nested scope, or a leaf attempt.
func (r *run) start(ctx context.Context, a walk.Action) error {
	r.startMu.Lock()
	n := r.nextAttempt()
	ref := events.StageRef{Stage: a.Stage, Scope: a.Scope, Attempt: n}
	started := events.StageStartedData{StageRef: ref, Visit: a.Visit, Worker: a.Worker, Kind: a.StageKind, From: a.From, Restarts: a.Restarts, Job: a.Job, Parent: a.Parent}
	r.mu.Lock()
	r.rec.Stage, r.rec.Scope = a.Stage, a.Scope
	r.mu.Unlock()
	if a.StageKind == events.KindScope {
		r.emit(ctx, events.StageStarted, started)
		r.startMu.Unlock()
		sc := r.p.g.NestedScope(r.stageSpec(a.Stage))
		data := events.ScopeData{Scope: joinScope(a.Scope, a.Stage), Stage: a.Stage, Attempt: n}
		if sc != nil && sc.IsParallel() {
			data.Parallel = true
			for _, s := range sc.Stages() {
				data.Jobs = append(data.Jobs, s.Name)
			}
		}
		r.emit(ctx, events.ScopeEntered, data)
		return nil
	}
	if !a.Concurrent {
		// A new attempt replaces the kept workspace of the last one. Jobs
		// keep their own workspaces and leave the main thread's alone.
		r.removeWorkspace(ctx, r.live)
		r.live = nil
	}
	r.emit(ctx, events.StageStarted, started)
	r.startMu.Unlock()
	t0 := r.e.now()
	var out stageOutput
	var err error
	if a.StageKind == events.KindScript {
		out, err = r.scriptStage(ctx, a, n)
	} else {
		out, err = r.leaf(ctx, a, n)
	}
	r.addStageUsage(n, a.Stage, a.Scope, out.res.Usage)
	r.collectEgress(ctx)
	if err != nil {
		err = r.withDenials(err, n)
		reason := ReasonAgent
		var se *stepError
		if errors.As(err, &se) {
			reason = se.reason
		}
		if ctx.Err() != nil {
			reason = ReasonCancelled
		}
		r.emit(ctx, events.StageFailed, events.StageFailedData{StageRef: ref, Reason: reason, Error: err.Error(), Usage: out.res.Usage})
		return err
	}
	if a.Concurrent {
		// Nothing delivers from a job: its code reaches the run through the
		// scope's bundle.
		r.removeWorkspace(ctx, out.ws)
	} else {
		r.live = out.ws
	}
	sum := events.StageResult{Summary: out.col.Result.Summary, Artifacts: out.col.Result.Artifacts,
		Questions: out.col.Result.Questions}
	if pr := out.col.Result.PR; pr != nil {
		sum.PRTitle, sum.PRBody = pr.Title, pr.Body
	}
	fin := events.StageFinishedData{StageRef: ref, Result: sum, Source: out.col.Source, Note: out.col.Note, Changed: out.changed,
		Discarded: out.discarded, SessionID: out.res.SessionID, Usage: out.res.Usage, Turns: out.res.Turns, Duration: elapsed(r.e.now(), t0)}
	if out.changed && !out.discarded {
		fin.Bundle, fin.Heads = out.bundle, out.heads
	}
	r.emit(ctx, events.StageFinished, fin)
	r.save(ctx)
	return nil
}

// leaf runs one attempt of a leaf stage.
func (r *run) leaf(ctx context.Context, a walk.Action, n int) (stageOutput, error) {
	wp := r.p.workers[a.Worker]
	if wp == nil {
		return stageOutput{}, fmt.Errorf("stage %s names worker %q, which the run did not plan", a.Stage, a.Worker)
	}
	s := r.stageSpec(a.Stage)
	in := stageInput{a: a, n: n, wp: wp, readOnly: s != nil && r.p.g.IsReadOnly(s), fromHeads: a.FromHeads}
	prompt, err := r.prompt(a, n, in.readOnly)
	if err != nil {
		return stageOutput{}, err
	}
	in.prompt = prompt + r.secretNote(a.Restarts)
	r.storePrompt(ctx, n, a.Stage, in.prompt)
	if a.StageKind == events.KindInline {
		in.home = homeVolume(r.rec.ID, a.Scope)
		in.resumeID = r.w.Session(a.Scope)
		if in.resumeID != "" {
			in.handoff = r.handoffReason(ctx, wp, in.home)
		}
	} else {
		in.home = homeVolume(r.rec.ID, fmt.Sprintf("%d", n)) + "-child"
	}
	out, err := r.stageRun(ctx, in)
	if a.StageKind != events.KindInline {
		_ = r.e.Backend.RemoveVolume(context.WithoutCancel(ctx), in.home)
	}
	return out, err
}

// handoffReason says why an inline stage cannot resume its scope's session,
// or "" when it can: the harness cannot resume, or the scope's home volume,
// which holds the session, is gone (removed, or the run resumed elsewhere).
func (r *run) handoffReason(ctx context.Context, wp *workerPlan, home string) string {
	if !wp.canResume {
		return events.HandoffNoResume
	}
	if ok, err := r.e.Backend.VolumeExists(ctx, home); err == nil && !ok {
		return events.HandoffNoSession
	}
	return ""
}

// prompt builds a stage's prompt. A run without a blueprint uses M1's task
// prompt.
func (r *run) prompt(a walk.Action, n int, readOnly bool) (string, error) {
	if r.p.single {
		return Prompt(r.req.Task, r.p.mode.Mode), nil
	}
	s := r.stageSpec(a.Stage)
	if s == nil {
		return "", fmt.Errorf("stage %s is not in the blueprint", a.Stage)
	}
	text, err := readStagePrompt(r.p.f.Root(), s)
	if err != nil {
		return "", err
	}
	in := StageInput{Stage: a.Stage, Prompt: text, Inputs: s.Inputs.Value(), Outputs: s.Outputs.Value(),
		Task: r.req.Task, Mode: r.p.mode.Mode, ReadOnly: readOnly, ResultArtifact: r.resultArtifact}
	in.NotRun = r.notRun()
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, res := range r.w.Results() {
		if res.Stage != a.Stage {
			in.Earlier = append(in.Earlier, res)
		}
	}
	in.Answers, in.Scripts = r.w.Answers(), r.w.Scripts()
	for _, d := range r.w.Deliveries() {
		if !d.Final {
			in.Deliveries = append(in.Deliveries, d)
		}
	}
	if prev, ok := r.w.Previous(a.Stage, n); ok {
		in.Previous = &prev
		in.AnswersSince = r.w.AnswersSince(prev.Attempt)
	}
	return StagePrompt(in), nil
}

// notRun lists the stages --start-at passed over: those that lead to the
// start stage and have not run.
func (r *run) notRun() []string {
	if r.req.StartAt == "" {
		return nil
	}
	into := map[string][]string{} // target -> stages with an edge to it
	for _, s := range r.p.g.Stages() {
		for _, e := range r.p.g.Edges(s) {
			into[e.Target.Value()] = append(into[e.Target.Value()], s.Name)
		}
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []string
	seen := map[string]bool{r.req.StartAt: true}
	queue := []string{r.req.StartAt}
	for len(queue) > 0 {
		at := queue[0]
		queue = queue[1:]
		for _, from := range into[at] {
			if seen[from] {
				continue
			}
			seen[from] = true
			queue = append(queue, from)
			if _, ok := r.w.Latest(from); !ok {
				out = append(out, from)
			}
		}
	}
	slices.Sort(out)
	return out
}

// resultArtifact names an attempt's stored result.json.
func (r *run) resultArtifact(n int, stage string) string {
	return store.AttemptArtifact(n, stage, store.KindResult)
}

func (r *run) stageSpec(name string) *spec.Stage {
	s, _ := r.p.g.StageByName(name)
	return s
}

// addStageUsage adds a stage attempt's usage to the run's totals.
func (r *run) addStageUsage(n int, stage, scope string, u events.Usage) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.usageDone = r.usageDone.Add(u)
	if u.Total() > 0 || u.CostUSD > 0 {
		r.rec.Usage = r.usageDone
	}
	if !r.p.single {
		r.rec.Stages = append(r.rec.Stages, store.StageUsage{Attempt: n, Stage: stage, Scope: scope, Usage: u})
	}
}
