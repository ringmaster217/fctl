package walk_test

import (
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/ringmaster217/fctl/pkg/blueprint"
	"github.com/ringmaster217/fctl/pkg/blueprint/walk"
	"github.com/ringmaster217/fctl/pkg/diag"
	"github.com/ringmaster217/fctl/pkg/events"
	"github.com/ringmaster217/fctl/pkg/spec"
	"github.com/ringmaster217/fctl/pkg/validate"
)

func load(t *testing.T, dir string) *blueprint.Graph {
	t.Helper()
	var c diag.Collector
	inv, err := spec.Discover(dir, &c)
	if err != nil {
		t.Fatal(err)
	}
	docs, err := spec.ParseAll(inv, &c)
	if err != nil {
		t.Fatal(err)
	}
	passed, err := validate.Schemas(docs, &c)
	if err != nil {
		t.Fatal(err)
	}
	f, err := spec.Assemble(inv, passed)
	if err != nil {
		t.Fatal(err)
	}
	bp, ok := f.Blueprint()
	if !ok {
		t.Fatalf("%s has no blueprint", dir)
	}
	return blueprint.New(bp)
}

func fixture(name string) string {
	return filepath.Join("..", "..", "..", "testdata", "factories", name)
}

func readme(t *testing.T) *blueprint.Graph {
	return load(t, fixture("spec-examples/readme-blueprint"))
}

// script says how the fake engine answers each decision. Lists are consumed
// in order; an exhausted list repeats its last value.
type script struct {
	routes  map[string][]string // stage, or "start:<scope>", -> targets
	opens   map[string][]bool   // gate -> whether its when holds
	answers map[string][]string // gate -> answers
	exits   map[string][]int    // stage or gate -> script exit codes
	changes map[string]bool     // stage -> changes code
	fail    map[string]int      // stage -> fail its nth attempt (1-based)
	pauseAt string              // gate to pause at (the driver stops)
}

func take[T any](m map[string][]T, k string, i map[string]int) (T, bool) {
	var zero T
	l := m[k]
	if len(l) == 0 {
		return zero, false
	}
	key := fmt.Sprintf("%T:%s", l, k)
	n := i[key]
	i[key]++
	if n >= len(l) {
		n = len(l) - 1
	}
	return l[n], true
}

// driver plays the engine: it performs each action as events and applies
// them, recording the action taken before each step.
type driver struct {
	t       *testing.T
	w       *walk.Walk
	sc      script
	seq     int64
	evs     []events.Event
	steps   []step // the action taken after len(evs) events
	used    map[string]int
	starts  map[string]int
	bundles int
}

type step struct {
	after  int
	action walk.Action
}

func newDriver(t *testing.T, w *walk.Walk, sc script) *driver {
	return &driver{t: t, w: w, sc: sc, used: map[string]int{}, starts: map[string]int{}}
}

func (d *driver) emit(typ events.Type, data events.Data) {
	d.seq++
	ev := events.Event{Type: typ, RunID: "r", Seq: d.seq, Data: data}
	d.evs = append(d.evs, ev)
	d.w.Apply(ev)
}

// run drives the walk until it finishes, pauses or 200 steps pass.
func (d *driver) run() {
	d.t.Helper()
	for range 200 {
		acts := d.w.Next()
		if len(acts) == 0 {
			return
		}
		for _, a := range acts {
			d.steps = append(d.steps, step{after: len(d.evs), action: a})
			if !d.do(a) {
				return
			}
		}
		if d.w.Status() == walk.Finished {
			return
		}
	}
	d.t.Fatal("the walk did not finish in 200 steps")
}

