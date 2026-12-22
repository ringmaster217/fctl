package engine

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/ringmaster217/fctl/pkg/blueprint/walk"
	"github.com/ringmaster217/fctl/pkg/events"
	"github.com/ringmaster217/fctl/pkg/harness"
	hfake "github.com/ringmaster217/fctl/pkg/harness/fake"
	"github.com/ringmaster217/fctl/pkg/store"
)

// inline runs attempt n of an inline foreman stage in the root scope.
func (r *run) inline(t *testing.T, n int, from string, fromHeads map[string]string, resumeID, handoff string) (stageOutput, error) {
	t.Helper()
	a := walk.Action{Kind: walk.ActStart, Stage: "foreman", StageKind: events.KindInline, Worker: "foreman", Visit: n, From: from}
	out, err := r.stageRun(context.Background(), stageInput{a: a, n: n, wp: r.p.root, prompt: "do it",
		home: homeVolume(r.rec.ID, ""), resumeID: resumeID, handoff: handoff, fromHeads: fromHeads})
	r.removeWorkspace(context.Background(), out.ws)
	return out, err
}

func (e *env) events(t *testing.T, id string, typ events.Type) []events.SessionData {
	t.Helper()
	evs, err := e.store.Events(context.Background(), id, 0)
	if err != nil {
		t.Fatal(err)
	}
	var out []events.SessionData
	for _, ev := range evs {
		if ev.Type == typ {
			out = append(out, ev.Data.(events.SessionData))
		}
	}
	return out
}

func TestInlineStageResumes(t *testing.T) {
	e := newEnv(t, nil)
	e.harness.Scripts = []hfake.Script{
		{Files: []hfake.File{{Path: "a.txt", Content: "first\n"}}, Result: harness.Result{SessionID: "s1"}},
		{Result: harness.Result{SessionID: "s2"}},
	}
	r := e.testRun(t)
	first, err := r.inline(t, 1, "", nil, "", "")
	if err != nil {
		t.Fatal(err)
	}
	second, err := r.inline(t, 2, first.bundle, first.heads, "s1", "")
	if err != nil {
		t.Fatal(err)
	}
	reqs := e.harness.Requests()
	if reqs[0].ResumeID != "" || reqs[1].ResumeID != "s1" || reqs[1].Prompt != "do it" || second.res.SessionID != "s2" {
		t.Fatalf("requests %+v, second %+v", reqs, second.res)
	}
	if got := e.events(t, r.rec.ID, events.SessionResumed); len(got) != 1 || got[0].SessionID != "s1" || got[0].Attempt != 2 {
		t.Fatalf("session.resumed %+v", got)
	}
	// The home volume is the root scope's, kept across stages and sweeps.
	if ok, _ := e.backend.VolumeExists(context.Background(), homeVolume(r.rec.ID, "")); !ok {
		t.Error("the root scope's home volume is gone")
	}
}

func TestFailedResumeHandsOff(t *testing.T) {
	e := newEnv(t, nil)
	e.harness.Scripts = []hfake.Script{
		{Files: []hfake.File{{Path: "a.txt", Content: "first\n"}}, Result: harness.Result{SessionID: "s1", FinalMessage: "wrote a"}},
		{WaitErr: fmt.Errorf("%w: No conversation found with session ID: s1", harness.ErrResumeFailed)},
		// The fresh session still sees the first stage's work.
		{Commands: []string{"test \"$(cat a.txt)\" = first"}, Result: harness.Result{SessionID: "s3", Usage: events.Usage{OutputTokens: 5}}},
	}
	r := e.testRun(t)
	first, err := r.inline(t, 1, "", nil, "", "")
	if err != nil {
		t.Fatal(err)
	}
	r.emit(context.Background(), events.StageStarted, events.StageStartedData{StageRef: events.StageRef{Stage: "foreman", Attempt: 1},
		Visit: 1, Worker: "foreman", Kind: events.KindInline})
	r.emit(context.Background(), events.StageFinished, events.StageFinishedData{StageRef: events.StageRef{Stage: "foreman", Attempt: 1},
		Result: events.StageResult{Summary: "wrote a"}, SessionID: "s1", Bundle: first.bundle, Heads: first.heads, Changed: true})
	second, err := r.inline(t, 2, first.bundle, first.heads, "s1", "")
	if err != nil {
		t.Fatal(err)
	}
	reqs := e.harness.Requests()
	if len(reqs) != 3 || reqs[1].ResumeID != "s1" || reqs[2].ResumeID != "" {
		t.Fatalf("requests %+v", reqs)
	}
	p := reqs[2].Prompt
	for _, want := range []string{"# Handoff", "the harness no longer had it", "<task>\nFix the failing test\n</task>", "wrote a", "+first", "do it"} {
		if !strings.Contains(p, want) {
			t.Errorf("handoff prompt lacks %q:\n%s", want, p)
		}
	}
	if !strings.HasSuffix(p, "do it") {
		t.Errorf("the stage prompt must follow the handoff:\n%s", p)
	}
	if second.res.SessionID != "s3" || second.res.Usage.OutputTokens != 5 {
		t.Errorf("result %+v", second.res)
	}
	got := e.events(t, r.rec.ID, events.SessionHandoff)
	if len(got) != 1 || got[0].Reason != events.HandoffResumeFailed || got[0].SessionID != "s1" {
		t.Fatalf("session.handoff %+v", got)
	}
	if len(e.events(t, r.rec.ID, events.SessionResumed)) != 0 {
		t.Error("a failed resume was recorded as resumed")
	}
	stored, err := r.readArtifact(context.Background(), store.AttemptArtifact(2, "foreman", store.KindPrompt))
	if err != nil || !strings.HasPrefix(string(stored), "# Handoff") {
		t.Errorf("stored prompt %q: %v", stored, err)
	}
}

