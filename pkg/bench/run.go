package bench

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/ringmaster217/fctl/pkg/engine"
	"github.com/ringmaster217/fctl/pkg/events"
	"github.com/ringmaster217/fctl/pkg/resolve"
	"github.com/ringmaster217/fctl/pkg/score"
	"github.com/ringmaster217/fctl/pkg/spec"
	"github.com/ringmaster217/fctl/pkg/store"
)

// ConfirmTrials is the number of trials above which fctl bench run asks
// before starting.
const ConfirmTrials = 20

// ErrChanged is returned when --resume finds the factory changed.
var ErrChanged = errors.New("the factory changed since the bench run started")

// Cell is one trial of the matrix.
type Cell struct {
	Configuration string
	Task          *spec.BenchmarkTask
	Trial         int // 1-based
}

// Key identifies the cell as store.BenchTrial.Key does.
func (c Cell) Key() string { return fmt.Sprintf("%s/%s/%d", c.Configuration, c.Task.Slug, c.Trial) }

// Plan is a bench run's matrix: configurations × tasks × trials,
// interleaved so that every configuration gets each task's first trial
// before any gets its second.
type Plan struct {
	Suite          *spec.BenchmarkSuite
	Configurations []string
	Tasks          []*spec.BenchmarkTask
	Trials         int
	Worker         string // the worker the suite benchmarks ("" when unknown)
	Cells          []Cell
	// Overrides holds each configuration's worker overrides.
	Overrides map[string][]resolve.WorkerOverride
	// Scorers are the factory scorers that judge each trial, after the
	// correctness scorer.
	Scorers []*spec.Scorer
}

// PlanRequest picks a suite's matrix.
type PlanRequest struct {
	Suite          string   // directory slug or display name
	Configurations []string // --config; none means all
	Tasks          []string // --task; none means all
	Tags           []string // --tag: tasks with any of these tags
	Trials         int      // --trials; 0 means 1
}

// FindSuite finds a suite by directory slug or display name.
func FindSuite(f *spec.Factory, name string) (*spec.BenchmarkSuite, error) {
	if s, ok := f.Suite(name); ok {
		return s, nil
	}
	var names []string
	for _, s := range f.Suites() {
		if strings.EqualFold(s.Name.Value(), name) {
			return s, nil
		}
		names = append(names, s.Slug)
	}
	if len(names) == 0 {
		return nil, fmt.Errorf("%w: the factory has no benchmark suites (benchmarks/<suite>/suite.yaml)", engine.ErrUsage)
	}
	return nil, fmt.Errorf("%w: no suite %q (suites: %s)", engine.ErrUsage, name, strings.Join(names, ", "))
}

// MakePlan resolves a request into a matrix.
func MakePlan(f *spec.Factory, res *resolve.Resolution, req PlanRequest) (*Plan, error) {
	s, err := FindSuite(f, req.Suite)
	if err != nil {
		return nil, err
	}
	p := &Plan{Suite: s, Trials: max(req.Trials, 1), Overrides: map[string][]resolve.WorkerOverride{}}
	if req.Trials < 0 {
		return nil, fmt.Errorf("%w: --trials must be at least 1", engine.ErrUsage)
	}
	all := resolve.Configurations(s)
	p.Configurations = all
	if len(req.Configurations) > 0 {
		p.Configurations = nil
		for _, c := range req.Configurations {
			if !slices.Contains(all, c) {
				return nil, fmt.Errorf("%w: suite %s has no configuration %q (configurations: %s)", engine.ErrUsage, s.Slug, c, strings.Join(all, ", "))
			}
			if !slices.Contains(p.Configurations, c) {
				p.Configurations = append(p.Configurations, c)
			}
		}
		// Keep the suite's order.
		slices.SortStableFunc(p.Configurations, func(a, b string) int { return slices.Index(all, a) - slices.Index(all, b) })
	}
	for _, c := range p.Configurations {
		ovs, err := resolve.ConfigurationOverrides(s, c)
		if err != nil {
			return nil, err
		}
		p.Overrides[c] = ovs
	}
	tasks := f.Tasks(s.Slug)
	bySlug := map[string]*spec.BenchmarkTask{}
	var slugs []string
	for _, t := range tasks {
		bySlug[t.Slug] = t
		slugs = append(slugs, t.Slug)
	}
	for _, slug := range req.Tasks {
		if bySlug[slug] == nil {
			return nil, fmt.Errorf("%w: suite %s has no task %q (tasks: %s)", engine.ErrUsage, s.Slug, slug, strings.Join(slugs, ", "))
		}
	}
	for _, t := range tasks {
		if len(req.Tasks) > 0 && !slices.Contains(req.Tasks, t.Slug) {
			continue
		}
		if len(req.Tags) > 0 && !slices.ContainsFunc(t.Tags.Value(), func(tag spec.Field[string]) bool { return slices.Contains(req.Tags, tag.Value()) }) {
			continue
		}
		p.Tasks = append(p.Tasks, t)
	}
	if len(p.Tasks) == 0 {
		return nil, fmt.Errorf("%w: no task of suite %s matches --task and --tag", engine.ErrUsage, s.Slug)
	}
	p.Worker, _ = score.SuiteWorker(f, res, s)
	only := score.BenchScorers(f, res, s)
	for _, sc := range f.Scorers() {
		if only(sc) {
			p.Scorers = append(p.Scorers, sc)
		}
	}
	p.fill()
	return p, nil
}