func (d *driver) do(a walk.Action) bool {
	ref := events.StageRef{Stage: a.Stage, Scope: a.Scope, Attempt: a.Attempt}
	switch a.Kind {
	case walk.ActStart:
		n := d.w.NextAttempt()
		ref.Attempt = n
		d.emit(events.StageStarted, events.StageStartedData{StageRef: ref, Visit: a.Visit, Worker: a.Worker, Kind: a.StageKind,
			From: a.From, Restarts: a.Restarts, Job: a.Job, Parent: a.Parent})
		if a.StageKind == events.KindScope {
			d.emit(events.ScopeEntered, events.ScopeData{Scope: strings.TrimPrefix(a.Scope+"/"+a.Stage, "/"), Stage: a.Stage, Attempt: n})
			return true
		}
		d.starts[a.Stage]++
		if k := d.sc.fail[a.Stage]; k != 0 && d.starts[a.Stage] == k {
			d.emit(events.StageFailed, events.StageFailedData{StageRef: ref, Reason: "agent-failed", Error: "boom"})
			d.emit(events.RunFinished, events.RunFinishedData{Status: "failed", Reason: "agent-failed"})
			return false
		}
		if a.StageKind == events.KindScript {
			code, _ := take(d.sc.exits, a.Stage, d.used)
			d.emit(events.ScriptFinished, events.ScriptData{StageRef: ref, ExitCode: code})
		}
		fin := events.StageFinishedData{StageRef: ref, Result: events.StageResult{Summary: fmt.Sprintf("%s visit %d", a.Stage, a.Visit)}, Source: "result.json",
			SessionID: "sess-" + a.Stage}
		if d.sc.changes[a.Stage] {
			d.bundles++
			fin.Changed, fin.Bundle, fin.Heads = true, fmt.Sprintf("%03d-%s.bundle", n, a.Stage), map[string]string{"app": fmt.Sprintf("head%d", d.bundles)}
		}
		d.emit(events.StageFinished, fin)
	case walk.ActSkip:
		ref.Attempt = d.w.NextAttempt()
		d.emit(events.StageSkipped, events.StageSkippedData{StageRef: ref, Note: "--skip"})
	case walk.ActDeliver:
		d.emit(events.DeliveryDone, events.DeliveryData{Mode: "draft-pr", Outcome: deliverOutcome(a), Stage: a.Stage, Attempt: a.Attempt})
	case walk.ActEvaluateGate:
		opens, _ := take(d.sc.opens, a.Gate, d.used)
		d.emit(events.GateEvaluated, events.GateData{StageRef: ref, Gate: a.Gate, Opens: opens, Reason: "because"})
	case walk.ActAskGate:
		d.emit(events.GateOpened, events.GateData{StageRef: ref, Gate: a.Gate, Prompt: "?"})
		if d.sc.pauseAt == a.Gate {
			d.emit(events.RunPaused, events.RunPausedData{StageRef: ref, Gate: a.Gate})
			return false
		}
		ans, _ := take(d.sc.answers, a.Gate, d.used)
		d.emit(events.GateAnswered, events.GateData{StageRef: ref, Gate: a.Gate, Answer: ans, Source: events.AnswerFlag})
	case walk.ActRunScript:
		code, _ := take(d.sc.exits, a.Gate, d.used)
		d.emit(events.ScriptFinished, events.ScriptData{StageRef: ref, Gate: a.Gate, ExitCode: code})
	case walk.ActRoute:
		target := a.Target
		if target == "" {
			key := a.Stage
			if key == "" {
				key = "start:" + a.Scope
			}
			var ok bool
			if target, ok = take(d.sc.routes, key, d.used); !ok {
				d.t.Fatalf("no scripted route for %s", key)
			}
		}
		var cands []string
		for _, e := range a.Edges {
			cands = append(cands, e.Target.Value())
		}
		d.emit(events.RouteDecided, events.RouteData{StageRef: ref, Candidates: cands, Target: target, ExitCode: a.ExitCode, Skipped: a.Skipped})
	case walk.ActExitScope:
		d.emit(events.ScopeExited, events.ScopeData{Scope: strings.TrimPrefix(a.Scope+"/"+a.Stage, "/"), Stage: a.Stage, Attempt: a.Attempt})
	case walk.ActFinish:
		d.emit(events.RunFinished, events.RunFinishedData{Status: "succeeded"})
	case walk.ActFail:
		d.emit(events.RunFinished, events.RunFinishedData{Status: "failed", Reason: a.Reason, Error: a.Error})
	}
	return true
}

