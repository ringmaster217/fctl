// Package engine runs tasks. A run walks the factory's blueprint stage by
// stage (pkg/blueprint/walk decides each step); a foreman-only factory or a
// --worker run is a one-stage blueprint, start → worker → end, walked the
// same way. Each stage attempt clones a fresh workspace (from GitHub for the
// first stage, from the latest git bundle after that), runs setup and the
// agent, commits and bundles.
//
// The engine is built from interfaces only (sandbox backend, harness
// registry, store, secrets, forge, event bus) and never writes to the
// terminal; everything it does is published as events and saved in the
// store before the next step starts, so a run can be resumed by replaying
// its log.
package engine

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"sync"
	"time"

	"github.com/ringmaster217/fctl/pkg/auth"
	"github.com/ringmaster217/fctl/pkg/blueprint/walk"
	"github.com/ringmaster217/fctl/pkg/deliver"
	"github.com/ringmaster217/fctl/pkg/events"
	"github.com/ringmaster217/fctl/pkg/fault"
	"github.com/ringmaster217/fctl/pkg/forge"
	"github.com/ringmaster217/fctl/pkg/harness"
	"github.com/ringmaster217/fctl/pkg/llm"
	"github.com/ringmaster217/fctl/pkg/router"
	"github.com/ringmaster217/fctl/pkg/sandbox"
	"github.com/ringmaster217/fctl/pkg/score"
	"github.com/ringmaster217/fctl/pkg/secrets"
	"github.com/ringmaster217/fctl/pkg/spec"
	"github.com/ringmaster217/fctl/pkg/store"
	"github.com/ringmaster217/fctl/pkg/validate"
	"github.com/ringmaster217/fctl/pkg/workspace"
)

// DefaultTimeout caps a run when TaskRequest.Timeout is zero.
const DefaultTimeout = 2 * time.Hour

// sweepTimeout bounds cleanup, which runs even after cancellation.
const sweepTimeout = 2 * time.Minute

// Run failure reasons (store.Run.Reason).
const (
	ReasonSetup     = "setup-failed"
	ReasonClone     = "clone-failed"
	ReasonSandbox   = "sandbox-failed"
	ReasonAuth      = "auth"
	ReasonRateLimit = "rate-limited"
	ReasonTimeout   = "timeout"
	ReasonAgent     = "agent-failed"
	ReasonCommit    = "commit-failed"
	ReasonDelivery  = "delivery-failed"
	// ReasonSecretInDiff: the changes to push held a secret's value
	// (docs/run.md#secrets-in-a-diff). The run can be resumed: the stage
	// restarts from the code it started from, told what to leave out.
	ReasonSecretInDiff = walk.ReasonSecretInDiff
	ReasonCancelled    = "cancelled"
)

// Engine runs tasks.
type Engine struct {
	Backend   sandbox.Backend
	Harnesses *harness.Registry
	Store     store.Store
	Secrets   secrets.Provider
	Bus       *events.Bus

	// Forge is the GitHub API with GitHubToken; nil when there is no token.
	Forge       forge.Forge
	GitHubToken string

	// Model starts the model-call backend for preflight. Its container is
	// swept with the run.
	Model func(ctx context.Context, req ModelRequest) (llm.Completer, error)
	// EgressImage returns the egress proxy image preflight pulls when a run
	// has a network policy; nil means pkg/sandbox/egress.Image.
	EgressImage func() (string, error)

	// Identity returns the commit identity; nil means workspace.HostIdentity.
	Identity func(ctx context.Context) (workspace.Identity, error)
	// Getenv reads the host environment (harness.auth source environment);
	// nil means os.Getenv.
	Getenv func(string) string
	// Now is the clock; nil means time.Now.
	Now func() time.Time
	// HelperImage overrides workspace.HelperImage (tests).
	HelperImage string
	// RepoURL overrides the clone URL of a repository (tests); nil means
	// GitHub over HTTPS.
	RepoURL func(owner, name string) string

	// Gates asks a person to answer an open gate; nil means nobody can, so
	// a run pauses at its first open gate.
	Gates GateResponder
	// Signal stops a live run's fctl process for Cancel; nil sends it
	// os.Interrupt.
	Signal func(pid int) error
	// Router builds a blueprint run's router on the utility container's
	// model calls; nil means router.New.
	Router func(c llm.Completer, cfg router.Config) router.Router
	// Judge builds the judge of a run's automatic scoring pass from the
	// run's utility container and the sandboxed-judge runner; nil means
	// classification calls on the container and sandboxed judges through
	// agents. Tests replace it.
	Judge func(c llm.Completer, agents score.AgentRunner) score.Judge
}

