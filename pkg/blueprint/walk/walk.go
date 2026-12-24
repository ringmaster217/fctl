// Package walk is the blueprint state machine. It is a pure reducer: Apply
// folds one run event into the state and Next says what the engine must do
// next. It does no I/O and reads no clock, so replaying a run's event log
// rebuilds exactly the state the live run had, which is how a run resumes
// (plan.md, "Why not let the foreman agent drive").
//
// The engine owns the side effects. It asks Next, performs each action (runs
// a stage, asks the router or a person, delivers), publishes the events that
// action produced, Applies them, saves them, and asks again, until Next says
// the run is finished.
//
// Steps that need no decision are taken inside Apply: a single "to" is
// followed, and a scope whose stages are done waits only for the engine to
// record its exit.
package walk

import (
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/ringmaster217/fctl/pkg/blueprint"
	"github.com/ringmaster217/fctl/pkg/events"
	"github.com/ringmaster217/fctl/pkg/spec"
)

// Run failure reasons the walk decides (store.Run.Reason).
const (
	ReasonVisitLimit         = "visit-limit"
	ReasonExitCodeUnmatched  = "exit-code-unmatched"
	ReasonUnknownStage       = "unknown-stage"
	ReasonParallelJobFailed  = "parallel-job-failed"
	ReasonInvalidRouteTarget = "invalid-route"
	// ReasonSecretInDiff is the engine's: a delivery found a secret's value
	// in the changes to push. A stage.failed with it on a finished attempt
	// rewinds the walk, so the stage restarts from the code it started
	// from.
	ReasonSecretInDiff = "secret-in-diff"
)

// Options are a run's overrides and settings.
type Options struct {
	// VisitLimit is x-fctl.maxStageVisits; 0 means spec.MaxStageVisitsDefault.
	VisitLimit int
	// StartAt begins the walk at this stage (--start-at), entering its
	// enclosing scopes without running their starts.
	StartAt string
	// Stage runs this stage alone (--stage), with its gates (and, for a
	// scope stage, its inner walk), then finishes.
	Stage string
	// Skip lists stages recorded as skipped when the walk reaches them
	// (--skip).
	Skip []string
	// Delivers reports whether a stage's delivery mode delivers code, that
	// is, is not report. nil means no stage delivers.
	Delivers func(stage string) bool
}

// Kind is the kind of an Action.
type Kind string

// The actions.
const (
	// ActStart starts a stage: a leaf as an inline stage, a child run or a
	// script, or a nested scope stage, whose inner stages follow.
	ActStart Kind = "start"
	// ActSkip records a stage as skipped.
	ActSkip Kind = "skip"
	// ActDeliver delivers the code changed since the last delivery, after
	// Stage. Final is set for the run's closing delivery when no stage
	// delivered.
	ActDeliver Kind = "deliver"
	// ActEvaluateGate asks the router whether Gate's when holds.
	ActEvaluateGate Kind = "evaluate-gate"
	// ActAskGate asks a person to answer Gate.
	ActAskGate Kind = "ask-gate"
	// ActRunScript runs Gate's script (or the stage's, when Gate is "").
	ActRunScript Kind = "run-script"
	// ActRoute chooses among Edges. When Target is set the choice is
	// already made (an exit-code match) and only needs recording.
	ActRoute Kind = "route"
	// ActExitScope records that the nested scope of Stage reached end.
	ActExitScope Kind = "exit-scope"
	// ActFinish finishes the run as succeeded.
	ActFinish Kind = "finish"
	// ActFail finishes the run as failed with Reason.
	ActFail Kind = "fail"
)

// Action is one thing the engine must do next.
type Action struct {
	Kind    Kind
	Stage   string // the stage acted on; "" for a route out of a scope's start
	Scope   string // the scope path that lists Stage, or whose start is routed
	Attempt int    // the stage's attempt (deliver, gates, route, exit-scope); the scope stage's attempt for a start route

	// ActStart and ActSkip (Worker, From and FromHeads also for ActRunScript).
	StageKind string // events.KindInline, KindChild, KindScript or KindScope
	Worker    string
	Visit     int
	Restarts  int               // the attempt this start replaces; 0 for a new visit
	From      string            // the starting bundle artifact; "" for the bases
	FromHeads map[string]string // the HEADs in From, by repository directory
	Job       bool              // a direct child of a parallel scope
	Parent    int               // the parallel scope stage's attempt, for a job

	// Concurrent marks an action of a parallel job: a job's start, or any
	// action inside a job that is a nested scope. Such actions run alongside
	// the other jobs'; every other action runs alone.
	Concurrent bool

	// ActEvaluateGate, ActAskGate and ActRunScript.
	Gate string

	// ActRoute.
	Edges    []blueprint.Edge
	Skipped  bool // Stage was skipped
	Target   string
	ExitCode *int

	// ActDeliver.
	Final bool

	// ActFail.
	Reason string
	Error  string
}