func deliverOutcome(a walk.Action) string {
	if a.Final {
		return "reported"
	}
	return "opened"
}

// path returns the stages started or skipped, in order ("-" marks a skip).
func path(w *walk.Walk) string {
	var out []string
	for _, s := range w.Path() {
		name := s.Stage
		if s.Status == walk.StepSkipped {
			name = "-" + name
		}
		out = append(out, name)
	}
	return strings.Join(out, " ")
}

func newWalk(t *testing.T, g *blueprint.Graph, opts walk.Options) *walk.Walk {
	t.Helper()
	w, err := walk.New(g, opts)
	if err != nil {
		t.Fatal(err)
	}
	return w
}

func all(string) bool { return true }

func TestReadmeBranches(t *testing.T) {
	for _, tc := range []struct {
		name    string
		sc      script
		path    string
		answers string
		dels    string
	}{
		{
			name: "spec with a revise loop",
			sc: script{
				routes:  map[string][]string{"triage": {"spec"}, "spec": {"spec", "implement"}},
				opens:   map[string][]bool{"schema_signoff": {true}},
				answers: map[string][]string{"schema_signoff": {"revise: split the table", "approved"}},
				changes: map[string]bool{"spec": true, "implement": true},
			},
			path:    "triage spec spec implement handoff",
			answers: "revise: split the table|approved",
			dels:    "spec:2 spec:3 implement:4",
		},
		{
			name: "spec without the gate",
			sc: script{
				routes:  map[string][]string{"triage": {"spec"}, "spec": {"implement"}},
				opens:   map[string][]bool{"schema_signoff": {false}},
				changes: map[string]bool{"implement": true},
			},
			path: "triage spec implement handoff",
			dels: "implement:3",
		},
		{
			name: "straight to implement",
			sc:   script{routes: map[string][]string{"triage": {"implement"}}, changes: map[string]bool{"implement": true}},
			path: "triage implement handoff",
			dels: "implement:2",
		},
		{
			name: "a question answered at handoff",
			sc:   script{routes: map[string][]string{"triage": {"handoff"}}},
			path: "triage handoff",
			dels: "final:2",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := newWalk(t, readme(t), walk.Options{Delivers: all})
			d := newDriver(t, w, tc.sc)
			d.run()
			if got := path(w); got != tc.path {
				t.Errorf("path %q, want %q", got, tc.path)
			}
			if st, reason := w.Outcome(); st != "succeeded" {
				t.Errorf("outcome %s %s", st, reason)
			}
			var ans []string
			for _, a := range w.Answers() {
				ans = append(ans, a.Text)
			}
			if got := strings.Join(ans, "|"); got != tc.answers {
				t.Errorf("answers %q, want %q", got, tc.answers)
			}
			var dels []string
			for _, dl := range w.Deliveries() {
				if dl.Final {
					dels = append(dels, fmt.Sprintf("final:%d", dl.Attempt))
					continue
				}
				dels = append(dels, fmt.Sprintf("%s:%d", dl.Stage, dl.Attempt))
			}
			if got := strings.Join(dels, " "); got != tc.dels {
				t.Errorf("deliveries %q, want %q", got, tc.dels)
			}
			if w.Undelivered() {
				t.Error("undelivered changes at the end")
			}
			if s := w.Session(""); s != "sess-handoff" {
				t.Errorf("root session %q", s)
			}
		})
	}
}

func TestVisitLimit(t *testing.T) {
	w := newWalk(t, readme(t), walk.Options{VisitLimit: 3})
	d := newDriver(t, w, script{
		routes:  map[string][]string{"triage": {"spec"}, "spec": {"spec"}},
		opens:   map[string][]bool{"schema_signoff": {true}},
		answers: map[string][]string{"schema_signoff": {"revise"}},
	})
	d.run()
	if got := path(w); got != "triage spec spec spec" {
		t.Errorf("path %q", got)
	}
	st, reason := w.Outcome()
	if st != "failed" || reason != walk.ReasonVisitLimit {
		t.Errorf("outcome %s %s", st, reason)
	}
	last := d.steps[len(d.steps)-1].action
	if last.Kind != walk.ActFail || last.Stage != "spec" || !strings.Contains(last.Error, "visit 4, beyond the limit of 3") {
		t.Errorf("last action %+v", last)
	}
}