// ModelRequest starts a run's utility container: on runID's runner image,
// signed in with Token, and under Egress (platform hosts only when the run
// has a network policy; nil otherwise).
type ModelRequest struct {
	// Harness is the harness type whose model is called.
	Harness string
	RunID   string
	Runner  workspace.Runner
	Token   string
	Egress  *sandbox.Egress
}

// TaskRequest is one fctl run.
type TaskRequest struct {
	FactoryDir  string
	Task        string
	TaskSource  string // "argument", "file <path>" or "stdin"
	Worker      string // --worker; "" means the foreman
	Deliver     string // --deliver
	PR          string // --pr
	OutDir      string // --out, for local
	Timeout     time.Duration
	KeepSandbox bool
	// Stage runs one blueprint stage alone (--stage); StartAt starts the
	// walk at a stage (--start-at); Skip lists stages to record as skipped
	// when the walk reaches them (--skip).
	Stage   string
	StartAt string
	Skip    []string
	// RunID, when set, is used instead of a new ID (tests).
	RunID string
	// Overrides are a benchmark configuration's worker overrides, applied
	// as the resolution level "benchmark configuration <name>".
	Overrides *store.Overrides
	// Bench marks a benchmark trial: it delivers as report (or local),
	// never asks a person, and answers gates from GateAnswers. A gate with
	// no answer cancels the trial (ReasonBenchGate).
	Bench       *store.BenchRef
	GateAnswers map[string]string // by gate name
	// Pins starts repositories at fixed commits, by owner/name. A pinned
	// deferred repository is cloned too.
	Pins map[string]string
	// NoScore skips the automatic scoring pass after the run (--no-score).
	NoScore bool
	// Issue is the GitHub issue the task came from. The run clones its
	// repository, claims it, and reports on it (docs/backlog.md).
	Issue *store.IssueRef
}

// ReasonBenchGate is a benchmark trial cancelled at a gate its task does
// not answer.
const ReasonBenchGate = "bench-gate-unanswered"

// benchRequest checks a benchmark trial's delivery flag and makes report
// the default. It reports whether report was chosen for the trial rather
// than by the flag.
func benchRequest(req *TaskRequest) (bool, error) {
	if req.Bench == nil {
		return false, nil
	}
	switch spec.DeliveryMode(req.Deliver) {
	case "":
		req.Deliver = string(spec.DeliveryReport)
		return true, nil
	case spec.DeliveryReport, spec.DeliveryLocal:
		return false, nil
	}
	return false, fmt.Errorf("%w: a benchmark trial delivers as report or local, never %s", ErrUsage, req.Deliver)
}

// InvalidFactoryError is returned when the factory fails validation.
type InvalidFactoryError struct{ Result *validate.Result }

func (e *InvalidFactoryError) Error() string {
	return "the factory is invalid: " + e.Result.Summary.String()
}

// PreflightError is returned when a preflight check fails. No run record is
// created.
type PreflightError struct{ Report auth.Report }

func (e *PreflightError) Error() string { return e.Report.Err().Error() }

// ErrUsage is wrapped by errors caused by the request (flags).
var ErrUsage = deliver.ErrUsage

// run is the state of one run.
type run struct {
	e   *Engine
	req TaskRequest
	p   *plan
	rec *store.Run
	mu  sync.Mutex
	// startMu holds a stage start's attempt number until its event is
	// emitted; askMu makes parallel jobs ask their gates one at a time.
	startMu, askMu sync.Mutex
	pending        []events.Event // published before the record existed
	stored         bool
	// quiet publishes nothing on the bus: a preflight with no run.
	quiet  bool
	masker *secrets.Masker
	w      *walk.Walk
	model  llm.Completer // the utility container from preflight
	rt     router.Router
	// answer is the gate answer supplied on resume, used once.
	answer *Answer
	// resume is set when the run continues a stored one.
	resume *resumeState
	// benchReport is set when a benchmark trial delivers as report by
	// default, not by flag.
	benchReport bool

	// usageDone is the usage of every finished stage and model call; the
	// record's Usage adds the running stage's to it.
	usageDone events.Usage
	// live is the workspace of the latest stage attempt, kept until its
	// delivery or the next attempt.
	live *attemptWorkspace
	// prepared harness installs and pulled images, by key.
	prepared map[string]harness.Install
	pulled   map[string]bool
	homes    map[string]bool // home volumes created, by name
	// egressTags maps each container tag to its stage attempt, and
	// egressLog holds every decision read so far, by tag (egress.go).
	egressTags map[string]egressTag
	egressLog  map[string][]sandbox.Decision
}