func (a Action) String() string {
	var b strings.Builder
	b.WriteString(string(a.Kind))
	if a.Stage != "" {
		b.WriteString(" " + a.Stage)
	}
	if a.Gate != "" {
		b.WriteString(" gate " + a.Gate)
	}
	if a.Restarts != 0 {
		fmt.Fprintf(&b, " (restart of %d)", a.Restarts)
	}
	if a.Target != "" {
		b.WriteString(" -> " + a.Target)
	}
	if a.Reason != "" {
		b.WriteString(" (" + a.Reason + ")")
	}
	return b.String()
}

// Status is where a walk stands.
type Status string

// The walk statuses.
const (
	Running  Status = "running"
	Paused   Status = "paused" // at an open gate, waiting for an answer
	Finished Status = "finished"
)

// Result is a stage's latest outcome, as prompts and the router see it.
type Result struct {
	Stage   string
	Scope   string
	Attempt int
	Skipped bool
	Note    string // why the stage was skipped
	Result  events.StageResult
	Source  string
	Changed bool
	// Jobs holds a parallel scope's job results, by stage name.
	Jobs map[string]Result
	// Deliveries made after this stage.
	Deliveries []Delivery
	// Script is the stage's own script result, for a script stage.
	Script *Script
}

// Answer is one answer to a gate.
type Answer struct {
	Gate    string
	Stage   string
	Attempt int
	Text    string
	Source  string
}

// Script is a script's exit code and output tail.
type Script struct {
	Stage    string
	Gate     string // "" for a script stage
	Attempt  int
	ExitCode int
	Tail     string
	TimedOut bool
}

// Delivery is one delivery the run made.
type Delivery struct {
	Stage    string
	Attempt  int
	Mode     string
	Outcome  string
	PRs      []string
	Branches []string
	PatchDir string
	Final    bool
}

// Step is one entry of the path a run took.
type Step struct {
	Attempt int
	Stage   string
	Scope   string
	Kind    string // events.KindInline, ...; "skipped" for a skipped stage
	Status  string // running, finished, failed, restarted, skipped
	Job     bool
}

// Step statuses.
const (
	StepRunning   = "running"
	StepFinished  = "finished"
	StepFailed    = "failed"
	StepRestarted = "restarted"
	StepSkipped   = "skipped"
)

type posKind uint8

const (
	posStart   posKind = iota // at the scope's start
	posEnter                  // about to begin stage
	posRunning                // stage started, not finished
	posAfter                  // stage finished or skipped: delivery, gates, route
	posDone                   // the scope reached end
)

type frame struct {
	scope   *blueprint.Scope
	attempt int // the scope stage's attempt; 0 for the root
	pos     posKind
	stage   *spec.Stage
	n       int // the attempt at pos
	last    int // the attempt of the stage that reached end
	// jobs of a parallel scope (see parallel.go).
	par *parallel
}

// thread is a stack of scope frames walked in sequence: the run's main
// thread, or one parallel job that is a nested scope.
type thread struct {
	frames []*frame
	bundle string
	heads  map[string]string
}

func (t *thread) top() *frame { return t.frames[len(t.frames)-1] }

type gateState struct {
	evaluated, opens, opened, answered, scripted bool
	exitCode                                     int
}

type attempt struct {
	n         int
	stage     *spec.Stage
	scope     string
	kind      string
	visit     int
	job       bool
	parent    int
	finished  bool
	failed    bool
	skipped   bool
	restarted bool
	routed    bool
	target    string
	delivered bool
	gates     map[string]*gateState
	script    *Script // a script stage's result
	res       Result
	sessionID string
	th        *thread // the thread the stage runs in
	// fromBundle and fromHeads are the thread's code when the attempt
	// started, for a rewind.
	fromBundle string
	fromHeads  map[string]string
}