func TestDefaultVisitLimit(t *testing.T) {
	w := newWalk(t, readme(t), walk.Options{})
	if w.VisitLimit() != spec.MaxStageVisitsDefault {
		t.Errorf("limit %d", w.VisitLimit())
	}
}

func TestNestedScopes(t *testing.T) {
	g := load(t, fixture("valid/blueprint"))
	w := newWalk(t, g, walk.Options{})
	d := newDriver(t, w, script{
		routes: map[string][]string{
			"start:": {"triage"},
			"triage": {"triage", "build"},
			"review": {"code", "end"},
		},
		answers: map[string][]string{"scope_check": {"unclear", "ok"}},
		changes: map[string]bool{"code": true},
	})
	d.run()
	if got := path(w); got != "triage triage build code review inspect code review inspect handoff" {
		t.Errorf("path %q", got)
	}
	if st, _ := w.Outcome(); st != "succeeded" {
		t.Errorf("outcome %s", st)
	}
	// The scope exits are recorded in order: review twice, then build.
	var exits []string
	for _, ev := range d.evs {
		if ev.Type == events.ScopeExited {
			exits = append(exits, ev.Data.(events.ScopeData).Scope)
		}
	}
	if got := strings.Join(exits, " "); got != "build/review build/review build" {
		t.Errorf("scope exits %q", got)
	}
	// code runs inline in builder's scope session; build is the child that drives it.
	kinds := map[string]string{}
	for _, s := range w.Path() {
		kinds[s.Stage] = s.Kind
	}
	if kinds["code"] != events.KindInline || kinds["build"] != events.KindScope || kinds["inspect"] != events.KindInline || kinds["triage"] != events.KindInline {
		t.Errorf("kinds %v", kinds)
	}
	if w.Session("build") != "sess-code" || w.Session("build/review") != "sess-inspect" {
		t.Errorf("sessions %q %q", w.Session("build"), w.Session("build/review"))
	}
	if b := w.Bundle(); b == "" {
		t.Error("the code stage's bundle is not the latest")
	}
	r, ok := w.Latest("build")
	if !ok || r.Result.Summary != "inspect visit 2" {
		t.Errorf("build's result %+v (review reached end, and its result is inspect's)", r)
	}
}

func TestStartAt(t *testing.T) {
	g := load(t, fixture("valid/blueprint"))
	w := newWalk(t, g, walk.Options{StartAt: "inspect"})
	d := newDriver(t, w, script{routes: map[string][]string{"review": {"end"}}})
	d.run()
	if got := path(w); got != "build review inspect handoff" {
		t.Errorf("path %q", got)
	}
	// Entering build and review did not run their starts.
	for _, ev := range d.evs {
		if rd, ok := ev.Data.(events.RouteData); ok && rd.Stage == "" {
			t.Errorf("routed a start: %+v", rd)
		}
	}

	w = newWalk(t, readme(t), walk.Options{StartAt: "implement"})
	newDriver(t, w, script{}).run()
	if got := path(w); got != "implement handoff" {
		t.Errorf("readme path %q", got)
	}
}

func TestStageAlone(t *testing.T) {
	w := newWalk(t, readme(t), walk.Options{Stage: "spec", Delivers: all})
	d := newDriver(t, w, script{
		opens:   map[string][]bool{"schema_signoff": {true}},
		answers: map[string][]string{"schema_signoff": {"approved"}},
		changes: map[string]bool{"spec": true},
	})
	d.run()
	if got := path(w); got != "spec" {
		t.Errorf("path %q", got)
	}
	if len(w.Answers()) != 1 || len(w.Deliveries()) != 1 {
		t.Errorf("answers %v deliveries %v", w.Answers(), w.Deliveries())
	}
	if st, _ := w.Outcome(); st != "succeeded" {
		t.Errorf("outcome %s", st)
	}

	// A scope stage runs its inner walk.
	g := load(t, fixture("valid/blueprint"))
	w = newWalk(t, g, walk.Options{Stage: "build"})
	newDriver(t, w, script{routes: map[string][]string{"review": {"end"}}}).run()
	if got := path(w); got != "build code review inspect" {
		t.Errorf("scope path %q", got)
	}
}

