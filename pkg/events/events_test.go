package events

import (
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"
)

func sample(t Type) Data {
	ref := StageRef{Stage: "implement", Scope: "build", Attempt: 3}
	switch t {
	case RunStarted:
		return RunStartedData{Factory: "f", Worker: "foreman", Mode: "draft-pr", ModeSource: "factory", Task: "fix it"}
	case RunFinished:
		return RunFinishedData{Status: "failed", Reason: "interrupted", Error: "boom", Usage: Usage{InputTokens: 1, OutputTokens: 2, CacheReadTokens: 3, CacheWriteTokens: 4, CostUSD: 0.5}}
	case PhaseStarted, PhaseFinished:
		return PhaseData{Phase: PhaseSetup, Note: "n"}
	case PhaseFailed:
		return PhaseData{Phase: PhaseAgent, Error: "e"}
	case SetupOutput:
		return OutputData{Index: 2, Command: "make", Stream: "stderr", Line: "warning"}
	case HarnessMessage:
		return MessageData{Role: "assistant", Text: "hello"}
	case ToolStarted:
		return ToolData{ID: "t1", Name: "Bash", Input: "ls"}
	case ToolFinished:
		return ToolData{ID: "t1", Name: "Bash", Output: "a b", IsError: true}
	case UsageUpdated:
		return UsageData{Usage: Usage{InputTokens: 10, CostUSD: 0.01}, Turns: 3}
	case ResultCollected:
		return ResultData{Summary: "done", Source: "final-message", Note: "result.json missing"}
	case DeliveryDone:
		return DeliveryData{Mode: "pr", Outcome: "opened", PRs: []string{"https://x/1"}, Branches: []string{"fctl/a"}, PatchDir: "p",
			Stage: "implement", Attempt: 3, ModeSource: "stage x-fctl.delivery", Note: "n"}
	case StageStarted:
		return StageStartedData{StageRef: ref, Visit: 2, Worker: "task-worker", Kind: KindChild, From: "002-spec.bundle", Restarts: 2, Job: true, Parent: 1}
	case StageFinished:
		return StageFinishedData{StageRef: ref, Result: StageResult{Summary: "s", Artifacts: map[string]string{"spec": "docs/spec.md"}, PRTitle: "t", PRBody: "b"},
			Source: "result.json", Note: "n", Changed: true, Bundle: "003-implement.bundle", Heads: map[string]string{"app": "abc"},
			SessionID: "sess", Usage: Usage{InputTokens: 4}, Turns: 2, Duration: 1500}
	case StageFailed:
		return StageFailedData{StageRef: ref, Reason: "agent-failed", Error: "boom", Usage: Usage{OutputTokens: 1}}
	case StageSkipped:
		return StageSkippedData{StageRef: ref, Note: "--skip"}
	case ScopeEntered, ScopeExited:
		return ScopeData{Scope: "checks", Stage: "checks", Attempt: 4, Parallel: true, Jobs: []string{"lint", "review"}}
	case SessionResumed:
		return SessionData{StageRef: ref, SessionID: "sess"}
	case SessionHandoff:
		return SessionData{StageRef: ref, SessionID: "sess", Reason: HandoffResumeFailed}
	case RouteDecided:
		code := 1
		return RouteData{StageRef: ref, Candidates: []string{"implement", "spec"}, Target: "spec", Reason: "revise", Model: "m",
			Usage: Usage{InputTokens: 9, CostUSD: 0.001}, ExitCode: &code, Skipped: true, Retried: true}
	case GateEvaluated:
		return GateData{StageRef: ref, Gate: "signoff", Opens: true, Reason: "API change", Model: "m", Usage: Usage{InputTokens: 1}}
	case GateOpened:
		return GateData{StageRef: ref, Gate: "signoff", Prompt: "Approve?", Outputs: "approved or revise"}
	case GateAnswered:
		return GateData{StageRef: ref, Gate: "signoff", Answer: "approved", Source: AnswerFlag}
	case ScriptOutput:
		return ScriptOutputData{StageRef: ref, Gate: "tests", Stream: "stdout", Line: "ok"}
	case ScriptFinished:
		return ScriptData{StageRef: ref, Gate: "tests", ExitCode: 124, Tail: "timeout", Duration: 30, TimedOut: true, Log: "003-tests.script.log"}
	case RunPaused:
		return RunPausedData{StageRef: ref, Gate: "signoff"}
	case RunResumed:
		return RunResumedData{From: "failed", Reason: "interrupted", FactoryChanged: true}
	case ScoreStarted:
		return ScorePassData{Pass: 2, PassID: 9, Trigger: "fctl score", FactoryHash: "abc", Targets: 3, Skipped: 1}
	case ScoreRecorded:
		return ScoreData{Pass: 2, Scorer: "quality", Target: "stages", Stage: "implement", Scope: "build", Attempt: 3, Worker: "w", Judge: "classification",
			Label: "approve", Score: 1, Passed: true, Reason: "good", Model: "m", Usage: Usage{InputTokens: 3}}
	case ScoreSkipped:
		return ScoreData{Pass: 2, Scorer: "quality", Target: "stages", Stage: "lint", Attempt: 4, Skip: "script stage"}
	case ScoreFailed:
		return ScoreData{Pass: 2, Scorer: "quality", Target: "task", Judge: "sandboxed", Error: "no answer", Model: "m"}
	case BenchTrialStarted:
		return BenchTrialData{Configuration: "a", TaskSlug: "fix", Trial: 1, Run: "r1"}
	case EgressStarted:
		return EgressStartedData{StageRef: ref, Container: EgressAgent, Tag: "003-implement.egress.jsonl", Policy: "abc123", Allowed: []string{"api.anthropic.com", "registry.npmjs.org"},
			Denied: []string{"x.org"}, Source: "workers/w/worker.md:3:1 (worker)", Platform: []string{"api.anthropic.com"}}
	case EgressDenied:
		return EgressDeniedData{StageRef: ref, Gate: "tests", Container: EgressScript, Tag: "t", Host: "example.com", Port: 443, Rule: "not-listed", Count: 2}
	case IssueUpdated:
		return IssueData{Issue: "acme/widget#1", Status: "running", Error: "no"}
	case DeliveryBlocked:
		return DeliveryBlockedData{StageRef: ref, Mode: "draft-pr", Findings: []SecretFinding{{Secret: "NPM_TOKEN", Repo: "acme/widget", File: ".npmrc", Line: 2}}}
	case BenchTrialFinished:
		return BenchTrialData{Configuration: "a", TaskSlug: "fix", Trial: 1, Run: "r1", Status: "passed", Label: "pass", Error: "e", Usage: Usage{CostUSD: 1}, Duration: 5}
	}
	return nil
}