// Walk is the state of one run's walk through its blueprint.
type Walk struct {
	g     *blueprint.Graph
	opts  Options
	limit int
	skip  map[string]bool

	main      *thread
	status    Status
	outcome   string // RunFinished status
	reason    string
	attempts  int
	visits    map[string]int
	byN       map[int]*attempt
	latest    map[string]int // stage -> latest finished or skipped attempt
	answers   []Answer
	scripts   []Script
	sessions  map[string]string // scope path -> session ID
	delivered map[string]string // heads at the last delivery
	dels      []Delivery
	path      []Step
	openGate  *Answer // the gate waiting for an answer (Text empty)
	done      bool    // the walk reached the end (or --stage finished)
	final     bool    // the closing delivery was made
	// pending marks the scope stages --start-at or --stage enters on the
	// way down enterChain, the stages from the root's child to the target.
	pending    map[*spec.Stage]bool
	enterChain []*spec.Stage
}

// New returns the walk of g at its start. It reports a usage error when an
// override names no stage or asks for something the graph cannot do.
func New(g *blueprint.Graph, opts Options) (*Walk, error) {
	if g == nil || g.Root() == nil {
		return nil, fmt.Errorf("the factory has no blueprint to walk")
	}
	w := &Walk{g: g, opts: opts, limit: opts.VisitLimit, skip: map[string]bool{}, status: Running,
		visits: map[string]int{}, byN: map[int]*attempt{}, latest: map[string]int{}, sessions: map[string]string{},
		delivered: map[string]string{}, pending: map[*spec.Stage]bool{}}
	if w.limit <= 0 {
		w.limit = spec.MaxStageVisitsDefault
	}
	if opts.StartAt != "" && opts.Stage != "" {
		return nil, fmt.Errorf("--start-at and --stage cannot be used together")
	}
	for _, name := range opts.Skip {
		s, ok := g.StageByName(name)
		if !ok {
			return nil, fmt.Errorf("--skip %s: no stage has that name%s", name, w.stageList())
		}
		if g.RoutesOnExitCode(s) {
			return nil, fmt.Errorf("--skip %s: the stage routes on its script's exit code, so skipping it leaves no exit code to route on", name)
		}
		if name == opts.Stage || name == opts.StartAt {
			return nil, fmt.Errorf("--skip %s: the stage is also the one the run starts at", name)
		}
		if g.Parent(s).IsParallel() {
			return nil, fmt.Errorf("--skip %s: the stage is a job of the parallel scope %s, which always runs every job", name, g.Parent(s).Name())
		}
		w.skip[name] = true
	}
	w.main = &thread{frames: []*frame{{scope: g.Root(), pos: posStart}}}
	if target := opts.StartAt + opts.Stage; target != "" {
		flag := "--start-at"
		if opts.Stage != "" {
			flag = "--stage"
		}
		s, ok := g.StageByName(target)
		if !ok {
			return nil, fmt.Errorf("%s %s: no stage has that name%s", flag, target, w.stageList())
		}
		if g.Parent(s).IsParallel() {
			return nil, fmt.Errorf("%s %s: the stage is a job of the parallel scope %s; start at the scope stage instead", flag, target, g.Parent(s).Name())
		}
		// Enter each enclosing scope at the next stage on the way down.
		chain := []*spec.Stage{s}
		for sc := g.Parent(s); !sc.IsRoot(); sc = sc.Parent() {
			if sc.Parent().IsParallel() {
				return nil, fmt.Errorf("%s %s: the stage is inside a job of the parallel scope %s; start at the scope stage instead", flag, target, sc.Parent().Name())
			}
			chain = append(chain, sc.ScopeStage())
		}
		slices.Reverse(chain)
		root := w.main.top()
		root.pos, root.stage = posEnter, chain[0]
		for i := 1; i < len(chain); i++ {
			w.pending[chain[i-1]] = true
		}
		w.enterChain = chain
	}
	w.settle()
	return w, nil
}

func (w *Walk) stageList() string {
	var names []string
	for _, s := range w.g.Stages() {
		names = append(names, s.Name)
	}
	if len(names) == 0 {
		return ""
	}
	return " (stages: " + strings.Join(names, ", ") + ")"
}

// Status returns where the walk stands.
func (w *Walk) Status() Status { return w.status }

// Outcome returns the run's final status and reason once Finished.
func (w *Walk) Outcome() (status, reason string) { return w.outcome, w.reason }

// NextAttempt returns the number the next stage start gets.
func (w *Walk) NextAttempt() int { return w.attempts + 1 }

// VisitLimit returns the effective maxStageVisits.
func (w *Walk) VisitLimit() int { return w.limit }

// Visits returns how many times stage has started.
func (w *Walk) Visits(stage string) int { return w.visits[stage] }

// Bundle returns the artifact holding the latest code of the main thread;
// "" when no stage changed code.
func (w *Walk) Bundle() string { return w.main.bundle }