func TestHandoffWithoutResumableSession(t *testing.T) {
	e := newEnv(t, nil)
	e.harness.Scripts = []hfake.Script{{Result: harness.Result{SessionID: "s1"}}, {}, {}}
	r := e.testRun(t)
	ctx := context.Background()
	if _, err := r.inline(t, 1, "", nil, "", ""); err != nil {
		t.Fatal(err)
	}
	home := homeVolume(r.rec.ID, "")
	if got := r.handoffReason(ctx, r.p.root, home); got != "" {
		t.Fatalf("home volume present: %q", got)
	}
	// The home volume is gone: no resume is tried.
	if err := e.backend.RemoveVolume(ctx, home); err != nil {
		t.Fatal(err)
	}
	if got := r.handoffReason(ctx, r.p.root, home); got != events.HandoffNoSession {
		t.Fatalf("home volume gone: %q", got)
	}
	if _, err := r.inline(t, 2, "", nil, "s1", events.HandoffNoSession); err != nil {
		t.Fatal(err)
	}
	reqs := e.harness.Requests()
	if reqs[1].ResumeID != "" || !strings.Contains(reqs[1].Prompt, "its saved state is gone") || !strings.Contains(reqs[1].Prompt, "No code has changed yet.") {
		t.Fatalf("request %+v", reqs[1])
	}
	// A harness that cannot resume always hands off.
	wp := *r.p.root
	wp.canResume = false
	if got := r.handoffReason(ctx, &wp, home); got != events.HandoffNoResume {
		t.Fatalf("harness without resume: %q", got)
	}
	got := e.events(t, r.rec.ID, events.SessionHandoff)
	if len(got) != 1 || got[0].Reason != events.HandoffNoSession {
		t.Fatalf("session.handoff %+v", got)
	}
}

func TestInlineStageSeesChildWork(t *testing.T) {
	e := newEnv(t, nil)
	e.harness.Scripts = []hfake.Script{
		{Files: []hfake.File{{Path: "a.txt", Content: "inline\n"}}, Result: harness.Result{SessionID: "s1"}},
		{Files: []hfake.File{{Path: "b.txt", Content: "child\n"}}, Result: harness.Result{SessionID: "c1"}},
		{Commands: []string{"test \"$(cat a.txt)\" = inline", "test \"$(cat b.txt)\" = child"}, Result: harness.Result{SessionID: "s2"}},
	}
	r := e.testRun(t)
	first, err := r.inline(t, 1, "", nil, "", "")
	if err != nil {
		t.Fatal(err)
	}
	child := r.testAttempt(t, 2, first.bundle, first.heads, false)
	if !child.changed || child.bundle != "002-foreman.bundle" {
		t.Fatalf("child %+v", child)
	}
	if _, err := r.inline(t, 3, child.bundle, child.heads, "s1", ""); err != nil {
		t.Fatal(err)
	}
	reqs := e.harness.Requests()
	if reqs[1].ResumeID != "" || reqs[2].ResumeID != "s1" {
		t.Fatalf("requests %+v", reqs)
	}
	// The child's home volume is its own, and removed with its attempt by
	// leaf; the root scope's stays.
	vols := e.backend.Volumes()
	if !slices.Contains(vols, homeVolume(r.rec.ID, "")) {
		t.Errorf("volumes %v", vols)
	}
}