func TestSkip(t *testing.T) {
	w := newWalk(t, readme(t), walk.Options{Skip: []string{"spec"}})
	d := newDriver(t, w, script{routes: map[string][]string{"triage": {"spec"}, "spec": {"implement"}}})
	d.run()
	if got := path(w); got != "triage -spec implement handoff" {
		t.Errorf("path %q", got)
	}
	var route events.RouteData
	for _, ev := range d.evs {
		if rd, ok := ev.Data.(events.RouteData); ok && rd.Stage == "spec" {
			route = rd
		}
	}
	if !route.Skipped || route.Target != "implement" {
		t.Errorf("route after the skipped stage %+v", route)
	}
	r, _ := w.Latest("spec")
	if !r.Skipped || r.Result.Summary != "" {
		t.Errorf("skipped result %+v", r)
	}
	// A skipped stage asks no gate.
	for _, s := range d.steps {
		if s.action.Gate != "" {
			t.Errorf("gate action for a skipped stage: %v", s.action)
		}
	}
	// A single to is taken after a skip.
	w = newWalk(t, readme(t), walk.Options{Skip: []string{"implement"}})
	newDriver(t, w, script{routes: map[string][]string{"triage": {"implement"}}}).run()
	if got := path(w); got != "triage -implement handoff" {
		t.Errorf("single-to path %q", got)
	}
}

func TestUsageErrors(t *testing.T) {
	g := readme(t)
	scripts := load(t, fixture("valid/scripts"))
	par := load(t, fixture("valid/parallel"))
	for _, tc := range []struct {
		g    *blueprint.Graph
		opts walk.Options
		want string
	}{
		{g, walk.Options{Skip: []string{"nope"}}, "--skip nope: no stage has that name (stages: triage, spec, implement, handoff)"},
		{g, walk.Options{StartAt: "nope"}, "--start-at nope: no stage"},
		{g, walk.Options{Stage: "nope"}, "--stage nope: no stage"},
		{g, walk.Options{Stage: "spec", StartAt: "spec"}, "cannot be used together"},
		{g, walk.Options{StartAt: "spec", Skip: []string{"spec"}}, "also the one the run starts at"},
		{scripts, walk.Options{Skip: []string{"lint"}}, "routes on its script's exit code"},
		{scripts, walk.Options{Skip: []string{"implement"}}, "routes on its script's exit code"},
		{par, walk.Options{Skip: []string{"lint"}}, "job of the parallel scope checks"},
		{par, walk.Options{StartAt: "fix"}, "job of the parallel scope checks"},
		{par, walk.Options{Stage: "scan"}, "inside a job of the parallel scope checks"},
	} {
		_, err := walk.New(tc.g, tc.opts)
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%+v: err %v, want %q", tc.opts, err, tc.want)
		}
	}
	if _, err := walk.New(blueprint.New(spec.Blueprint{Extends: spec.FieldOf("x", diag.Pos{}, diag.Pos{})}), walk.Options{}); err == nil {
		t.Error("walked an imported blueprint")
	}
}

