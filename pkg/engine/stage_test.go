package engine

import (
	"context"
	"strings"
	"testing"

	"github.com/ringmaster217/fctl/pkg/blueprint/walk"
	"github.com/ringmaster217/fctl/pkg/events"
	"github.com/ringmaster217/fctl/pkg/harness"
	hfake "github.com/ringmaster217/fctl/pkg/harness/fake"
	"github.com/ringmaster217/fctl/pkg/store"
)

// testRun plans a run of the foreman and stores its record, as Run does,
// without walking it, so a test can call the stage executor directly. The
// run names its artifacts as a blueprint run does.
func (e *env) testRun(t *testing.T) *run {
	t.Helper()
	ctx := context.Background()
	req := TaskRequest{FactoryDir: e.dir, Task: "Fix the failing test", TaskSource: "argument", RunID: events.NewRunID(e.engine.now())}
	r := &run{e: e.engine, req: req, rec: &store.Run{ID: req.RunID, Task: req.Task, Status: store.StatusRunning, StartedAt: e.engine.now()},
		prepared: map[string]harness.Install{}, pulled: map[string]bool{}, homes: map[string]bool{}}
	p, err := e.engine.plan(ctx, r, req)
	if err != nil {
		t.Fatal(err)
	}
	r.p = p
	p.single = false
	if err := e.store.CreateRun(ctx, r.rec); err != nil {
		t.Fatal(err)
	}
	r.stored = true
	t.Cleanup(func() { r.stop(context.Background()) })
	return r
}

func (r *run) testAttempt(t *testing.T, n int, from string, fromHeads map[string]string, readOnly bool) stageOutput {
	t.Helper()
	a := walk.Action{Kind: walk.ActStart, Stage: "foreman", StageKind: events.KindChild, Worker: "foreman", Visit: n, From: from}
	out, err := r.stageRun(context.Background(), stageInput{a: a, n: n, wp: r.p.root, prompt: "do it", readOnly: readOnly,
		home: homeVolume(r.rec.ID, "child"), fromHeads: fromHeads})
	if err != nil {
		t.Fatal(err)
	}
	r.removeWorkspace(context.Background(), out.ws)
	return out
}

func TestStageFromBundle(t *testing.T) {
	e := newEnv(t, nil)
	e.harness.Scripts = []hfake.Script{
		{Files: []hfake.File{{Path: "a.txt", Content: "first\n"}}, Result: harness.Result{FinalMessage: "wrote a"}},
		// The second stage sees the first stage's commit, and adds to it.
		{Commands: []string{"test \"$(cat a.txt)\" = first", "git log --oneline | grep -q 'uncommitted changes'"},
			Files: []hfake.File{{Path: "b.txt", Content: "second\n"}}, Result: harness.Result{FinalMessage: "wrote b"}},
	}
	r := e.testRun(t)
	first := r.testAttempt(t, 1, "", nil, false)
	if !first.changed || first.bundle != "001-foreman.bundle" || len(first.heads) != 1 {
		t.Fatalf("first attempt %+v", first)
	}
	second := r.testAttempt(t, 2, first.bundle, first.heads, false)
	if !second.changed || second.bundle != "002-foreman.bundle" || second.heads["widget"] == first.heads["widget"] {
		t.Fatalf("second attempt %+v", second)
	}
	// The second bundle is cumulative from the base: both commits.
	if c := second.ws.changes[0]; c.Base != r.rec.Bases[0].SHA || c.Commits != 2 {
		t.Errorf("second change %+v, want two commits from base %s", c, r.rec.Bases[0].SHA)
	}
	for _, name := range []string{"001-foreman.bundle", "002-foreman.bundle", "final.bundle", "changes.patch", "001-foreman.transcript.jsonl", "002-foreman.setup.log", "001-foreman.result.json"} {
		if _, err := r.readArtifact(context.Background(), name); err != nil && name != "001-foreman.result.json" {
			t.Errorf("artifact %s: %v", name, err)
		}
	}
	// Each attempt's own diff: the second holds b.txt only.
	d1, err1 := r.readArtifact(context.Background(), "001-foreman.diff")
	d2, err2 := r.readArtifact(context.Background(), "002-foreman.diff")
	if err1 != nil || err2 != nil || !strings.Contains(string(d1), "+first") || !strings.Contains(string(d2), "+second") || strings.Contains(string(d2), "+first") {
		t.Errorf("attempt diffs:\n%s\n%s\n(%v %v)", d1, d2, err1, err2)
	}
}

func TestReadOnlyStageDiscardsItsBundle(t *testing.T) {
	e := newEnv(t, nil)
	e.harness.Scripts = []hfake.Script{
		{Files: []hfake.File{{Path: "a.txt", Content: "first\n"}}},
		{Files: []hfake.File{{Path: "scratch.txt", Content: "notes\n"}}},
	}
	r := e.testRun(t)
	first := r.testAttempt(t, 1, "", nil, false)
	ro := r.testAttempt(t, 2, first.bundle, first.heads, true)
	if !ro.discarded || ro.bundle != "" || ro.heads != nil || ro.ws.changes != nil {
		t.Fatalf("read-only attempt %+v", ro)
	}
	if _, err := r.readArtifact(context.Background(), "002-foreman.bundle"); err == nil {
		t.Error("a read-only stage stored a bundle")
	}
	// A read-only stage that changes nothing is not "discarded".
	e.harness.Scripts = []hfake.Script{{}}
	quiet := r.testAttempt(t, 3, first.bundle, first.heads, true)
	if quiet.discarded || quiet.changed {
		t.Errorf("quiet read-only attempt %+v", quiet)
	}
}