// Heads returns the latest HEAD of each changed repository, by directory.
func (w *Walk) Heads() map[string]string { return maps.Clone(w.main.heads) }

// Session returns the session of the scope at path; "" when its worker has
// no session yet.
func (w *Walk) Session(scope string) string { return w.sessions[scope] }

// Answers returns every gate answer, in order.
func (w *Walk) Answers() []Answer { return slices.Clone(w.answers) }

// AnswersSince returns the answers given after attempt n.
func (w *Walk) AnswersSince(n int) []Answer {
	var out []Answer
	for _, a := range w.answers {
		if a.Attempt >= n {
			out = append(out, a)
		}
	}
	return out
}

// Scripts returns every script result, in order.
func (w *Walk) Scripts() []Script { return slices.Clone(w.scripts) }

// Deliveries returns every delivery, in order.
func (w *Walk) Deliveries() []Delivery { return slices.Clone(w.dels) }

// Undelivered reports whether code changed since the last delivery.
func (w *Walk) Undelivered() bool {
	return len(w.main.heads) > 0 && !maps.Equal(w.main.heads, w.delivered)
}

// Path returns every stage attempt, in order.
func (w *Walk) Path() []Step { return slices.Clone(w.path) }

// OpenGate returns the gate waiting for an answer.
func (w *Walk) OpenGate() (Answer, bool) {
	if w.openGate == nil {
		return Answer{}, false
	}
	return *w.openGate, true
}

// Latest returns stage's latest result.
func (w *Walk) Latest(stage string) (Result, bool) {
	n, ok := w.latest[stage]
	if !ok {
		return Result{}, false
	}
	return w.result(w.byN[n]), true
}

// Previous returns stage's result before attempt n (for a revisit).
func (w *Walk) Previous(stage string, n int) (Result, bool) {
	best := 0
	for m, at := range w.byN {
		if m < n && m > best && at.stage.Name == stage && (at.finished || at.skipped) {
			best = m
		}
	}
	if best == 0 {
		return Result{}, false
	}
	return w.result(w.byN[best]), true
}

// Results returns the latest result of every stage that finished or was
// skipped, in the order they last happened.
func (w *Walk) Results() []Result {
	ns := slices.Sorted(maps.Values(w.latest))
	out := make([]Result, 0, len(ns))
	for _, n := range ns {
		out = append(out, w.result(w.byN[n]))
	}
	return out
}

func (w *Walk) result(at *attempt) Result {
	r := at.res
	r.Deliveries = nil
	for _, d := range w.dels {
		if d.Attempt == at.n && !d.Final {
			r.Deliveries = append(r.Deliveries, d)
		}
	}
	return r
}

// Parallel returns the parallel scope stages that are running, innermost
// first.
func (w *Walk) Parallel() []Step {
	var out []Step
	for _, t := range w.threads() {
		for _, f := range t.frames {
			if at := w.byN[f.attempt]; f.par != nil && at != nil {
				out = append(out, Step{Attempt: at.n, Stage: at.stage.Name, Scope: at.scope, Kind: at.kind, Job: at.job})
			}
		}
	}
	slices.Reverse(out)
	return out
}

// Attempt returns what the walk knows of attempt n: its stage, scope and
// kind.
func (w *Walk) Attempt(n int) (stage, scope, kind string, ok bool) {
	at := w.byN[n]
	if at == nil {
		return "", "", "", false
	}
	return at.stage.Name, at.scope, at.kind, true
}

// Next returns what the engine must do next: one action, or one per
// runnable job of a parallel scope. It returns nil once the walk is
// Finished.
func (w *Walk) Next() []Action {
	if w.status == Finished {
		return nil
	}
	if w.done {
		if len(w.dels) == 0 && !w.final {
			a := Action{Kind: ActDeliver, Final: true}
			if n := w.lastFinished(); n != 0 {
				at := w.byN[n]
				a.Stage, a.Scope, a.Attempt = at.stage.Name, at.scope, n
			}
			return []Action{a}
		}
		return []Action{{Kind: ActFinish}}
	}
	return w.nextIn(w.main)
}

func (w *Walk) lastFinished() int {
	best := 0
	for n, at := range w.byN {
		if n > best && at.finished && !at.job {
			best = n
		}
	}
	return best
}