func TestPauseAndAnswer(t *testing.T) {
	g := readme(t)
	w := newWalk(t, g, walk.Options{})
	d := newDriver(t, w, script{
		routes:  map[string][]string{"triage": {"spec"}, "spec": {"implement"}},
		opens:   map[string][]bool{"schema_signoff": {true}},
		pauseAt: "schema_signoff",
	})
	d.run()
	if w.Status() != walk.Paused {
		t.Fatalf("status %s", w.Status())
	}
	if og, ok := w.OpenGate(); !ok || og.Gate != "schema_signoff" || og.Stage != "spec" {
		t.Errorf("open gate %+v %v", og, ok)
	}
	// Replaying the log gives the same pause and the same question.
	w2 := newWalk(t, g, walk.Options{})
	for _, ev := range d.evs {
		w2.Apply(ev)
	}
	if next := w2.Next(); len(next) != 1 || next[0].Kind != walk.ActAskGate || next[0].Gate != "schema_signoff" {
		t.Fatalf("after replay %v", next)
	}
	// Resume with an answer.
	d2 := newDriver(t, w2, script{routes: map[string][]string{"spec": {"implement"}}, answers: map[string][]string{"schema_signoff": {"approved"}}})
	d2.seq = d.seq
	d2.emit(events.RunResumed, events.RunResumedData{From: "awaiting_gate"})
	d2.run()
	if got := path(w2); got != "triage spec implement handoff" {
		t.Errorf("path %q", got)
	}
	if a := w2.Answers(); len(a) != 1 || a[0].Text != "approved" {
		t.Errorf("answers %v", a)
	}
}

func TestRestartAfterFailure(t *testing.T) {
	g := readme(t)
	w := newWalk(t, g, walk.Options{})
	d := newDriver(t, w, script{routes: map[string][]string{"triage": {"implement"}}, fail: map[string]int{"implement": 1}})
	d.run()
	if st, _ := w.Outcome(); st != "failed" {
		t.Fatalf("outcome %s", st)
	}
	d.emit(events.RunResumed, events.RunResumedData{From: "failed", Reason: "agent-failed"})
	next := w.Next()
	if len(next) != 1 || next[0].Kind != walk.ActStart || next[0].Stage != "implement" || next[0].Restarts != 2 || next[0].Visit != 1 {
		t.Fatalf("after resume %+v", next)
	}
	d.run()
	if got := path(w); got != "triage implement implement handoff" {
		t.Errorf("path %q", got)
	}
	steps := w.Path()
	if steps[1].Status != walk.StepRestarted || w.Visits("implement") != 1 {
		t.Errorf("steps %+v visits %d", steps, w.Visits("implement"))
	}
}

// TestReplayEveryPrefix folds every prefix of a scripted run's event log
// into a fresh walk and checks that Next gives the action the live run took
// at that point, or, inside a stage, a restart of that stage.
func TestReplayEveryPrefix(t *testing.T) {
	t.Run("nested scopes", func(t *testing.T) {
		replayCheck(t, load(t, fixture("valid/blueprint")), script{
			routes: map[string][]string{
				"start:": {"triage"},
				"triage": {"build"},
				"review": {"code", "end"},
			},
			answers: map[string][]string{"scope_check": {"ok"}},
			changes: map[string]bool{"code": true},
		})
	})
	t.Run("readme with a gate", func(t *testing.T) {
		replayCheck(t, readme(t), script{
			routes:  map[string][]string{"triage": {"spec"}, "spec": {"spec", "implement"}},
			opens:   map[string][]bool{"schema_signoff": {true}},
			answers: map[string][]string{"schema_signoff": {"revise", "approved"}},
			changes: map[string]bool{"spec": true, "implement": true},
		})
	})
}