// fill lays out the cells: by trial, then task, then configuration.
func (p *Plan) fill() {
	p.Cells = nil
	for n := 1; n <= p.Trials; n++ {
		for _, t := range p.Tasks {
			for _, c := range p.Configurations {
				p.Cells = append(p.Cells, Cell{Configuration: c, Task: t, Trial: n})
			}
		}
	}
}

// Pins returns a task's starting commits by owner/name.
func Pins(t *spec.BenchmarkTask) map[string]string {
	out := map[string]string{}
	for _, pin := range t.StartingRepoRefs.Value() {
		out[pin.Owner.Value()+"/"+pin.Repo.Value()] = pin.Ref.Value()
	}
	return out
}

// TaskSource is a trial's task source in its run record.
func TaskSource(suite, task string) string { return "benchmark " + suite + "/" + task }

// Options are the parts of a trial's request that come from the command.
type Options struct {
	FactoryDir string
	Deliver    string // report (default) or local
	OutDir     string
	Timeout    time.Duration
}

// Request is the engine request of one trial.
func (p *Plan) Request(f *spec.Factory, c Cell, benchID string, o Options) engine.TaskRequest {
	req := engine.TaskRequest{
		FactoryDir:  o.FactoryDir,
		Task:        c.Task.Prompt.Value(),
		TaskSource:  TaskSource(p.Suite.Slug, c.Task.Slug),
		Deliver:     o.Deliver,
		OutDir:      o.OutDir,
		Timeout:     o.Timeout,
		Bench:       &store.BenchRef{BenchID: benchID, Suite: p.Suite.Slug, Configuration: c.Configuration, Task: c.Task.Slug, Trial: c.Trial},
		GateAnswers: f.TaskXFctl(c.Task).Answers(),
		Pins:        Pins(c.Task),
	}
	if ovs := p.Overrides[c.Configuration]; len(ovs) > 0 {
		req.Overrides = engine.StoreOverrides(c.Configuration, ovs)
	}
	switch p.Suite.Target() {
	case spec.TargetWorker:
		req.Worker = p.Suite.Worker.Value()
	case spec.TargetStage:
		req.Stage = p.Suite.Stage.Value()
	}
	return req
}

// Engine runs trials: *engine.Engine.
type Engine interface {
	Preflight(ctx context.Context, req engine.TaskRequest) error
	Run(ctx context.Context, req engine.TaskRequest) (*store.Run, error)
}

// Deps are what a bench run needs.
type Deps struct {
	Engine Engine
	Store  store.Store
	Now    func() time.Time
	// OnTrial, when set, sees each trial start and end. It is called from
	// the goroutine running the trial.
	OnTrial func(TrialUpdate)
}

func (d Deps) now() time.Time {
	if d.Now != nil {
		return d.Now().UTC()
	}
	return time.Now().UTC()
}

// TrialUpdate is a trial starting or ending.
type TrialUpdate struct {
	Trial       *store.BenchTrial // a copy
	Run         *store.Run        // the trial's run once it ended (nil if it never started)
	Correctness *store.Score      // its correctness score, when judged
	Done        bool
}

// Preflight checks each configuration once, on its first task, before any
// trial runs.
func Preflight(ctx context.Context, d Deps, f *spec.Factory, p *Plan, o Options) error {
	for _, c := range p.Configurations {
		req := p.Request(f, Cell{Configuration: c, Task: p.Tasks[0], Trial: 1}, "preflight", o)
		if err := d.Engine.Preflight(ctx, req); err != nil {
			return fmt.Errorf("configuration %s: %w", c, err)
		}
	}
	return nil
}

