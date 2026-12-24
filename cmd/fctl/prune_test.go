package main

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ringmaster217/fctl/internal/golden"
	"github.com/ringmaster217/fctl/pkg/sandbox"
	"github.com/ringmaster217/fctl/pkg/sandbox/fake"
	"github.com/ringmaster217/fctl/pkg/store"
	"github.com/ringmaster217/fctl/pkg/store/sqlite"
)

const (
	orphanRunID = "0orphan000000000"
	freshRunID  = "0fresh0000000000"
)

// pruneState is fillStore's three runs with a workspace volume each, the
// running one held by a live lock, an orphaned volume created long ago and
// one created just now. The clock stands a week and half an hour after the
// succeeded run started, so by default only it is old enough.
func pruneState(t *testing.T) (state string, b *fake.Backend) {
	t.Helper()
	state = fillStore(t)
	at := time.Date(2026, 12, 28, 10, 30, 0, 0, time.UTC)
	useClock(t, at)
	b = useFakeBackend(t)
	ctx := context.Background()
	created := at.Add(-8 * 24 * time.Hour)
	b.Now = func() time.Time { return created }
	for _, id := range []string{goldenRunID, failedRunID, runningRunID, orphanRunID} {
		if err := b.CreateVolume(ctx, sandbox.Volume{Name: "fctl-" + id + "-workspace", RunID: id}); err != nil {
			t.Fatal(err)
		}
	}
	created = at
	if err := b.CreateVolume(ctx, sandbox.Volume{Name: "fctl-" + freshRunID + "-workspace", RunID: freshRunID}); err != nil {
		t.Fatal(err)
	}

	// Another process holds the running run.
	st, err := sqlite.Open(ctx, state)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	unlock, err := st.Lock(ctx, runningRunID)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = unlock() })
	return state, b
}

// left reports which of the runs still have a record and which volumes
// remain.
func left(t *testing.T, state string, b *fake.Backend) (runs, volumes []string) {
	t.Helper()
	ctx := context.Background()
	st, err := sqlite.Open(ctx, state)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = st.Close() }()
	all, err := st.ListRuns(ctx, store.ListOptions{All: true})
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range all {
		runs = append(runs, r.ID)
	}
	res, err := b.Resources(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range res {
		volumes = append(volumes, r.RunID)
	}
	slices.Sort(runs)
	slices.Sort(volumes)
	return runs, volumes
}

func TestRunsPruneDryRun(t *testing.T) {
	state, b := pruneState(t)
	for _, format := range []string{"text", "json"} {
		code, out, errs := runIn(t, "", "--state-dir", state, "--output", format, "runs", "prune", "--dry-run")
		if code != 0 {
			t.Fatalf("%s: exit %d: %s", format, code, errs)
		}
		golden.Assert(t, filepath.Join("testdata", "prune", "dry-run."+map[string]string{"text": "txt", "json": "json"}[format]), []byte(out))
	}
	runs, volumes := left(t, state, b)
	if want := []string{goldenRunID, failedRunID, runningRunID}; !slices.Equal(runs, sorted(want)) {
		t.Errorf("dry run removed records: %v", runs)
	}
	if want := []string{goldenRunID, failedRunID, runningRunID, orphanRunID, freshRunID}; !slices.Equal(volumes, sorted(want)) {
		t.Errorf("dry run removed volumes: %v", volumes)
	}
}

func sorted(s []string) []string {
	s = slices.Clone(s)
	slices.Sort(s)
	return s
}

func TestRunsPrune(t *testing.T) {
	for _, c := range []struct {
		name          string
		args          []string
		runs, volumes []string // what remains
	}{
		// --older-than's default (a week) picks only the succeeded run.
		// The old orphan goes; the fresh one may still be in use.
		{"default", nil,
			[]string{failedRunID, runningRunID}, []string{failedRunID, runningRunID, freshRunID}},
		{"older-than", []string{"--older-than", "0"},
			[]string{runningRunID}, []string{runningRunID, freshRunID}},
		{"status", []string{"--older-than", "0", "--status", "failed"},
			[]string{goldenRunID, runningRunID}, []string{goldenRunID, runningRunID, freshRunID}},
		{"volumes-only", []string{"--older-than", "0", "--volumes-only"},
			[]string{goldenRunID, failedRunID, runningRunID}, []string{runningRunID, freshRunID}},
	} {
		t.Run(c.name, func(t *testing.T) {
			state, b := pruneState(t)
			code, out, errs := runIn(t, "", append([]string{"--state-dir", state, "runs", "prune", "--yes"}, c.args...)...)
			if code != 0 {
				t.Fatalf("exit %d: %s", code, errs)
			}
			if !strings.Contains(out, "Removed ") {
				t.Errorf("output:\n%s", out)
			}
			runs, volumes := left(t, state, b)
			if !slices.Equal(runs, sorted(c.runs)) {
				t.Errorf("records left: %v, want %v", runs, sorted(c.runs))
			}
			if !slices.Equal(volumes, sorted(c.volumes)) {
				t.Errorf("volumes left: %v, want %v", volumes, sorted(c.volumes))
			}
			// A pruned record's artifacts go with it.
			for _, id := range []string{goldenRunID, failedRunID} {
				_, err := os.Stat(filepath.Join(state, "runs", id))
				if gone := !slices.Contains(c.runs, id); gone != os.IsNotExist(err) {
					t.Errorf("run %s: directory gone %v, want %v", id, !gone, gone)
				}
			}
		})
	}
}