func TestJSONRoundTripEveryType(t *testing.T) {
	ts := time.Date(2026, 12, 21, 10, 0, 0, 123, time.UTC)
	for _, typ := range Types() {
		ev := Event{Type: typ, RunID: "r1", Seq: 7, Time: ts, Data: sample(typ)}
		b, err := json.Marshal(ev)
		if err != nil {
			t.Fatalf("%s: %v", typ, err)
		}
		if !strings.HasPrefix(string(b), `{"v":1,"type":"`+string(typ)+`"`) {
			t.Errorf("%s: encoding %s does not start with version and type", typ, b)
		}
		var got Event
		if err := json.Unmarshal(b, &got); err != nil {
			t.Fatalf("%s: %v", typ, err)
		}
		if !reflect.DeepEqual(got, ev) {
			t.Errorf("%s round trip:\n got %#v\nwant %#v", typ, got, ev)
		}
		b2, _ := json.Marshal(got)
		if string(b2) != string(b) {
			t.Errorf("%s: re-encoding differs:\n%s\n%s", typ, b, b2)
		}
	}
}

func TestEveryTypeHasData(t *testing.T) {
	for _, typ := range Types() {
		if newData(typ) == nil || sample(typ) == nil {
			t.Errorf("%s has no payload type or sample", typ)
		}
	}
}

func TestUnmarshalRefusals(t *testing.T) {
	for _, in := range []string{
		`{"v":2,"type":"run.started","run":"r","seq":1,"time":"2026-01-01T00:00:00Z","data":{}}`,
		`{"v":0,"type":"run.started"}`,
		`{"v":1,"type":"nope","data":{}}`,
		`{"v":1,"type":"run.started","data":{"task":5}}`,
	} {
		var e Event
		if err := json.Unmarshal([]byte(in), &e); err == nil {
			t.Errorf("Unmarshal(%s) succeeded", in)
		}
	}
	if _, err := json.Marshal(Event{Type: "nope"}); err == nil {
		t.Error("Marshal of unknown type succeeded")
	}
}

// TestMapStringsReachesEveryFreeTextField checks that redaction reaches
// every string field of every payload that carries text a run produced.
func TestMapStringsReachesEveryFreeTextField(t *testing.T) {
	// Fields that hold names, enums, paths or IDs rather than free text.
	structural := map[string]bool{
		"Factory": true, "Worker": true, "Mode": true, "ModeSource": true, "Status": true, "Reason": true,
		"Phase": true, "Command": true, "Stream": true, "Role": true, "ID": true, "Name": true, "Source": true,
		"Outcome": true, "PatchDir": true, "Stage": true, "Scope": true, "Kind": true, "From": true, "Bundle": true,
		"SessionID": true, "Target": true, "Model": true, "Gate": true, "Log": true, "Candidates": true, "Jobs": true,
		"PRs": true, "Branches": true, "Heads": true,
		"Trigger": true, "FactoryHash": true, "Scorer": true, "Judge": true, "Label": true, "Skip": true,
		"Configuration": true, "TaskSlug": true, "Run": true,
		"Container": true, "Tag": true, "Policy": true, "Rule": true,
	}
	for _, typ := range Types() {
		orig := sample(typ)
		got := orig.mapStrings(func(string) string { return "X" })
		checkMapped(t, string(typ), reflect.ValueOf(orig), reflect.ValueOf(got), structural)
	}
}