// Begin records a new bench run and its pending trials.
func Begin(ctx context.Context, d Deps, b *store.BenchRun, p *Plan) ([]*store.BenchTrial, error) {
	b.Suite, b.SuiteName = p.Suite.Slug, p.Suite.Name.Value()
	b.Configurations = slices.Clone(p.Configurations)
	b.Tasks = nil
	for _, t := range p.Tasks {
		b.Tasks = append(b.Tasks, t.Slug)
	}
	b.Trials, b.Status, b.StartedAt = p.Trials, store.BenchRunning, d.now()
	if b.ID == "" {
		b.ID = events.NewRunID(d.now())
	}
	if err := d.Store.CreateBenchRun(ctx, b); err != nil {
		return nil, err
	}
	var trials []*store.BenchTrial
	for _, c := range p.Cells {
		t := &store.BenchTrial{BenchID: b.ID, Configuration: c.Configuration, Task: c.Task.Slug, Trial: c.Trial, Status: store.TrialPending}
		if err := d.Store.AddBenchTrial(ctx, t); err != nil {
			return nil, err
		}
		trials = append(trials, t)
	}
	return trials, nil
}

// ResumePlan rebuilds a bench run's plan from its record, refusing a
// changed factory, and returns the trials still to run.
func ResumePlan(ctx context.Context, st store.Store, f *spec.Factory, res *resolve.Resolution, b *store.BenchRun, hash string) (*Plan, []*store.BenchTrial, error) {
	if b.FactoryHash != "" && hash != b.FactoryHash {
		return nil, nil, fmt.Errorf("%w: run the suite again instead of resuming %s", ErrChanged, events.ShortID(b.ID))
	}
	if b.Status == store.BenchFinished {
		return nil, nil, fmt.Errorf("%w: bench run %s already finished", engine.ErrUsage, events.ShortID(b.ID))
	}
	p, err := MakePlan(f, res, PlanRequest{Suite: b.Suite, Configurations: b.Configurations, Tasks: b.Tasks, Trials: b.Trials})
	if err != nil {
		return nil, nil, err
	}
	all, err := st.BenchTrials(ctx, b.ID)
	if err != nil {
		return nil, nil, err
	}
	var missing []*store.BenchTrial
	for _, t := range all {
		if t.Status == store.TrialPending || t.Status == store.TrialRunning {
			missing = append(missing, t)
		}
	}
	return p, missing, nil
}

// Result is how a bench run went.
type Result struct {
	Bench     *store.BenchRun
	Trials    []*store.BenchTrial // those run this time, in matrix order
	Counts    map[string]int      // by trial status
	Cancelled bool
}

// Errored reports whether any trial errored.
func (r *Result) Errored() bool { return r.Counts[store.TrialErrored] > 0 }

// Execute runs trials, jobs at a time, and records each one's status and
// scoring pass. Ctrl-C (ctx cancelled) lets running trials clean up, leaves
// unstarted and interrupted trials pending for --resume, and marks the
// bench run cancelled.
func Execute(ctx context.Context, d Deps, f *spec.Factory, p *Plan, b *store.BenchRun, trials []*store.BenchTrial, jobs int, o Options) (*Result, error) {
	cells := map[string]Cell{}
	for _, c := range p.Cells {
		cells[c.Key()] = c
	}
	jobs = max(jobs, 1)
	res := &Result{Bench: b, Trials: trials, Counts: map[string]int{}}
	var mu sync.Mutex
	var firstErr error
	sem := make(chan struct{}, jobs)
	var wg sync.WaitGroup
	for _, t := range trials {
		if ctx.Err() != nil {
			break
		}
		c, ok := cells[t.Key()]
		if !ok {
			return nil, fmt.Errorf("trial %s is not in the suite any more", t.Key())
		}
		select {
		case sem <- struct{}{}:
		case <-ctx.Done():
		}
		if ctx.Err() != nil {
			break
		}
		wg.Add(1)
		go func(t *store.BenchTrial, c Cell) {
			defer wg.Done()
			defer func() { <-sem }()
			if err := runTrial(ctx, d, f, p, b, t, c, o); err != nil {
				mu.Lock()
				if firstErr == nil {
					firstErr = err
				}
				mu.Unlock()
			}
		}(t, c)
	}
	wg.Wait()
	for _, t := range trials {
		res.Counts[t.Status]++
	}
	b.Status, b.EndedAt = store.BenchFinished, d.now()
	if ctx.Err() != nil {
		b.Status, res.Cancelled = store.BenchCancelled, true
	}
	if firstErr != nil {
		b.Status, b.Error = store.BenchFailed, firstErr.Error()
	}
	if err := d.Store.UpdateBenchRun(context.WithoutCancel(ctx), b); err != nil && firstErr == nil {
		firstErr = err
	}
	return res, firstErr
}

