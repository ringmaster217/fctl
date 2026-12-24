//go:build docker

package main

import (
	"context"
	"os/exec"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ringmaster217/fctl/pkg/events"
	"github.com/ringmaster217/fctl/pkg/sandbox"
	"github.com/ringmaster217/fctl/pkg/store"
	"github.com/ringmaster217/fctl/pkg/store/sqlite"
)

// pruneTestImage is busybox 1.37, pinned by digest (docs/dependencies.md).
const pruneTestImage = "docker.io/library/busybox@sha256:5b0da975d434fb4475a57a353c505122dffbe8b066b7414a3a4391e20bc41028"

// onlyRuns limits a Lister to the test's own runs, so the test never
// touches other fctl resources on the daemon.
type onlyRuns struct {
	sandbox.Lister
	ids []string
}

func (o onlyRuns) Resources(ctx context.Context) ([]sandbox.Resource, error) {
	all, err := o.Lister.Resources(ctx)
	return slices.DeleteFunc(all, func(r sandbox.Resource) bool { return !slices.Contains(o.ids, r.RunID) }), err
}

func dockerCLI(t *testing.T, args ...string) string {
	t.Helper()
	out, err := exec.Command("docker", args...).CombinedOutput()
	if err != nil {
		t.Fatalf("docker %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

// TestDockerPruneOrphans removes a stopped run's volume and record, and an
// orphaned run's container, volume and network, from a real daemon, and
// leaves an orphan whose container still runs.
func TestDockerPruneOrphans(t *testing.T) {
	ctx := context.Background()
	stamp := time.Now().Format("150405000")
	orphan, busy := "prunetest-orphan-"+stamp, "prunetest-busy-"+stamp
	known := events.NewRunID(time.Now().Add(-30 * 24 * time.Hour))
	ids := []string{known, orphan, busy}
	t.Cleanup(func() {
		for _, id := range ids {
			_ = exec.Command("sh", "-c", `docker rm -f $(docker ps -aq --filter label=fctl.run=`+id+`) 2>/dev/null; `+
				`docker volume rm $(docker volume ls -q --filter label=fctl.run=`+id+`) 2>/dev/null; `+
				`docker network rm $(docker network ls -q --filter label=fctl.run=`+id+`) 2>/dev/null`).Run()
		}
	})
	b, err := newBackend()
	if err != nil {
		t.Fatal(err)
	}
	if err := b.EnsureImage(ctx, sandbox.Image{Ref: pruneTestImage}); err != nil {
		t.Fatal(err)
	}
	for _, id := range ids {
		if err := b.CreateVolume(ctx, sandbox.Volume{Name: sandbox.VolumeName(id, "ws"), RunID: id}); err != nil {
			t.Fatal(err)
		}
	}
	dockerCLI(t, "network", "create", "--internal", "--label", sandbox.LabelRun+"="+orphan, "fctl-"+orphan)
	dockerCLI(t, "create", "--label", sandbox.LabelRun+"="+orphan, "--name", "fctl-"+orphan, pruneTestImage, "true")
	dockerCLI(t, "run", "-d", "--label", sandbox.LabelRun+"="+busy, "--name", "fctl-"+busy, pruneTestImage, "sleep", "300")

	state := t.TempDir()
	st, err := sqlite.Open(ctx, state)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = st.Close() }()
	ended := time.Now().Add(-30 * 24 * time.Hour)
	if err := st.CreateRun(ctx, &store.Run{ID: known, Factory: "f", Worker: "foreman", Mode: "report", Status: store.StatusSucceeded, StartedAt: ended, EndedAt: ended}); err != nil {
		t.Fatal(err)
	}

	// Docker dates resources to the second: stand the clock a minute on.
	useClock(t, time.Now().Add(time.Minute))
	lister := onlyRuns{Lister: b.(sandbox.Lister), ids: ids}
	plan, err := planPrune(ctx, st, lister, pruneFlags{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(plan.Runs) != 1 || plan.Runs[0].ID != known || len(plan.Runs[0].Volumes) != 1 {
		t.Fatalf("runs %+v", plan.Runs)
	}
	kinds := map[string]bool{}
	for _, o := range plan.Orphans {
		if o.RunID != orphan {
			t.Errorf("orphan of run %s planned: %+v", o.RunID, o)
		}
		kinds[o.Kind] = true
	}
	if len(kinds) != 3 {
		t.Errorf("orphans %+v, want a container, a volume and a network", plan.Orphans)
	}
	if err := doPrune(ctx, st, b, plan); err != nil {
		t.Fatal(err)
	}
	left, err := lister.Resources(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range left {
		if r.RunID != busy {
			t.Errorf("left behind: %+v", r)
		}
	}
	if len(left) != 2 {
		t.Errorf("busy orphan's container and volume should stay: %+v", left)
	}
	if _, err := st.GetRun(ctx, known); err == nil {
		t.Error("the stopped run's record is still there")
	}
}