func checkMapped(t *testing.T, where string, orig, got reflect.Value, structural map[string]bool) {
	t.Helper()
	for i := 0; i < orig.NumField(); i++ {
		f := orig.Type().Field(i)
		o, g := orig.Field(i), got.Field(i)
		switch {
		case f.Anonymous || f.Type.Kind() == reflect.Struct:
			checkMapped(t, where+"."+f.Name, o, g, structural)
		case f.Type.Kind() == reflect.String && o.String() != "" && !structural[f.Name] && g.String() != "X":
			t.Errorf("%s.%s is not redacted", where, f.Name)
		}
	}
}

func TestMapStrings(t *testing.T) {
	ev := Event{Type: HarnessMessage, Data: MessageData{Role: "assistant", Text: "token=abc"}}
	got := ev.MapStrings(func(s string) string { return strings.ReplaceAll(s, "abc", "***") })
	if got.Data.(MessageData).Text != "token=***" {
		t.Errorf("got %#v", got.Data)
	}
	if ev.Data.(MessageData).Text != "token=abc" {
		t.Error("MapStrings changed the original")
	}
}

func TestBusOrderUnderConcurrentPublishers(t *testing.T) {
	b := NewBus()
	s1 := b.Subscribe(SubscribeOptions{Buffer: 4})
	s2 := b.Subscribe(SubscribeOptions{Buffer: 1000, Lossy: true})
	const pubs, each = 8, 200
	var got1, got2 []Event
	var rd sync.WaitGroup
	rd.Add(2)
	go func() {
		defer rd.Done()
		for e := range s1.C() {
			got1 = append(got1, e)
		}
	}()
	go func() {
		defer rd.Done()
		for e := range s2.C() {
			got2 = append(got2, e)
		}
	}()
	var wg sync.WaitGroup
	for p := range pubs {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := range each {
				b.Publish(Event{Type: SetupOutput, RunID: "r", Data: OutputData{Index: p, Line: string(rune('a' + i%26))}})
			}
		}()
	}
	wg.Wait()
	b.Close()
	rd.Wait()
	if len(got1) != pubs*each || len(got2) != pubs*each {
		t.Fatalf("got %d and %d events, want %d", len(got1), len(got2), pubs*each)
	}
	for i := range got1 {
		if got1[i].Seq != int64(i+1) {
			t.Fatalf("subscriber 1 event %d has seq %d", i, got1[i].Seq)
		}
		if got2[i].Seq != got1[i].Seq || got2[i].Data != got1[i].Data {
			t.Fatalf("subscribers disagree at %d", i)
		}
	}
}

func TestBusBackpressureAndLossyUsage(t *testing.T) {
	b := NewBus()
	store := b.Subscribe(SubscribeOptions{Buffer: 1})
	view := b.Subscribe(SubscribeOptions{Buffer: 1, Lossy: true})
	b.Publish(Event{Type: UsageUpdated, RunID: "r"}) // fills both buffers
	// The view's buffer is full: a usage update is dropped for it, but the
	// lossless store blocks the publisher until it reads.
	done := make(chan struct{})
	go func() {
		b.Publish(Event{Type: UsageUpdated, RunID: "r"})
		close(done)
	}()
	select {
	case <-done:
		t.Fatal("Publish did not block on a full lossless subscriber")
	case <-time.After(50 * time.Millisecond):
	}
	<-store.C()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("Publish still blocked after the store read")
	}
	if view.Dropped() != 1 {
		t.Errorf("view dropped %d, want 1", view.Dropped())
	}
	if e := <-store.C(); e.Seq != 2 {
		t.Errorf("store got seq %d, want 2", e.Seq)
	}
	// A non-usage event is never dropped, even for a lossy subscriber.
	done2 := make(chan struct{})
	go func() {
		b.Publish(Event{Type: PhaseStarted, RunID: "r", Data: PhaseData{Phase: PhaseAgent}})
		close(done2)
	}()
	<-store.C()
	select {
	case <-done2:
		t.Fatal("a phase event was dropped or did not wait for the lossy view")
	case <-time.After(50 * time.Millisecond):
	}
	if e := <-view.C(); e.Seq != 1 {
		t.Errorf("view first event seq %d, want 1", e.Seq)
	}
	<-done2
	if e := <-view.C(); e.Type != PhaseStarted {
		t.Errorf("view got %s, want phase.started", e.Type)
	}
	if view.Dropped() != 1 {
		t.Errorf("view dropped %d, want 1", view.Dropped())
	}
}