func (w *Walk) nextIn(t *thread) []Action {
	f := t.top()
	switch f.pos {
	case posStart:
		return []Action{{Kind: ActRoute, Scope: f.scope.Path(), Attempt: f.attempt, Edges: f.scope.StartEdges()}}
	case posEnter:
		return []Action{w.enter(t, f, f.stage)}
	case posRunning:
		if f.par != nil {
			return w.nextParallel(t, f)
		}
		at := w.byN[f.n]
		return []Action{w.startAction(t, f.stage, at.visit, f.n)}
	case posAfter:
		return []Action{w.after(t, f)}
	case posDone:
		return []Action{{Kind: ActExitScope, Stage: f.scope.Name(), Scope: f.scope.Parent().Path(), Attempt: f.attempt}}
	}
	return nil
}

// enter is the action that begins stage s in frame f.
func (w *Walk) enter(t *thread, f *frame, s *spec.Stage) Action {
	if w.skip[s.Name] {
		return Action{Kind: ActSkip, Stage: s.Name, Scope: f.scope.Path(), StageKind: w.kindOf(s), Worker: w.worker(s)}
	}
	if w.visits[s.Name] >= w.limit {
		return Action{Kind: ActFail, Stage: s.Name, Scope: f.scope.Path(), Reason: ReasonVisitLimit,
			Error: fmt.Sprintf("stage %s would start for visit %d, beyond the limit of %d (x-fctl.maxStageVisits)", s.Name, w.visits[s.Name]+1, w.limit)}
	}
	return w.startAction(t, s, w.visits[s.Name]+1, 0)
}

func (w *Walk) startAction(t *thread, s *spec.Stage, visit, restarts int) Action {
	return Action{Kind: ActStart, Stage: s.Name, Scope: w.g.Parent(s).Path(), StageKind: w.kindOf(s), Worker: w.worker(s),
		Visit: visit, Restarts: restarts, From: t.bundle, FromHeads: maps.Clone(t.heads)}
}

func (w *Walk) worker(s *spec.Stage) string {
	name, _ := w.g.Worker(s)
	return name
}

func (w *Walk) kindOf(s *spec.Stage) string {
	switch {
	case s.Kind == spec.StageScope:
		return events.KindScope
	case w.g.IsScript(s):
		return events.KindScript
	case w.g.IsInline(s):
		return events.KindInline
	}
	return events.KindChild
}

// after is the action for a finished or skipped stage: deliver, gates, then
// route.
func (w *Walk) after(t *thread, f *frame) Action {
	at := w.byN[f.n]
	ref := Action{Stage: at.stage.Name, Scope: at.scope, Attempt: at.n}
	if !w.deliveryDone(t, at) {
		ref.Kind = ActDeliver
		return ref
	}
	if g, kind := w.pendingGate(at); g != "" {
		ref.Kind, ref.Gate = kind, g
		if kind == ActRunScript {
			// A script gate runs on the code as the stage left it, with the
			// stage's worker (a scope stage's is the scope's).
			ref.Worker, ref.From, ref.FromHeads = w.worker(at.stage), t.bundle, maps.Clone(t.heads)
		}
		return ref
	}
	return w.route(at)
}

func (w *Walk) route(at *attempt) Action {
	a := Action{Kind: ActRoute, Stage: at.stage.Name, Scope: at.scope, Attempt: at.n, Edges: w.g.Edges(at.stage), Skipped: at.skipped}
	if code, ok := w.exitCode(at); ok {
		c := code
		a.ExitCode = &c
		for _, e := range a.Edges {
			if e.ExitCodes.Value().Match(code) {
				a.Target = e.Target.Value()
				return a
			}
		}
		return Action{Kind: ActFail, Stage: at.stage.Name, Scope: at.scope, Attempt: at.n, Reason: ReasonExitCodeUnmatched, ExitCode: &c,
			Error: fmt.Sprintf("stage %s's script exited %d, and none of its edges' x-fctl.exitCode matches it", at.stage.Name, code)}
	}
	return a
}

// exitCode returns the script exit code the stage's edges route on.
func (w *Walk) exitCode(at *attempt) (int, bool) {
	edges := w.g.Edges(at.stage)
	if !w.g.RoutesOnExitCode(at.stage) || len(edges) == 0 || !edges[0].Conditional {
		return 0, false
	}
	if at.script != nil {
		return at.script.ExitCode, true
	}
	for _, name := range w.g.ScriptGates(at.stage) {
		if gs := at.gates[name]; gs != nil && gs.scripted {
			return gs.exitCode, true
		}
	}
	return 0, false
}