func (e *Engine) now() time.Time {
	if e.Now != nil {
		return e.Now()
	}
	return time.Now()
}

func (e *Engine) getenv(k string) string {
	if e.Getenv != nil {
		return e.Getenv(k)
	}
	return os.Getenv(k)
}

// emit publishes an event, saves it (or holds it until the record exists)
// and folds it into the walk, in that order, so the walk never runs ahead of
// the store.
func (r *run) emit(ctx context.Context, t events.Type, d events.Data) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.quiet {
		ev := events.Event{Type: t, RunID: r.rec.ID, Time: r.e.now(), Data: d}
		if r.w != nil {
			r.w.Apply(ev)
		}
		return
	}
	// Mask before the bus: subscribers print events as they come (fctl
	// run's live view and --output json), before any store sees them.
	ev := events.Event{Type: t, RunID: r.rec.ID, Data: d}
	if !r.masker.Empty() {
		ev = ev.MapStrings(r.masker.String)
	}
	ev = r.e.Bus.Publish(ev)
	if !r.stored {
		r.pending = append(r.pending, ev)
	} else {
		_ = r.e.Store.AppendEvents(context.WithoutCancel(ctx), ev)
	}
	if r.w != nil {
		r.w.Apply(ev)
	}
}

func (r *run) phase(ctx context.Context, p events.Phase, n int) {
	r.mu.Lock()
	r.rec.Phase = string(p)
	r.mu.Unlock()
	r.emit(ctx, events.PhaseStarted, events.PhaseData{Phase: p, Attempt: n})
}

func (r *run) phaseDone(ctx context.Context, p events.Phase, n int, note string) {
	r.emit(ctx, events.PhaseFinished, events.PhaseData{Phase: p, Note: note, Attempt: n})
}

func (r *run) save(ctx context.Context) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.stored {
		_ = r.e.Store.UpdateRun(context.WithoutCancel(ctx), r.rec)
	}
}

// Run runs req and returns the run record. Before the record exists (an
// invalid factory, a usage error, a blueprint factory without --worker, a
// failed preflight) it returns a nil record and the error. Afterwards it
// always returns the record; the error is non-nil when the run did not
// succeed.
func (e *Engine) Run(ctx context.Context, req TaskRequest) (*store.Run, error) {
	runID := req.RunID
	if runID == "" {
		runID = events.NewRunID(e.now())
	}
	timeout := req.Timeout
	if timeout <= 0 {
		timeout = DefaultTimeout
	}
	parent := ctx
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	flag := req.Deliver
	benchReport, err := benchRequest(&req)
	if err != nil {
		return nil, err
	}
	r := &run{e: e, req: req, benchReport: benchReport, rec: &store.Run{ID: runID, Task: req.Task, TaskSource: req.TaskSource, Status: store.StatusRunning,
		StartedAt: e.now().UTC(), KeepSandbox: req.KeepSandbox, FactoryDir: req.FactoryDir, Bench: req.Bench},
		prepared: map[string]harness.Install{}, pulled: map[string]bool{}, homes: map[string]bool{}}
	defer r.closeModel(ctx)

	p, err := e.plan(ctx, r, req)
	if err != nil {
		e.sweep(ctx, runID, false)
		_, err = r.redact(nil, err)
		return nil, err
	}
	r.p = p
	rec := r.rec
	rec.Factory = p.lf.Factory.Manifest().Name.Value()
	rec.FactoryCommit, rec.FactoryDirty = factoryVersion(ctx, req.FactoryDir)
	if h, err := FactoryHash(req.FactoryDir); err == nil {
		rec.FactoryHash = h
	}
	rec.Worker = p.root.name
	rec.Mode, rec.ModeSource = string(p.mode.Mode), p.mode.Source
	rec.TargetPR = p.target.Number
	rec.Blueprint = !p.single
	rec.Request = store.Request{Worker: req.Worker, Deliver: flag, PR: req.PR, OutDir: req.OutDir,
		Stage: req.Stage, StartAt: req.StartAt, Skip: req.Skip, Timeout: timeout.Milliseconds()}
	rec.Overrides = req.Overrides

	e.Store.RegisterSecrets(runID, r.masker)
	if req.Issue != nil {
		ref := *req.Issue
		ref.Label = p.f.XFctl().Label()
		rec.Issue = &ref
		if err := r.claimIssue(ctx); err != nil {
			e.sweep(ctx, runID, false)
			_, err = r.redact(nil, err)
			return nil, err
		}
	}
	if err := e.Store.CreateRun(ctx, rec); err != nil {
		r.abandonIssue(ctx, err)
		e.sweep(ctx, runID, false)
		return nil, err
	}
	unlock, err := e.Store.Lock(ctx, runID)
	if err != nil {
		return rec, err
	}
	defer func() { _ = unlock() }()
	r.mu.Lock()
	r.stored = true
	_ = e.Store.AppendEvents(context.WithoutCancel(ctx), r.pending...)
	r.pending = nil
	r.mu.Unlock()

	return r.execute(parent, ctx)
}