func replayCheck(t *testing.T, g *blueprint.Graph, sc script) {
	live := newWalk(t, g, walk.Options{Delivers: all})
	d := newDriver(t, live, sc)
	d.run()
	if st, _ := live.Outcome(); st != "succeeded" {
		t.Fatalf("live outcome %s", st)
	}
	took := map[int]walk.Action{}
	for _, s := range d.steps {
		if _, dup := took[s.after]; !dup {
			took[s.after] = s.action
		}
	}
	for i := 0; i <= len(d.evs); i++ {
		w := newWalk(t, g, walk.Options{Delivers: all})
		for _, ev := range d.evs[:i] {
			w.Apply(ev)
		}
		next := w.Next()
		if want, ok := took[i]; ok {
			if len(next) == 0 || !sameAction(next[0], want) {
				t.Errorf("after %d events: Next %v, live run took %v", i, next, want)
			}
			continue
		}
		if i == len(d.evs) {
			if len(next) != 0 {
				t.Errorf("after the whole log: Next %v", next)
			}
			continue
		}
		// An open gate is asked again, and a scope stage that started goes
		// on into its scope: the live run's next action follows the
		// informational event.
		if j := i; d.evs[i-1].Type == events.GateOpened || d.evs[i-1].Type == events.StageStarted && d.evs[i-1].Data.(events.StageStartedData).Kind == events.KindScope {
			for j < len(d.evs) && (d.evs[j].Type == events.ScopeEntered || d.evs[j].Type == events.GateOpened) {
				j++
			}
			want, ok := took[j]
			if d.evs[i-1].Type == events.GateOpened {
				want, ok = took[i-1], true
			}
			if !ok || len(next) == 0 || !sameAction(next[0], want) {
				t.Errorf("after %d events (%s): Next %v, want %v", i, d.evs[i-1].Type, next, want)
			}
			continue
		}
		// Inside a stage: the stage restarts with the same visit.
		started := lastStarted(d.evs[:i])
		if len(next) != 1 || next[0].Kind != walk.ActStart || next[0].Stage != started.Stage || next[0].Restarts != started.Attempt || next[0].Visit != started.Visit {
			t.Errorf("after %d events (%s): Next %v, want a restart of %s", i, d.evs[i-1].Type, next, started.Stage)
		}
	}
}

func lastStarted(evs []events.Event) events.StageStartedData {
	for i := len(evs) - 1; i >= 0; i-- {
		if d, ok := evs[i].Data.(events.StageStartedData); ok {
			return d
		}
	}
	return events.StageStartedData{}
}

func sameAction(a, b walk.Action) bool {
	key := func(a walk.Action) string {
		var edges []string
		for _, e := range a.Edges {
			edges = append(edges, e.Target.Value())
		}
		return fmt.Sprintf("%s|%s|%s|%d|%s|%s|%d|%d|%s|%v|%s|%v|%s|%v|%v", a.Kind, a.Stage, a.Scope, a.Attempt, a.StageKind, a.Worker, a.Visit, a.Restarts,
			a.From, a.Job, a.Gate, edges, a.Target, a.Final, a.Concurrent)
	}
	return key(a) == key(b)
}

func TestNextIsReadOnly(t *testing.T) {
	w := newWalk(t, readme(t), walk.Options{})
	a, b := w.Next(), w.Next()
	if len(a) != 1 || !sameAction(a[0], b[0]) || a[0].Kind != walk.ActStart || a[0].Stage != "triage" {
		t.Errorf("Next %v then %v", a, b)
	}
	if !slices.Equal([]string{a[0].StageKind}, []string{events.KindChild}) {
		t.Errorf("triage kind %s", a[0].StageKind)
	}
}

func TestParallel(t *testing.T) {
	g := load(t, fixture("valid/parallel"))
	w := newWalk(t, g, walk.Options{})
	d := newDriver(t, w, script{
		routes:  map[string][]string{"checks": {"survey"}},
		answers: map[string][]string{"approve": {"approved"}},
		changes: map[string]bool{"fix": true, "triage": true},
	})
	d.run()
	if st, _ := w.Outcome(); st != "succeeded" {
		t.Fatalf("outcome %s; path %s", st, path(w))
	}
	if got := path(w); got != "triage checks fix lint security probes scan load smoke audit survey docs tests" {
		t.Errorf("path %q", got)
	}
	concurrent := map[string]bool{}
	for _, s := range d.steps {
		a := s.action
		key := string(a.Kind) + " " + a.Stage
		if prev, ok := concurrent[key]; ok && prev != a.Concurrent {
			t.Errorf("%s is Concurrent %v and %v", key, prev, a.Concurrent)
		}
		concurrent[key] = a.Concurrent
	}
	for key, want := range map[string]bool{
		"start triage": false, "start checks": false, "start fix": true, "start lint": true, "start security": true, "start probes": true,
		"start scan": true, "start audit": true, "start load": true, "start smoke": true, "exit-scope probes": true, "exit-scope security": true,
		"exit-scope checks": false, "ask-gate checks": false, "route checks": false, "start survey": false, "start docs": true,
	} {
		if got, ok := concurrent[key]; !ok || got != want {
			t.Errorf("%s: Concurrent %v (seen %v), want %v", key, got, ok, want)
		}
	}
	r, ok := w.Latest("checks")
	if !ok || len(r.Jobs) != 4 || r.Jobs["security"].Result.Summary != "audit visit 1" || r.Jobs["fix"].Result.Summary != "fix visit 1" {
		t.Errorf("checks result %+v", r)
	}
	// fix is the scope's one writer, so its bundle is the run's latest.
	if !strings.Contains(w.Bundle(), "-fix.bundle") {
		t.Errorf("bundle %q", w.Bundle())
	}
}