func (w *Walk) deliveryDone(t *thread, at *attempt) bool {
	if at.skipped || at.job || t != w.main || at.delivered || w.opts.Delivers == nil || !w.opts.Delivers(at.stage.Name) {
		return true
	}
	return !w.Undelivered()
}

// pendingGate returns the first gate of at that still needs an action.
func (w *Walk) pendingGate(at *attempt) (string, Kind) {
	if at.skipped {
		return "", ""
	}
	for _, e := range w.g.Gates(at.stage) {
		gs := at.gates[e.Key]
		if gs == nil {
			gs = &gateState{}
		}
		if _, ok := w.g.GateScript(e.Value); ok {
			if !gs.scripted {
				return e.Key, ActRunScript
			}
			continue
		}
		if e.Value.When.IsSet() {
			if !gs.evaluated {
				return e.Key, ActEvaluateGate
			}
			if !gs.opens {
				continue
			}
		}
		if !gs.answered {
			return e.Key, ActAskGate
		}
	}
	return "", ""
}

// settle takes every step that needs no action, in every thread.
func (w *Walk) settle() {
	for _, t := range w.threads() {
		w.settleThread(t)
	}
}

// threads returns the main thread and every running job thread, outermost
// first.
func (w *Walk) threads() []*thread {
	out := []*thread{w.main}
	for i := 0; i < len(out); i++ {
		for _, f := range out[i].frames {
			if f.par == nil {
				continue
			}
			for _, j := range f.par.jobs {
				if j.th != nil {
					out = append(out, j.th)
				}
			}
		}
	}
	return out
}

// threadFor returns the thread whose current scope is the scope at path.
func (w *Walk) threadFor(path string) *thread {
	for _, t := range w.threads() {
		if f := t.top(); f.par == nil && f.scope.Path() == path {
			return t
		}
	}
	return w.main
}

func (w *Walk) settleThread(t *thread) {
	for range 1000 { // bounded: each pass either moves or stops
		f := t.top()
		switch f.pos {
		case posStart:
			edges := f.scope.StartEdges()
			if len(edges) != 1 || edges[0].Conditional {
				return
			}
			w.goTo(f, edges[0].Target.Value())
		case posAfter:
			at := w.byN[f.n]
			if !w.deliveryDone(t, at) || func() bool { g, _ := w.pendingGate(at); return g != "" }() {
				return
			}
			if t == w.main && w.opts.Stage == at.stage.Name {
				w.done = true
				return
			}
			edges := w.g.Edges(at.stage)
			switch {
			case at.routed:
				w.goTo(f, at.target)
			case len(edges) == 1 && !edges[0].Conditional:
				w.goTo(f, edges[0].Target.Value())
			default:
				return
			}
			f.last = at.n
		case posDone:
			if len(t.frames) == 1 && t == w.main {
				w.done = true
			}
			return
		default:
			return
		}
	}
}

func (w *Walk) goTo(f *frame, target string) {
	if target == blueprint.End {
		f.pos, f.stage = posDone, nil
		return
	}
	s, ok := f.scope.Child(target)
	if !ok {
		// A target that is not a sibling: the factory changed under a
		// resumed run. Stop at the edge; Next fails the run.
		f.pos, f.stage = posEnter, &spec.Stage{Name: target}
		return
	}
	f.pos, f.stage = posEnter, s
}

// Apply folds ev into the walk. Events the walk does not model (phases,
// harness output, usage) are ignored.
func (w *Walk) Apply(ev events.Event) {
	switch d := ev.Data.(type) {
	case events.StageStartedData:
		w.applyStarted(d)
	case events.StageFinishedData:
		w.applyFinished(d)
	case events.StageFailedData:
		if at := w.byN[d.Attempt]; at != nil {
			if d.Reason == ReasonSecretInDiff {
				w.rewind(at)
			}
			at.failed = true
			w.setStep(d.Attempt, StepFailed)
			if at.job {
				w.jobFailed(at)
			}
		}
	case events.StageSkippedData:
		w.applySkipped(d)
	case events.ScopeData:
		if ev.Type == events.ScopeExited {
			w.applyScopeExited(d)
		}
	case events.RouteData:
		w.applyRoute(d)
	case events.GateData:
		w.applyGate(ev.Type, d)
	case events.ScriptData:
		w.applyScript(d)
	case events.DeliveryData:
		w.applyDelivery(d)
	case events.RunPausedData:
		w.status = Paused
	case events.RunResumedData:
		w.status, w.outcome, w.reason = Running, "", ""
	case events.RunFinishedData:
		w.status, w.outcome, w.reason = Finished, d.Status, d.Reason
	}
	w.settle()
}