// Preflight checks what a run of req needs before it starts (the factory,
// the harness token of every worker it can reach, as req.Overrides
// selects them through harness.auth, GitHub access, secrets and the git
// identity) without creating a run. A bench run calls it once per
// configuration. Its utility container is removed before it returns.
func (e *Engine) Preflight(ctx context.Context, req TaskRequest) error {
	runID := events.NewRunID(e.now())
	benchReport, err := benchRequest(&req)
	if err != nil {
		return err
	}
	r := &run{e: e, req: req, quiet: true, benchReport: benchReport, rec: &store.Run{ID: runID, Task: req.Task, Status: store.StatusRunning, StartedAt: e.now().UTC(), FactoryDir: req.FactoryDir},
		prepared: map[string]harness.Install{}, pulled: map[string]bool{}, homes: map[string]bool{}}
	defer e.sweep(ctx, runID, false)
	defer r.closeModel(ctx)
	_, err = e.plan(ctx, r, req)
	return err
}

// execute walks the run until it finishes, fails or pauses, records how it
// ended and cleans up.
func (r *run) execute(parent, ctx context.Context) (*store.Run, error) {
	rec := r.rec
	err := r.loop(ctx)
	r.e.finish(parent, ctx, r, err)
	r.reportIssue(ctx)
	// Score before stop: the classification judge uses the utility
	// container, which stop sweeps. Ctrl-C (parent) stops the pass; the
	// run's own timeout does not apply to it.
	r.autoScore(parent)
	r.stop(ctx)
	rec, err = r.redact(rec, err)
	if rec.Status == store.StatusAwaitingGate {
		return rec, ErrPaused
	}
	if rec.Status != store.StatusSucceeded {
		if err == nil {
			err = errors.New(rec.Error)
		}
		return rec, err
	}
	return rec, nil
}

// redact returns a masked copy of a run's record and its error, which the
// caller prints.
func (r *run) redact(rec *store.Run, err error) (*store.Run, error) {
	if r.masker.Empty() {
		return rec, err
	}
	if rec != nil {
		c := *rec
		c.Mask(r.masker.String)
		rec = &c
	}
	if err != nil {
		masked := &maskedError{msg: r.masker.String(err.Error()), err: err}
		err = masked
		// A hint can name what the run touched (a denied host), so the
		// one fault.Of finds first is masked too.
		if f, ok := fault.Of(masked.err); ok {
			err = &fault.Error{Code: f.Code, Hint: r.masker.String(f.Hint), Err: masked}
		}
	}
	return rec, err
}

// maskedError is an error whose text has secrets masked; errors.Is and
// errors.As still see the original.
type maskedError struct {
	msg string
	err error
}

func (m *maskedError) Error() string { return m.msg }
func (m *maskedError) Unwrap() error { return m.err }

// stepError is a failed step: its reason and phase, and the harness of a
// failed agent session.
type stepError struct {
	reason  string
	phase   events.Phase
	err     error
	harness harness.Descriptor
}

func (s *stepError) Error() string { return s.err.Error() }
func (s *stepError) Unwrap() error { return s.err }

func fail(reason string, phase events.Phase, err error) error {
	return &stepError{reason: reason, phase: phase, err: err}
}