func TestRunsPruneLiveRun(t *testing.T) {
	state, b := pruneState(t)
	code, out, errs := runIn(t, "", "--state-dir", state, "runs", "prune", "--older-than", "0", "--status", "awaiting_gate,failed,succeeded,cancelled", "--yes")
	if code != 0 {
		t.Fatalf("exit %d: %s", code, errs)
	}
	if strings.Contains(out, runningRunID[:7]) {
		t.Errorf("listed the live run:\n%s", out)
	}
	runs, volumes := left(t, state, b)
	if !slices.Contains(runs, runningRunID) || !slices.Contains(volumes, runningRunID) {
		t.Errorf("live run touched: records %v, volumes %v", runs, volumes)
	}
}

func TestRunsPruneErrors(t *testing.T) {
	state, b := pruneState(t)
	for _, c := range []struct {
		args []string
		code int
		err  string
	}{
		{nil, 1, "pass --yes to prune without a terminal"},
		{[]string{"--status", "running"}, 2, "a running run is never pruned"},
		{[]string{"--older-than", "-1h"}, 2, "must not be negative"},
	} {
		code, _, errs := runIn(t, "", append([]string{"--state-dir", state, "runs", "prune"}, c.args...)...)
		if code != c.code || !strings.Contains(errs, c.err) {
			t.Errorf("%v: exit %d %q, want %d %q", c.args, code, errs, c.code, c.err)
		}
	}
	if runs, volumes := left(t, state, b); len(runs) != 3 || len(volumes) != 5 {
		t.Errorf("removed something: %v %v", runs, volumes)
	}
	// Nothing old enough, on a daemon with no fctl resources.
	useFakeBackend(t)
	empty := t.TempDir()
	if code, out, errs := runIn(t, "", "--state-dir", empty, "runs", "prune"); code != 0 || !strings.Contains(out, "Nothing to prune") {
		t.Errorf("empty: %d %q %q", code, out, errs)
	}
}

// TestRunsPruneBench prunes every trial's run, and the bench report still
// matches its goldens.
func TestRunsPruneBench(t *testing.T) {
	state := reportState(t)
	useFakeBackend(t)
	useClock(t, time.Date(2027, 1, 30, 0, 0, 0, 0, time.UTC))
	code, out, errs := runIn(t, "", "--state-dir", state, "runs", "prune", "--yes")
	if code != 0 {
		t.Fatalf("exit %d: %s", code, errs)
	}
	if !strings.Contains(out, "summary kept") {
		t.Errorf("output:\n%s", out)
	}
	ctx := context.Background()
	st, err := sqlite.Open(ctx, state)
	if err != nil {
		t.Fatal(err)
	}
	runs, err := st.ListRuns(ctx, store.ListOptions{All: true})
	if err != nil {
		t.Fatal(err)
	}
	trials, err := st.BenchTrials(ctx, "0b03000000000000")
	if err != nil {
		t.Fatal(err)
	}
	_ = st.Close()
	if len(runs) != 0 {
		t.Errorf("%d runs left", len(runs))
	}
	for _, tr := range trials {
		if (tr.RunID != "") != (tr.Pruned != nil) {
			t.Errorf("trial %s: run %q, pruned %v", tr.Key(), tr.RunID, tr.Pruned != nil)
		}
	}
	for _, c := range []struct {
		name string
		args []string
	}{
		{"one", []string{"--run", "0b01"}},
		{"three", []string{"--run", "0b03"}},
		{"combined", []string{"--run", "0b01", "--run", "0b0c"}},
	} {
		for _, ext := range []string{".txt", ".json"} {
			args := []string{"--state-dir", state, "--factory", t.TempDir(), "bench", "report", "trio"}
			if ext == ".json" {
				args = append([]string{"--output", "json"}, args...)
			}
			code, out, errs := runIn(t, "", append(args, c.args...)...)
			if code != 0 {
				t.Fatalf("%s%s: exit %d: %s", c.name, ext, code, errs)
			}
			want, err := os.ReadFile(filepath.Join("testdata", "bench", "report-"+c.name+ext))
			if err != nil {
				t.Fatal(err)
			}
			if out != string(want) {
				t.Errorf("report %s%s changed after pruning:\n%s", c.name, ext, out)
			}
		}
	}
}