func (w *Walk) gate(at *attempt, name string) *gateState {
	if at.gates == nil {
		at.gates = map[string]*gateState{}
	}
	gs := at.gates[name]
	if gs == nil {
		gs = &gateState{}
		at.gates[name] = gs
	}
	return gs
}

func (w *Walk) applyStarted(d events.StageStartedData) {
	s, ok := w.g.StageByName(d.Stage)
	if !ok {
		return
	}
	at := &attempt{n: d.Attempt, stage: s, scope: d.Scope, kind: d.Kind, visit: d.Visit, job: d.Job, parent: d.Parent}
	w.byN[d.Attempt] = at
	w.attempts = max(w.attempts, d.Attempt)
	w.visits[d.Stage] = max(w.visits[d.Stage], d.Visit)
	if old := w.byN[d.Restarts]; d.Restarts != 0 && old != nil {
		old.restarted = true
		w.setStep(d.Restarts, StepRestarted)
	}
	w.path = append(w.path, Step{Attempt: d.Attempt, Stage: d.Stage, Scope: d.Scope, Kind: d.Kind, Status: StepRunning, Job: d.Job})
	if d.Job {
		w.jobStarted(at)
		return
	}
	t := w.threadFor(d.Scope)
	at.th = t
	at.fromBundle, at.fromHeads = t.bundle, maps.Clone(t.heads)
	f := t.top()
	f.pos, f.stage, f.n = posRunning, s, d.Attempt
	if d.Kind == events.KindScope {
		if nf := w.scopeFrame(t, s, d.Attempt); nf != nil {
			t.frames = append(t.frames, nf)
		}
	}
}

// scopeFrame returns the frame that walks the nested scope of s, started as
// attempt n in thread t.
func (w *Walk) scopeFrame(t *thread, s *spec.Stage, n int) *frame {
	in := w.g.NestedScope(s)
	if in == nil {
		return nil
	}
	nf := &frame{scope: in, attempt: n, pos: posStart}
	if in.IsParallel() {
		nf.pos, nf.par = posRunning, newParallel(t, in)
	}
	if w.pending[s] {
		// --start-at or --stage: enter at the next stage on the way down.
		delete(w.pending, s)
		for i, c := range w.enterChain {
			if c == s && i+1 < len(w.enterChain) {
				nf.pos, nf.stage = posEnter, w.enterChain[i+1]
			}
		}
	}
	return nf
}

func (w *Walk) applyFinished(d events.StageFinishedData) {
	at := w.byN[d.Attempt]
	if at == nil {
		return
	}
	at.finished, at.failed = true, false
	at.sessionID = d.SessionID
	at.res = Result{Stage: d.Stage, Scope: d.Scope, Attempt: d.Attempt, Result: d.Result, Source: d.Source, Changed: d.Changed, Script: at.script}
	w.setStep(d.Attempt, StepFinished)
	if at.kind == events.KindInline && d.SessionID != "" {
		w.sessions[at.scope] = d.SessionID
	}
	if at.job {
		w.jobFinished(at, d)
		return
	}
	w.latest[d.Stage] = d.Attempt
	t := at.th
	if d.Bundle != "" && !d.Discarded {
		t.bundle, t.heads = d.Bundle, maps.Clone(d.Heads)
	}
	if f := t.top(); f.n == d.Attempt {
		f.pos = posAfter
	}
}

// rewind undoes a finished attempt whose delivery was blocked: its thread
// goes back to the code the attempt started from and the stage runs
// again, as a restart of the attempt.
func (w *Walk) rewind(at *attempt) {
	t := at.th
	if !at.finished || at.job || t == nil {
		return
	}
	f := t.top()
	if f.n != at.n || f.pos != posAfter {
		return
	}
	at.finished = false
	f.pos = posRunning
	t.bundle, t.heads = at.fromBundle, maps.Clone(at.fromHeads)
}

func (w *Walk) applySkipped(d events.StageSkippedData) {
	s, ok := w.g.StageByName(d.Stage)
	if !ok {
		return
	}
	at := &attempt{n: d.Attempt, stage: s, scope: d.Scope, kind: StepSkipped, skipped: true, th: w.main}
	at.visit = w.visits[d.Stage] + 1
	w.byN[d.Attempt] = at
	w.attempts = max(w.attempts, d.Attempt)
	w.visits[d.Stage] = at.visit
	at.res = Result{Stage: d.Stage, Scope: d.Scope, Attempt: d.Attempt, Skipped: true, Note: d.Note, Source: "skipped"}
	w.latest[d.Stage] = d.Attempt
	w.path = append(w.path, Step{Attempt: d.Attempt, Stage: d.Stage, Scope: d.Scope, Kind: StepSkipped, Status: StepSkipped})
	at.th = w.threadFor(d.Scope)
	f := at.th.top()
	f.pos, f.stage, f.n = posAfter, s, d.Attempt
}