// finish records how the run ended.
func (e *Engine) finish(parent, ctx context.Context, r *run, err error) {
	rec := r.rec
	rec.EndedAt = e.now().UTC()
	switch {
	case err == nil:
		rec.Status = store.StatusSucceeded
	case errors.Is(err, ErrPaused):
		rec.Status, rec.Phase = store.StatusAwaitingGate, ""
		rec.Stage, rec.Scope = r.currentStage()
		r.save(ctx)
		return
	case errors.As(err, new(*benchGateError)):
		rec.Status, rec.Reason, rec.Error, rec.Gate = store.StatusCancelled, ReasonBenchGate, err.Error(), ""
	case parent.Err() != nil:
		rec.Status, rec.Reason, rec.Error = store.StatusCancelled, ReasonCancelled, "cancelled during "+rec.Phase
	default:
		rec.Status, rec.Error = store.StatusFailed, err.Error()
		var se *stepError
		if errors.As(err, &se) {
			rec.Reason = se.reason
			if errors.Is(ctx.Err(), context.DeadlineExceeded) {
				rec.Reason = ReasonTimeout
			}
		}
	}
	if err != nil {
		rec.Error = fault.Clean(rec.Error)
		rec.Hint, rec.Docs = RunHint(rec, err)
		if _, ok := fault.Of(err); !ok && rec.Reason == ReasonSetup && r.p != nil && r.p.hasPolicy() {
			rec.Hint = proxyHint
		}
	}
	if err != nil && rec.Phase != "" {
		r.emit(ctx, events.PhaseFailed, events.PhaseData{Phase: events.Phase(rec.Phase), Error: rec.Error, Attempt: r.phaseAttempt(err)})
	}
	rec.Stage, rec.Scope = r.currentStage()
	r.emit(ctx, events.RunFinished, events.RunFinishedData{Status: string(rec.Status), Reason: rec.Reason, Error: rec.Error, Usage: rec.Usage})
	r.save(ctx)
}

// phaseAttempt returns the attempt a failure belongs to, for its phase event.
func (r *run) phaseAttempt(err error) int {
	var ae *attemptError
	if errors.As(err, &ae) {
		return ae.n
	}
	return 0
}

// stop removes what the run no longer needs: every container and workspace,
// and, unless the run succeeded, the harness-state volumes of scopes with no
// session to resume. A succeeded run is swept completely. --keep-sandbox
// keeps every volume, but containers (the egress proxies too) and networks
// still go.
func (r *run) stop(ctx context.Context) {
	sctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), sweepTimeout)
	defer cancel()
	if r.req.KeepSandbox {
		_ = r.e.Backend.Sweep(sctx, r.rec.ID, sandbox.SweepOptions{KeepVolumes: true})
		return
	}
	if r.rec.Status == store.StatusSucceeded || r.rec.Reason == ReasonBenchGate {
		// A trial stopped at a gate cannot go on, so nothing is kept.
		_ = r.e.Backend.Sweep(sctx, r.rec.ID)
		return
	}
	_ = r.e.Backend.Sweep(sctx, r.rec.ID, sandbox.SweepOptions{KeepMarked: true})
	for name, scope := range r.p.homeScopes() {
		if r.w == nil || r.w.Session(scope) == "" {
			_ = r.e.Backend.RemoveVolume(sctx, name)
		}
	}
}

// sweep removes the run's containers and, unless keep, its volumes.
func (e *Engine) sweep(ctx context.Context, runID string, keep bool) {
	if keep {
		return
	}
	sctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), sweepTimeout)
	defer cancel()
	_ = e.Backend.Sweep(sctx, runID)
}

// factoryVersion returns the factory directory's git commit and whether it
// has uncommitted changes; "" when it is not in a git repository.
func factoryVersion(ctx context.Context, dir string) (string, bool) {
	git := func(args ...string) (string, error) {
		cmd := exec.CommandContext(ctx, "git", append([]string{"-C", dir}, args...)...)
		cmd.Stderr = io.Discard
		out, err := cmd.Output()
		return strings.TrimSpace(string(out)), err
	}
	sha, err := git("rev-parse", "HEAD")
	if err != nil {
		return "", false
	}
	st, err := git("status", "--porcelain", "--", ".")
	return sha, err == nil && st != ""
}

// FactoryVersion returns the factory directory's git commit and whether
// its worktree is dirty ("" and false outside a repository).
func FactoryVersion(ctx context.Context, dir string) (commit string, dirty bool) {
	return factoryVersion(ctx, dir)
}