func TestSubscriptionCloseReleasesPublisher(t *testing.T) {
	b := NewBus()
	s := b.Subscribe(SubscribeOptions{Buffer: 1})
	b.Publish(Event{Type: PhaseStarted, RunID: "r"})
	done := make(chan struct{})
	go func() {
		b.Publish(Event{Type: PhaseStarted, RunID: "r"})
		close(done)
	}()
	time.Sleep(20 * time.Millisecond)
	s.Close()
	<-done
	s.Close()
	b.Close()
	late := b.Subscribe(SubscribeOptions{})
	if _, ok := <-late.C(); ok {
		t.Error("subscription on a closed bus is open")
	}
	if ev := b.Publish(Event{Type: PhaseStarted, RunID: "r"}); ev.Seq != 3 {
		t.Errorf("seq after close %d, want 3", ev.Seq)
	}
}

func TestSeqPerRun(t *testing.T) {
	b := NewBus()
	fixed := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	b.Now = func() time.Time { return fixed }
	if e := b.Publish(Event{Type: PhaseStarted, RunID: "a"}); e.Seq != 1 || !e.Time.Equal(fixed) {
		t.Errorf("got %d %v", e.Seq, e.Time)
	}
	if e := b.Publish(Event{Type: PhaseStarted, RunID: "b"}); e.Seq != 1 {
		t.Errorf("run b seq %d", e.Seq)
	}
	if e := b.Publish(Event{Type: PhaseStarted, RunID: "a"}); e.Seq != 2 {
		t.Errorf("run a seq %d", e.Seq)
	}
}

func TestRunIDs(t *testing.T) {
	t1 := time.Date(2026, 12, 21, 10, 0, 0, 0, time.UTC)
	a := NewRunID(t1)
	b := NewRunID(t1.Add(time.Second))
	c := NewRunID(t1.Add(48 * time.Hour))
	for _, id := range []string{a, b, c} {
		if !ValidRunID(id) {
			t.Errorf("%q is not valid", id)
		}
	}
	if a >= b || b >= c {
		t.Errorf("IDs do not sort by time: %s %s %s", a, b, c)
	}
	if got, _ := RunIDTime(a); !got.Equal(t1) {
		t.Errorf("RunIDTime = %v, want %v", got, t1)
	}
	if len(ShortID(a)) != ShortIDLen || ShortID("abc") != "abc" {
		t.Error("ShortID length")
	}
	// Two runs of one second can share a short ID; their names must differ.
	x, y := "0xv5x5jt00000000", "0xv5x5jt11000000"
	if ShortID(x) != ShortID(y) || NameID(x) == NameID(y) || len(NameID(x)) != NameIDLen || NameID("abc") != "abc" {
		t.Errorf("NameID = %q, %q", NameID(x), NameID(y))
	}
	if x, y := NewRunID(t1), NewRunID(t1); x == y {
		t.Error("two IDs in the same second are equal")
	}
	if ValidRunID("ABC") || ValidRunID(strings.Repeat("u", 16)) {
		t.Error("ValidRunID accepted a bad ID")
	}
}

func TestMatchRunID(t *testing.T) {
	ids := []string{"0abcdef000000001", "0abcdef000000002", "0abcxyz000000003"}
	if got, err := MatchRunID(ids, "0abcx"); err != nil || got != ids[2] {
		t.Errorf("got %q %v", got, err)
	}
	if got, err := MatchRunID(ids, "0ABCX"); err != nil || got != ids[2] {
		t.Errorf("upper case: got %q %v", got, err)
	}
	if _, err := MatchRunID(ids, "0abcdef"); !errors.Is(err, ErrAmbiguousRun) || !strings.Contains(err.Error(), ids[1]) {
		t.Errorf("ambiguous: %v", err)
	}
	if _, err := MatchRunID(ids, "zz"); !errors.Is(err, ErrNoRun) {
		t.Errorf("none: %v", err)
	}
	if _, err := MatchRunID(ids, ""); !errors.Is(err, ErrNoRun) {
		t.Errorf("empty: %v", err)
	}
	if got, err := MatchRunID([]string{"abc", "abcd"}, "abc"); err != nil || got != "abc" {
		t.Errorf("exact: %q %v", got, err)
	}
}

func TestUsage(t *testing.T) {
	u := Usage{InputTokens: 1, OutputTokens: 2, CacheReadTokens: 3, CacheWriteTokens: 4, CostUSD: 1}
	if u.Total() != 10 {
		t.Error("Total")
	}
	if v := u.Add(u); v.Total() != 20 || v.CostUSD != 2 {
		t.Error("Add")
	}
}