func TestParallelStartsEveryJob(t *testing.T) {
	g := load(t, fixture("valid/parallel"))
	w := newWalk(t, g, walk.Options{})
	d := newDriver(t, w, script{changes: map[string]bool{}})
	for _, a := range w.Next() { // triage
		d.do(a)
	}
	for _, a := range w.Next() { // checks
		d.do(a)
	}
	var jobs []string
	for _, a := range w.Next() {
		if a.Kind != walk.ActStart || !a.Job || !a.Concurrent || a.Parent != 2 {
			t.Errorf("job action %+v", a)
		}
		jobs = append(jobs, a.Stage)
	}
	if got := strings.Join(jobs, " "); got != "fix lint security probes" {
		t.Errorf("jobs %q", got)
	}
	if p := w.Parallel(); len(p) != 1 || p[0].Stage != "checks" || p[0].Attempt != 2 {
		t.Errorf("Parallel %+v", p)
	}
}

// TestScoreEventsIgnored folds a log with M3 score events interleaved (and
// appended after the run finished) and gets the same state as without them,
// so a scored run resumes as before.
func TestScoreEventsIgnored(t *testing.T) {
	g := readme(t)
	live := newWalk(t, g, walk.Options{Delivers: all})
	d := newDriver(t, live, script{routes: map[string][]string{"triage": {"implement"}}, changes: map[string]bool{"implement": true}})
	d.run()
	score := []events.Event{
		{Type: events.ScoreStarted, Data: events.ScorePassData{Pass: 1, Trigger: "auto", Targets: 2}},
		{Type: events.ScoreRecorded, Data: events.ScoreData{Pass: 1, Scorer: "q", Target: "stages", Stage: "implement", Attempt: 2, Label: "approve", Score: 1, Passed: true}},
		{Type: events.ScoreSkipped, Data: events.ScoreData{Pass: 1, Scorer: "q", Target: "stages", Stage: "triage", Attempt: 1, Skip: "sampled out"}},
		{Type: events.ScoreFailed, Data: events.ScoreData{Pass: 1, Scorer: "t", Target: "task", Error: "no answer"}},
	}
	plain := newWalk(t, g, walk.Options{Delivers: all})
	mixed := newWalk(t, g, walk.Options{Delivers: all})
	for i, ev := range d.evs {
		plain.Apply(ev)
		mixed.Apply(ev)
		if i == len(d.evs)/2 {
			for _, s := range score {
				mixed.Apply(s)
			}
		}
	}
	for _, s := range score {
		mixed.Apply(s)
	}
	if path(plain) != path(mixed) || fmt.Sprint(plain.Next()) != fmt.Sprint(mixed.Next()) || fmt.Sprint(plain.Results()) != fmt.Sprint(mixed.Results()) {
		t.Errorf("score events changed the walk: %q vs %q", path(plain), path(mixed))
	}
	ps, pr := plain.Outcome()
	ms, mr := mixed.Outcome()
	if ps != ms || pr != mr {
		t.Errorf("outcome %s/%s vs %s/%s", ps, pr, ms, mr)
	}
}
