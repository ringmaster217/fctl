package engine

import (
	"context"
	"errors"
	"fmt"

	"github.com/ringmaster217/fctl/pkg/blueprint/walk"
	"github.com/ringmaster217/fctl/pkg/events"
)

// ReasonParallelJob is a run whose parallel scope failed because one of its
// jobs did.
const ReasonParallelJob = walk.ReasonParallelJobFailed

// actionKey identifies an action across Next calls. A running stage's
// restart action has the key of its start, so a job in flight is not
// started twice.
func actionKey(a walk.Action) string {
	if a.Kind == walk.ActStart {
		return "start|" + a.Scope + "|" + a.Stage
	}
	return fmt.Sprintf("%s|%s|%s|%d|%s", a.Kind, a.Scope, a.Stage, a.Attempt, a.Gate)
}

// parallel runs the jobs of parallel scopes: every Concurrent action the
// walk offers runs in its own goroutine, and the walk is asked again each
// time one finishes, until it offers an action that runs alone (the scope's
// exit). Events still go through emit one at a time, so the walk and the
// store see one order.
//
// When a job fails, the others are cancelled and waited for (their
// containers are removed as they stop), the open parallel scope stages are
// marked failed and the run fails. When a job pauses at a gate, the jobs
// already running finish and the run pauses.
func (r *run) parallel(ctx context.Context) error {
	jctx, cancel := context.WithCancel(ctx)
	defer cancel()
	type result struct {
		key string
		a   walk.Action
		err error
	}
	results := make(chan result)
	running := map[string]bool{}
	var failed *result
	paused := false
	for {
		if failed == nil && !paused && ctx.Err() == nil {
			r.mu.Lock()
			acts := r.w.Next()
			r.mu.Unlock()
			alone := false
			for _, a := range acts {
				if !a.Concurrent {
					alone = true
					continue
				}
				key := actionKey(a)
				if running[key] {
					continue
				}
				running[key] = true
				go func() {
					_, err := r.perform(jctx, a)
					results <- result{key: key, a: a, err: err}
				}()
			}
			if len(running) == 0 {
				if alone || len(acts) == 0 {
					return nil
				}
				return fmt.Errorf("the walk offered only actions that are already running")
			}
		}
		if len(running) == 0 {
			break
		}
		res := <-results
		delete(running, res.key)
		switch {
		case res.err == nil:
		case errors.Is(res.err, ErrPaused):
			paused = true
		case failed == nil:
			failed = &res
			cancel()
		}
	}
	if failed != nil {
		if ctx.Err() != nil {
			return failed.err
		}
		r.mu.Lock()
		open := r.w.Parallel()
		r.mu.Unlock()
		scope := ""
		for _, s := range open {
			if scope == "" {
				scope = s.Stage
			}
			r.emit(ctx, events.StageFailed, events.StageFailedData{StageRef: events.StageRef{Stage: s.Stage, Scope: s.Scope, Attempt: s.Attempt},
				Reason: ReasonParallelJob, Error: fmt.Sprintf("job stage %s failed", failed.a.Stage)})
		}
		if failed.a.Kind == walk.ActFail {
			// The walk's own verdict inside a job, such as the visit limit.
			return failed.err
		}
		return fail(ReasonParallelJob, "", fmt.Errorf("stage %s, running in parallel scope %s, failed: %w", failed.a.Stage, scope, failed.err))
	}
	if paused {
		return ErrPaused
	}
	return ctx.Err()
}