func (w *Walk) applyScopeExited(d events.ScopeData) {
	at := w.byN[d.Attempt]
	if at == nil {
		return
	}
	var t *thread
	for _, c := range w.threads() {
		if f := c.top(); f.attempt == d.Attempt && f.scope.ScopeStage() == at.stage {
			t = c
		}
	}
	if t == nil {
		return
	}
	f := t.top()
	if len(t.frames) == 1 {
		// A parallel job that is a nested scope reached end.
		if t != w.main {
			w.jobScopeDone(at, t, f)
		}
		return
	}
	t.frames = t.frames[:len(t.frames)-1]
	at.finished = true
	at.res = Result{Stage: at.stage.Name, Scope: at.scope, Attempt: at.n, Source: "scope"}
	if f.par != nil {
		at.res.Jobs = f.par.results()
		at.res.Result.Summary = jobsSummary(at.res.Jobs)
		if b, heads := f.par.writerBundle(w.g); b != "" {
			t.bundle, t.heads = b, heads
		}
	} else if last := w.byN[f.last]; last != nil {
		at.res.Result, at.res.Changed = last.res.Result, last.res.Changed
	}
	w.latest[at.stage.Name] = at.n
	w.setStep(at.n, StepFinished)
	p := t.top()
	p.pos, p.stage, p.n = posAfter, at.stage, at.n
}

func (w *Walk) applyRoute(d events.RouteData) {
	if d.Stage == "" {
		// Out of a scope's start.
		f := w.threadFor(d.Scope).top()
		if f.pos == posStart && f.scope.Path() == d.Scope {
			w.goTo(f, d.Target)
		}
		return
	}
	at := w.byN[d.Attempt]
	if at == nil {
		return
	}
	at.routed, at.target = true, d.Target
}

func (w *Walk) applyGate(t events.Type, d events.GateData) {
	at := w.byN[d.Attempt]
	if at == nil {
		return
	}
	gs := w.gate(at, d.Gate)
	switch t {
	case events.GateEvaluated:
		gs.evaluated, gs.opens = true, d.Opens
	case events.GateOpened:
		gs.opened = true
		w.openGate = &Answer{Gate: d.Gate, Stage: d.Stage, Attempt: d.Attempt}
	case events.GateAnswered:
		gs.answered = true
		w.answers = append(w.answers, Answer{Gate: d.Gate, Stage: d.Stage, Attempt: d.Attempt, Text: d.Answer, Source: d.Source})
		w.openGate = nil
	}
}

func (w *Walk) applyScript(d events.ScriptData) {
	at := w.byN[d.Attempt]
	if at == nil {
		return
	}
	sc := Script{Stage: d.Stage, Gate: d.Gate, Attempt: d.Attempt, ExitCode: d.ExitCode, Tail: d.Tail, TimedOut: d.TimedOut}
	w.scripts = append(w.scripts, sc)
	if d.Gate == "" {
		at.script = &sc
		return
	}
	gs := w.gate(at, d.Gate)
	gs.scripted, gs.exitCode = true, d.ExitCode
}

// Delivery outcomes that count as delivered (deliver.Outcome*).
var deliveredOutcomes = []string{"opened", "pushed", "exported"}

func (w *Walk) applyDelivery(d events.DeliveryData) {
	del := Delivery{Stage: d.Stage, Attempt: d.Attempt, Mode: d.Mode, Outcome: d.Outcome, PRs: d.PRs, Branches: d.Branches, PatchDir: d.PatchDir, Final: w.done}
	if d.Outcome == "failed" || d.Outcome == "blocked" {
		return
	}
	w.dels = append(w.dels, del)
	if w.done {
		w.final = true
	}
	if slices.Contains(deliveredOutcomes, d.Outcome) || d.Outcome == "skipped: no changes" {
		w.delivered = maps.Clone(w.main.heads)
	}
	if at := w.byN[d.Attempt]; at != nil && !w.done {
		at.delivered = true
	}
}

func (w *Walk) setStep(n int, status string) {
	for i := len(w.path) - 1; i >= 0; i-- {
		if w.path[i].Attempt == n {
			w.path[i].Status = status
			return
		}
	}
}
