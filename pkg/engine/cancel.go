package engine

import (
	"context"
	"errors"
	"fmt"
	"os"
	"time"

	"github.com/ringmaster217/fctl/pkg/events"
	"github.com/ringmaster217/fctl/pkg/fault"
	"github.com/ringmaster217/fctl/pkg/store"
)

// ReasonCancelledByUser is a run thrown away with fctl runs cancel.
const ReasonCancelledByUser = "cancelled-by-user"

// cancelWait is how long Cancel waits for a signalled run to stop.
var cancelWait = 30 * time.Second

// Cancel throws a run away. A live run's process is signalled (as Ctrl-C
// would) and Cancel waits for it to stop; then the run is marked cancelled
// with reason cancelled-by-user and every volume it has, harness state
// included, is removed, so it can no longer be resumed.
func (e *Engine) Cancel(ctx context.Context, runID string) (*store.Run, error) {
	rec, err := e.Store.GetRun(ctx, runID)
	if err != nil {
		return nil, err
	}
	if rec.Status == store.StatusSucceeded {
		return rec, fmt.Errorf("%w: run %s succeeded; there is nothing to cancel", ErrUsage, events.ShortID(rec.ID))
	}
	pid, err := e.Store.LockHolder(ctx, rec.ID)
	if err != nil {
		return rec, err
	}
	if pid != 0 {
		if err := e.signal(pid); err != nil {
			return rec, fmt.Errorf("signalling run %s's fctl process %d: %w", events.ShortID(rec.ID), pid, err)
		}
	}
	unlock, err := e.Store.Lock(ctx, rec.ID)
	for deadline := e.now().Add(cancelWait); errors.Is(err, store.ErrLocked) && e.now().Before(deadline); {
		select {
		case <-ctx.Done():
			return rec, ctx.Err()
		case <-time.After(100 * time.Millisecond):
		}
		unlock, err = e.Store.Lock(ctx, rec.ID)
	}
	if err != nil {
		return rec, fmt.Errorf("run %s's fctl process %d did not stop: %w", events.ShortID(rec.ID), pid, err)
	}
	defer func() { _ = unlock() }()
	if rec, err = e.Store.GetRun(ctx, rec.ID); err != nil {
		return nil, err
	}
	sctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), sweepTimeout)
	defer cancel()
	if err := e.Backend.Sweep(sctx, rec.ID); err != nil {
		return rec, fmt.Errorf("removing run %s's volumes: %w", events.ShortID(rec.ID), err)
	}
	if rec.Status == store.StatusSucceeded {
		return rec, nil // it finished before it saw the signal
	}
	rec.Status, rec.Reason, rec.Gate = store.StatusCancelled, ReasonCancelledByUser, ""
	rec.Hint, rec.Docs = ReasonHint(ReasonCancelledByUser, rec.ID), fault.Docs(ReasonCancelledByUser)
	if rec.Error == "" {
		rec.Error = "cancelled with fctl runs cancel"
	}
	if rec.EndedAt.IsZero() {
		rec.EndedAt = e.now().UTC()
	}
	if err := e.Store.UpdateRun(ctx, rec); err != nil {
		return rec, err
	}
	// A live process reported its own end; a stopped run is reported here.
	e.cancelIssue(ctx, rec, pid == 0)
	return rec, nil
}

func (e *Engine) signal(pid int) error {
	if e.Signal != nil {
		return e.Signal(pid)
	}
	p, err := os.FindProcess(pid)
	if err != nil {
		return err
	}
	return p.Signal(os.Interrupt)
}
