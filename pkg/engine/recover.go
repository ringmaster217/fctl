package engine

import (
	"context"

	"github.com/ringmaster217/fctl/pkg/sandbox"
	"github.com/ringmaster217/fctl/pkg/store"
)

// RecoverOrphans marks every running run whose fctl process is gone as
// failed with reason interrupted, and removes its containers and workspace
// volumes. Harness-state volumes are kept, so fctl runs resume can continue
// the run's sessions. found, when set, is called for each run before its
// sandbox is swept.
func RecoverOrphans(ctx context.Context, st store.Store, b sandbox.Backend, found func(*store.Run)) ([]*store.Run, error) {
	orphans, err := st.RecoverOrphans(ctx)
	for _, o := range orphans {
		if found != nil {
			found(o)
		}
		sctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), sweepTimeout)
		_ = b.Sweep(sctx, o.ID, sandbox.SweepOptions{KeepMarked: true})
		cancel()
	}
	return orphans, err
}
