package engine

import (
	"context"
	"errors"
	"fmt"

	"github.com/ringmaster217/fctl/pkg/blueprint/walk"
	"github.com/ringmaster217/fctl/pkg/deliver"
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
		if len(acts) > 1 {
			return fmt.Errorf("parallel scopes arrive in a later fctl task")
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
		n := r.w.NextAttempt()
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
	case walk.ActRoute:
		return false, r.route(ctx, a)
	case walk.ActFinish:
		r.removeWorkspace(ctx, r.live)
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

// start starts a stage: a nested scope, or a leaf attempt.
func (r *run) start(ctx context.Context, a walk.Action) error {
	n := r.w.NextAttempt()
	ref := events.StageRef{Stage: a.Stage, Scope: a.Scope, Attempt: n}
	started := events.StageStartedData{StageRef: ref, Visit: a.Visit, Worker: a.Worker, Kind: a.StageKind, From: a.From, Restarts: a.Restarts, Job: a.Job, Parent: a.Parent}
	r.mu.Lock()
	r.rec.Stage, r.rec.Scope = a.Stage, a.Scope
	r.mu.Unlock()
	if a.StageKind == events.KindScope {
		r.emit(ctx, events.StageStarted, started)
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
	// A new attempt replaces the kept workspace of the last one.
	r.removeWorkspace(ctx, r.live)
	r.live = nil
	r.emit(ctx, events.StageStarted, started)
	t0 := r.e.now()
	out, err := r.leaf(ctx, a, n)
	r.addStageUsage(n, a.Stage, a.Scope, out.res.Usage)
	if err != nil {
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
	r.live = out.ws
	sum := events.StageResult{Summary: out.col.Result.Summary, Artifacts: out.col.Result.Artifacts}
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
	in := stageInput{a: a, n: n, wp: wp, readOnly: s != nil && r.p.g.IsReadOnly(s), fromHeads: r.w.Heads()}
	prompt, err := r.prompt(a, n, in.readOnly)
	if err != nil {
		return stageOutput{}, err
	}
	in.prompt = prompt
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
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, res := range r.w.Results() {
		if res.Stage != a.Stage {
			in.Earlier = append(in.Earlier, res)
		}
	}
	in.Answers, in.Scripts = r.w.Answers(), r.w.Scripts()
	if prev, ok := r.w.Previous(a.Stage, n); ok {
		in.Previous = &prev
		in.AnswersSince = r.w.AnswersSince(prev.Attempt)
	}
	return StagePrompt(in), nil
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

// deliver delivers after a stage, or closes the run with a report.
func (r *run) deliver(ctx context.Context, a walk.Action) error {
	n := a.Attempt
	r.phase(ctx, events.PhaseDeliver, n)
	ws := r.live
	req := deliver.Request{
		RunID: r.rec.ID, Mode: r.p.mode.Mode, Repos: r.p.repos, Bases: r.bases(),
		Task: r.req.Task, Factory: r.rec.Factory, FactoryCommit: r.rec.FactoryCommit, FactoryDirty: r.rec.FactoryDirty,
		OutDir: r.req.OutDir, PR: r.p.mode.PR, Token: r.e.GitHubToken, Image: r.e.HelperImage, Mask: r.masker.String,
	}
	if ws != nil {
		req.Changes, req.Result, req.Volumes = ws.changes, ws.result, ws.vols
	} else if res, ok := r.w.Latest(a.Stage); ok {
		req.Result = deliver.Result{Summary: res.Result.Summary}
	}
	d := &deliver.Deliverer{Backend: r.e.Backend, Forge: r.e.Forge}
	del, err := d.Deliver(ctx, req)
	r.mu.Lock()
	changed := r.rec.Delivery.Changed
	r.rec.Delivery = del
	r.rec.Delivery.Changed = del.Changed || changed
	r.mu.Unlock()
	r.emit(ctx, events.DeliveryDone, events.DeliveryData{Mode: string(r.p.mode.Mode), Outcome: del.Outcome, PRs: del.PRs, Branches: del.Branches, PatchDir: del.PatchDir,
		Stage: a.Stage, Attempt: n})
	if err != nil {
		return &attemptError{n: n, err: fail(ReasonDelivery, events.PhaseDeliver, err)}
	}
	r.phaseDone(ctx, events.PhaseDeliver, n, del.Outcome)
	r.save(ctx)
	return nil
}
