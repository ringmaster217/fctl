package engine

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/ringmaster217/fctl/pkg/events"
	"github.com/ringmaster217/fctl/pkg/sandbox"
	"github.com/ringmaster217/fctl/pkg/sandbox/fake"
	"github.com/ringmaster217/fctl/pkg/store"
	"github.com/ringmaster217/fctl/pkg/store/sqlite"
)

func TestRecoverOrphansKeepsHarnessState(t *testing.T) {
	ctx := context.Background()
	st, err := sqlite.Open(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = st.Close() }()
	b := fake.New(t.TempDir())
	id := events.NewRunID(time.Now())
	if err := st.CreateRun(ctx, &store.Run{ID: id, Factory: "f", Worker: "foreman", Mode: "report", Status: store.StatusRunning, StartedAt: time.Now()}); err != nil {
		t.Fatal(err)
	}
	ws, home := sandbox.VolumeName(id, "workspace-1"), sandbox.VolumeName(id, "home-root")
	_ = b.CreateVolume(ctx, sandbox.Volume{Name: ws, RunID: id})
	_ = b.CreateVolume(ctx, sandbox.Volume{Name: home, RunID: id, Keep: true})
	if _, err := b.Start(ctx, sandbox.Spec{RunID: id, Role: sandbox.RoleAgent, Image: "x"}); err != nil {
		t.Fatal(err)
	}
	var seen []string
	got, err := RecoverOrphans(ctx, st, b, func(r *store.Run) { seen = append(seen, r.ID) })
	if err != nil || len(got) != 1 || !slices.Equal(seen, []string{id}) {
		t.Fatalf("recovered %v %v (seen %v)", got, err, seen)
	}
	r, _ := st.GetRun(ctx, id)
	if r.Status != store.StatusFailed || r.Reason != store.ReasonInterrupted || !r.Status.Resumable() {
		t.Errorf("run %+v", r)
	}
	vols := b.Volumes()
	if slices.Contains(vols, ws) || !slices.Contains(vols, home) {
		t.Errorf("volumes after recovery %v: want the harness-state volume kept and the workspace removed", vols)
	}
	if n := b.Live(); n != 0 {
		t.Errorf("%d containers left", n)
	}
}