// runTrial runs one trial and records how it went. It returns only store
// errors; a trial that cannot run is recorded as errored.
func runTrial(ctx context.Context, d Deps, f *spec.Factory, p *Plan, b *store.BenchRun, t *store.BenchTrial, c Cell, o Options) error {
	st := d.Store
	sctx := context.WithoutCancel(ctx)
	t.Status, t.StartedAt, t.EndedAt, t.RunID, t.PassID, t.Error = store.TrialRunning, d.now(), time.Time{}, "", 0, ""
	if err := st.UpdateBenchTrial(sctx, t); err != nil {
		return err
	}
	d.notify(TrialUpdate{Trial: copyTrial(t)})
	o.OutDir = trialOutDir(o, c)
	run, err := d.Engine.Run(ctx, p.Request(f, c, b.ID, o))
	if run != nil {
		t.RunID = run.ID
	}
	var corr *store.Score
	switch {
	case ctx.Err() != nil:
		// Interrupted: --resume runs it again.
		t.Status, t.StartedAt = store.TrialPending, time.Time{}
	case run == nil:
		t.Status, t.Error = store.TrialErrored, errText(err, "the trial did not start")
	default:
		t.Status, t.PassID, corr, t.Error = judged(sctx, st, run)
	}
	if t.Status != store.TrialPending {
		t.EndedAt = d.now()
	}
	if err := st.UpdateBenchTrial(sctx, t); err != nil {
		return err
	}
	d.notify(TrialUpdate{Trial: copyTrial(t), Run: run, Correctness: corr, Done: true})
	return nil
}

// judged classifies a finished trial from its run and its bench pass.
func judged(ctx context.Context, st store.Store, run *store.Run) (status string, passID int64, corr *store.Score, errText string) {
	switch run.Status {
	case store.StatusSucceeded, store.StatusFailed:
	case store.StatusCancelled:
		if run.Reason == engine.ReasonBenchGate {
			return store.TrialIncomplete, 0, nil, run.Error
		}
		return store.TrialErrored, 0, nil, "the trial was " + string(run.Status) + ": " + run.Error
	default:
		return store.TrialErrored, 0, nil, "the trial ended " + string(run.Status)
	}
	passes, err := st.ScoringPasses(ctx, run.ID)
	if err != nil {
		return store.TrialErrored, 0, nil, err.Error()
	}
	var pass *store.ScoringPass
	for _, p := range passes {
		if p.Trigger == store.TriggerBench {
			pass = p
		}
	}
	failed := run.Status == store.StatusFailed
	if pass == nil {
		if failed {
			return store.TrialFailed, 0, nil, run.Error
		}
		return store.TrialErrored, 0, nil, "the trial was not judged"
	}
	scores, err := st.Scores(ctx, run.ID, store.ScoreFilter{Pass: pass.ID})
	if err != nil {
		return store.TrialErrored, pass.ID, nil, err.Error()
	}
	for _, s := range scores {
		if s.ScorerSlug == score.CorrectnessSlug && s.Scorer == score.CorrectnessName {
			corr = s
		}
	}
	switch {
	case failed:
		return store.TrialFailed, pass.ID, corr, run.Error
	case corr == nil:
		return store.TrialErrored, pass.ID, nil, "the correctness scorer did not judge the trial"
	case corr.Errored():
		return store.TrialErrored, pass.ID, corr, "correctness judge: " + corr.Error
	case corr.Passed:
		return store.TrialPassed, pass.ID, corr, ""
	}
	return store.TrialFailed, pass.ID, corr, ""
}

// trialOutDir gives each trial of a --deliver local bench run its own
// directory under --out.
func trialOutDir(o Options, c Cell) string {
	if o.OutDir == "" {
		return ""
	}
	return fmt.Sprintf("%s/%s/%s/%d", strings.TrimRight(o.OutDir, "/"), c.Configuration, c.Task.Slug, c.Trial)
}

func (d Deps) notify(u TrialUpdate) {
	if d.OnTrial != nil {
		d.OnTrial(u)
	}
}

func copyTrial(t *store.BenchTrial) *store.BenchTrial {
	c := *t
	return &c
}

func errText(err error, fallback string) string {
	if err == nil {
		return fallback
	}
	return err.Error()
}
