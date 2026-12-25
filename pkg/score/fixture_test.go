package score

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/ringmaster217/fctl/pkg/events"
	"github.com/ringmaster217/fctl/pkg/store"
	"github.com/ringmaster217/fctl/pkg/store/sqlite"
)

var ctx = context.Background()

var t0 = time.Date(2026, 12, 23, 9, 0, 0, 0, time.UTC)

// fixture writes runs into a store by hand: a record, its events and its
// artifacts, as the engine would have left them.
type fixture struct {
	t   *testing.T
	st  *sqlite.Store
	seq map[string]int64
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	st, err := sqlite.Open(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	return &fixture{t: t, st: st, seq: map[string]int64{}}
}

func (f *fixture) create(r *store.Run) *store.Run {
	f.t.Helper()
	if r.StartedAt.IsZero() {
		r.StartedAt = t0
	}
	if r.Factory == "" {
		r.Factory = "test factory"
	}
	if err := f.st.CreateRun(ctx, r); err != nil {
		f.t.Fatal(err)
	}
	return r
}

func (f *fixture) emit(runID string, typ events.Type, d events.Data) {
	f.t.Helper()
	f.seq[runID]++
	ev := events.Event{Type: typ, RunID: runID, Seq: f.seq[runID], Time: t0.Add(time.Duration(f.seq[runID]) * time.Second), Data: d}
	if err := f.st.AppendEvents(ctx, ev); err != nil {
		f.t.Fatal(err)
	}
}

func (f *fixture) artifact(runID, name, content string) {
	f.t.Helper()
	w, err := f.st.CreateArtifact(ctx, runID, name)
	if err != nil {
		f.t.Fatal(err)
	}
	_, _ = w.Write([]byte(content))
	if err := w.Close(); err != nil {
		f.t.Fatal(err)
	}
}

func (f *fixture) history(r *store.Run) *History {
	f.t.Helper()
	h, err := Load(ctx, f.st, r)
	if err != nil {
		f.t.Fatal(err)
	}
	return h
}

// transcript is a Claude Code stream-json transcript with one tool call,
// assistant text, an event type fctl does not know, and a final result.
func transcript(text string) string {
	return strings.Join([]string{
		`{"type":"system","subtype":"init","session_id":"s1","model":"claude-sonnet-5-5"}`,
		`{"type":"assistant","message":{"content":[{"type":"tool_use","id":"tu1","name":"Bash","input":{"command":"npm test"}}]}}`,
		`{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"tu1","content":"1 failing","is_error":true}]}}`,
		`{"type":"brand_new_event","payload":{"x":1}}`,
		`not json at all`,
		`{"type":"assistant","message":{"content":[{"type":"text","text":"` + text + `"}]}}`,
		`{"type":"result","subtype":"success","is_error":false,"num_turns":2,"result":"` + text + `","total_cost_usd":0.01}`,
	}, "\n") + "\n"
}

func ref(stage, scope string, n int) events.StageRef {
	return events.StageRef{Stage: stage, Scope: scope, Attempt: n}
}

// blueprintRun is the README-shaped run the dossier and target tests use:
//
//	1 triage    inline (foreman), finished
//	2 build     scope stage
//	3   implement child (implementer), changed code
//	4   lint      script stage
//	5   review    inline (foreman), failed
//	6   review    inline (foreman), finished (a revisit after the restart)
//	7 handoff   inline (foreman), finished, delivered a draft PR
//	8 notes     skipped
func blueprintRun(f *fixture) *store.Run {
	r := f.create(&store.Run{ID: "01jzz00000aaaaaa", Task: "Fix the mean so the tests pass.", Worker: "foreman", Mode: "draft-pr",
		Status: store.StatusSucceeded, Blueprint: true, EndedAt: t0.Add(time.Hour),
		Bases:    []store.Base{{Repo: "acme/widget", Dir: "widget", Branch: "main", SHA: strings.Repeat("a", 40), Work: "fctl/x"}},
		Delivery: store.Delivery{Outcome: "opened", PRs: []string{"https://github.com/acme/widget/pull/7"}, Changed: true},
		Deliveries: []store.StageDelivery{{Stage: "handoff", Attempt: 7, Mode: "draft-pr",
			Delivery: store.Delivery{Outcome: "opened", PRs: []string{"https://github.com/acme/widget/pull/7"}, Changed: true}}}})
	id := r.ID
	f.emit(id, events.RunStarted, events.RunStartedData{Factory: "test factory", Worker: "foreman", Mode: "draft-pr", Task: r.Task, Blueprint: true})
	f.emit(id, events.StageStarted, events.StageStartedData{StageRef: ref("triage", "", 1), Visit: 1, Worker: "foreman", Kind: events.KindInline})
	f.emit(id, events.StageFinished, events.StageFinishedData{StageRef: ref("triage", "", 1), Result: events.StageResult{Summary: "The mean divides by the wrong count."}, Source: "result.json"})
	f.emit(id, events.StageStarted, events.StageStartedData{StageRef: ref("build", "", 2), Visit: 1, Worker: "foreman", Kind: events.KindScope})
	f.emit(id, events.ScopeEntered, events.ScopeData{Scope: "build", Stage: "build", Attempt: 2})
	f.emit(id, events.StageStarted, events.StageStartedData{StageRef: ref("implement", "build", 3), Visit: 1, Worker: "implementer", Kind: events.KindChild})
	f.emit(id, events.StageFinished, events.StageFinishedData{StageRef: ref("implement", "build", 3), Result: events.StageResult{Summary: "Fixed mean.", PRTitle: "Fix mean"},
		Source: "result.json", Changed: true, Bundle: "003-implement.bundle", Heads: map[string]string{"widget": strings.Repeat("b", 40)}})
	f.emit(id, events.StageStarted, events.StageStartedData{StageRef: ref("lint", "build", 4), Visit: 1, Kind: events.KindScript})
	f.emit(id, events.ScriptFinished, events.ScriptData{StageRef: ref("lint", "build", 4), ExitCode: 0, Tail: "lint ok", Duration: 2})
	f.emit(id, events.StageFinished, events.StageFinishedData{StageRef: ref("lint", "build", 4), Result: events.StageResult{Summary: "exit 0"}, Source: "script"})
	f.emit(id, events.StageStarted, events.StageStartedData{StageRef: ref("review", "build", 5), Visit: 1, Worker: "foreman", Kind: events.KindInline})
	f.emit(id, events.StageFailed, events.StageFailedData{StageRef: ref("review", "build", 5), Reason: "agent-failed", Error: "boom"})
	f.emit(id, events.StageStarted, events.StageStartedData{StageRef: ref("review", "build", 6), Visit: 1, Worker: "foreman", Kind: events.KindInline, Restarts: 5})
	f.emit(id, events.ScriptFinished, events.ScriptData{StageRef: ref("review", "build", 6), Gate: "tests", ExitCode: 1, Tail: "1 failing\nexpected 2", Duration: 3})
	f.emit(id, events.StageFinished, events.StageFinishedData{StageRef: ref("review", "build", 6), Result: events.StageResult{Summary: "Looks good."}, Source: "final-message"})
	f.emit(id, events.ScopeExited, events.ScopeData{Scope: "build", Stage: "build", Attempt: 2})
	f.emit(id, events.StageStarted, events.StageStartedData{StageRef: ref("handoff", "", 7), Visit: 1, Worker: "foreman", Kind: events.KindInline})
	f.emit(id, events.StageFinished, events.StageFinishedData{StageRef: ref("handoff", "", 7), Result: events.StageResult{Summary: "Opened the PR."}, Source: "result.json"})
	f.emit(id, events.DeliveryDone, events.DeliveryData{Mode: "draft-pr", Outcome: "opened", PRs: []string{"https://github.com/acme/widget/pull/7"}, Stage: "handoff", Attempt: 7})
	f.emit(id, events.StageSkipped, events.StageSkippedData{StageRef: ref("notes", "", 8), Note: "skipped with --skip"})
	f.emit(id, events.RunFinished, events.RunFinishedData{Status: "succeeded"})

	for n, stage := range map[int]string{1: "triage", 3: "implement", 6: "review", 7: "handoff"} {
		f.artifact(id, store.AttemptArtifact(n, stage, store.KindPrompt), fmt.Sprintf("# %s\n\nDo the %s stage.\n", stage, stage))
		f.artifact(id, store.AttemptArtifact(n, stage, store.KindTranscript), transcript(stage+" finished"))
	}
	f.artifact(id, store.AttemptArtifact(1, "triage", store.KindResult), `{"summary":"The mean divides by the wrong count."}`)
	f.artifact(id, store.AttemptArtifact(3, "implement", store.KindResult), `{"summary":"Fixed mean.","pr":{"title":"Fix mean","body":"Divide by length."}}`)
	f.artifact(id, store.AttemptArtifact(3, "implement", store.KindDiff), "diff --git a/stats.js b/stats.js\n-  return sum / (xs.length - 1)\n+  return sum / xs.length\n")
	f.artifact(id, store.AttemptArtifact(3, "implement", store.KindBundle), "bundle")
	f.artifact(id, store.AttemptArtifact(4, "lint", store.KindScriptLog), "lint ok\n")
	f.artifact(id, store.ArtifactPatch, "From bbbb\nSubject: Fix mean\n\ndiff --git a/stats.js b/stats.js\n")
	return r
}

// m1Run is a run recorded by M1: no blueprint, no stage events, M1's
// artifact names.
func m1Run(f *fixture) *store.Run {
	r := f.create(&store.Run{ID: "01jzz00000bbbbbb", Task: "Fix the failing test", Worker: "foreman", Mode: "draft-pr", Status: store.StatusSucceeded,
		EndedAt: t0.Add(time.Minute), Delivery: store.Delivery{Outcome: "opened", PRs: []string{"https://github.com/acme/widget/pull/3"}, Changed: true},
		Bases: []store.Base{{Repo: "acme/widget", Dir: "widget", Branch: "main", SHA: strings.Repeat("c", 40)}}})
	f.emit(r.ID, events.RunStarted, events.RunStartedData{Factory: "test factory", Worker: "foreman", Mode: "draft-pr", Task: r.Task})
	f.emit(r.ID, events.ResultCollected, events.ResultData{Summary: "Fixed the failing test.", Source: "result.json"})
	f.emit(r.ID, events.DeliveryDone, events.DeliveryData{Mode: "draft-pr", Outcome: "opened", PRs: []string{"https://github.com/acme/widget/pull/3"}})
	f.emit(r.ID, events.RunFinished, events.RunFinishedData{Status: "succeeded"})
	f.artifact(r.ID, store.ArtifactTranscript, transcript("fixed"))
	f.artifact(r.ID, store.ArtifactResult, `{"summary":"Fixed the failing test."}`)
	f.artifact(r.ID, store.ArtifactBundle, "bundle")
	f.artifact(r.ID, store.ArtifactPatch, "From cccc\nSubject: Fix test\n\ndiff --git a/test.sh b/test.sh\n-exit 1\n+exit 0\n")
	return r
}
