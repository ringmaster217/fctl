package main

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"text/tabwriter"
	"time"

	"github.com/spf13/cobra"

	"github.com/ringmaster217/fctl/pkg/bench"
	"github.com/ringmaster217/fctl/pkg/engine"
	"github.com/ringmaster217/fctl/pkg/events"
	"github.com/ringmaster217/fctl/pkg/resolve"
	"github.com/ringmaster217/fctl/pkg/score"
	"github.com/ringmaster217/fctl/pkg/spec"
	"github.com/ringmaster217/fctl/pkg/store"
)

type benchRunFlags struct {
	configs, tasks, tags []string
	trials, jobs         int
	deliver, out         string
	dryRun, yes          bool
	resume               string
}

func newBenchRunCmd(gf *globalFlags) *cobra.Command {
	var bf benchRunFlags
	cmd := &cobra.Command{
		Use:   "run <suite>",
		Short: "Run a benchmark suite: every configuration on every task, judged",
		Long: `run runs a suite's tasks in each of its configurations (the factory as it is
when it declares none), --trials times each, interleaved so that a stopped
run still compares like with like. The suite is named by directory or by
display name; --config, --task and --tag (each repeatable) pick part of it.

Each trial is an ordinary run of the suite's target (its worker, its stage,
or the whole blueprint for scopeMode: task) on the task's prompt, starting
from the task's pinned commits, with the configuration's worker overrides.
Trials deliver as report (or --deliver local, into --out), never push, never
open pull requests, never ask a person: gates are answered from the task's
x-fctl.gateAnswers, and a gate with no answer leaves the trial incomplete.

When a trial ends it is judged: the built-in correctness scorer checks the
task's successCriteria in a sandbox on the trial's code, then the factory's
scorers that target the suite's worker or stage (task-scope scorers for a
scopeMode suite) score it, ignoring samplingRate. A trial passes when its
correctness verdict passes.

--dry-run prints the matrix, each configuration's effective models, the pins
and how many agent runs and judges it would start. A run of more than 20
trials asks first on a terminal, and needs --yes otherwise. --jobs runs that
many trials at once. Ctrl-C lets the running trials clean up, marks the bench
run cancelled and prints the command that resumes it: --resume <bench-id>
runs only the trials that did not finish, and refuses a changed factory.

Exit codes: 0 every trial ran (whatever it scored), 1 a trial errored (or the
factory is invalid, or preflight failed), 2 usage or internal error, 130
interrupted.`,
		Args: func(cmd *cobra.Command, args []string) error {
			if bf.resume != "" {
				return cobra.MaximumNArgs(1)(cmd, args)
			}
			return cobra.ExactArgs(1)(cmd, args)
		},
		RunE: func(cmd *cobra.Command, args []string) error { return benchRun(cmd, gf, bf, args) },
	}
	f := cmd.Flags()
	f.StringArrayVar(&bf.configs, "config", nil, "run only this configuration (repeatable)")
	f.StringArrayVar(&bf.tasks, "task", nil, "run only this task (repeatable)")
	f.StringArrayVar(&bf.tags, "tag", nil, "run only tasks with this tag (repeatable)")
	f.IntVar(&bf.trials, "trials", 1, "trials of each task in each configuration")
	f.IntVar(&bf.jobs, "jobs", 1, "trials to run at once")
	f.StringVar(&bf.deliver, "deliver", "", "report (default) or local")
	f.StringVar(&bf.out, "out", "", "with --deliver local, write each trial to <out>/<configuration>/<task>/<trial>/")
	f.BoolVar(&bf.dryRun, "dry-run", false, "print what would run, without starting anything")
	f.BoolVar(&bf.yes, "yes", false, "do not ask before a run of more than 20 trials")
	f.StringVar(&bf.resume, "resume", "", "run the missing trials of this bench run")
	return cmd
}

// newBenchID is a new bench run's ID. Tests replace it.
var newBenchID = func() string { return events.NewRunID(now()) }

// newBenchEngine builds the engine that runs trials. Tests replace it.
var newBenchEngine = func(ctx context.Context, gf *globalFlags, bus *events.Bus, diag io.Writer) (bench.Engine, func(), error) {
	r, cleanup, err := newTaskRunner(ctx, gf, bus, diag, nil)
	if err != nil {
		return nil, nil, err
	}
	e, ok := r.(bench.Engine)
	if !ok {
		cleanup()
		return nil, nil, errors.New("internal: the task runner cannot preflight")
	}
	return e, cleanup, nil
}

func benchRun(cmd *cobra.Command, gf *globalFlags, bf benchRunFlags, args []string) error {
	out, diagw := cmd.OutOrStdout(), cmd.ErrOrStderr()
	switch spec.DeliveryMode(bf.deliver) {
	case "", spec.DeliveryReport, spec.DeliveryLocal:
	default:
		return fmt.Errorf("--deliver %s: a benchmark trial delivers as report or local", bf.deliver)
	}
	if bf.out != "" && bf.deliver != string(spec.DeliveryLocal) {
		return errors.New("--out is only used with --deliver local")
	}
	if bf.jobs < 1 {
		return errors.New("--jobs must be at least 1")
	}
	lf, err := loadValidFactory(gf, diagw)
	if err != nil {
		return err
	}
	f := lf.res.Factory
	ctx := cmd.Context()
	st, err := openStore(ctx, gf)
	if err != nil {
		return err
	}
	defer func() { _ = st.Close() }()
	hash, err := engine.FactoryHash(lf.dir)
	if err != nil {
		return err
	}

	var p *bench.Plan
	var b *store.BenchRun
	var trials []*store.BenchTrial
	opts := bench.Options{FactoryDir: lf.dir, Deliver: bf.deliver, OutDir: bf.out}
	if bf.resume != "" {
		if len(bf.configs)+len(bf.tasks)+len(bf.tags) > 0 || cmd.Flags().Changed("trials") || bf.deliver != "" || bf.out != "" {
			return errors.New("--resume runs the bench run as it was planned: drop --config, --task, --tag, --trials, --deliver and --out")
		}
		if b, err = st.GetBenchRun(ctx, bf.resume); err != nil {
			return failed(err)
		}
		if len(args) == 1 && args[0] != b.Suite && !strings.EqualFold(args[0], b.SuiteName) {
			return fmt.Errorf("bench run %s is of suite %s, not %s", events.ShortID(b.ID), b.Suite, args[0])
		}
		if p, trials, err = bench.ResumePlan(ctx, st, f, lf.rsl, b, hash); err != nil {
			if errors.Is(err, bench.ErrChanged) {
				return failed(err)
			}
			return err
		}
		opts.Deliver, opts.OutDir = b.Deliver, b.OutDir
	} else if p, err = bench.MakePlan(f, lf.rsl, bench.PlanRequest{Suite: args[0], Configurations: bf.configs, Tasks: bf.tasks, Tags: bf.tags, Trials: bf.trials}); err != nil {
		return err
	}
	if bf.dryRun {
		return writeBenchPlan(out, gf.output, f, lf.rsl, p, trials, bf.resume != "")
	}
	n := len(p.Cells)
	if trials != nil {
		n = len(trials)
	}
	if n > bench.ConfirmTrials && !bf.yes {
		if err := confirmTrials(cmd, n, judgeCount(p, n)); err != nil {
			return err
		}
	}

	ctx, stop := signal.NotifyContext(ctx, os.Interrupt, syscall.SIGTERM)
	defer stop()
	bus := events.NewBus()
	eng, cleanup, err := newBenchEngine(ctx, gf, bus, diagw)
	if err != nil {
		return err
	}
	defer cleanup()
	view := newBenchView(diagw, p, bus)
	defer view.close()
	d := bench.Deps{Engine: eng, Store: st, Now: now, OnTrial: view.trial}
	if err := bench.Preflight(ctx, d, f, p, opts); err != nil {
		var pe *engine.PreflightError
		if errors.As(err, &pe) {
			writeReport(diagw, pe.Report)
		}
		return failed(err)
	}
	if b == nil {
		commit, dirty := engine.FactoryVersion(ctx, lf.dir)
		abs, _ := filepath.Abs(lf.dir)
		deliver := bf.deliver
		if deliver == "" {
			deliver = string(spec.DeliveryReport)
		}
		b = &store.BenchRun{ID: newBenchID(), Factory: f.Manifest().Name.Value(), FactoryDir: abs, FactoryCommit: commit, FactoryDirty: dirty, FactoryHash: hash,
			Deliver: deliver, OutDir: bf.out}
		if trials, err = bench.Begin(ctx, d, b, p); err != nil {
			return err
		}
	} else {
		b.Status, b.EndedAt, b.Error = store.BenchRunning, time.Time{}, ""
		if err := st.UpdateBenchRun(ctx, b); err != nil {
			return err
		}
	}
	view.begin(b, trials)
	res, err := bench.Execute(ctx, d, f, p, b, trials, bf.jobs, opts)
	view.close()
	if err != nil {
		return err
	}
	if gf.output == outputJSON {
		if err := writeJSON(out, map[string]any{"bench": res.Bench, "trials": res.Trials}); err != nil {
			return err
		}
	} else {
		writeBenchResult(out, p, res, view.cost())
	}
	switch {
	case res.Cancelled:
		_, _ = fmt.Fprintf(diagw, "fctl: bench run %s stopped; run the missing trials with: fctl bench run --resume %s\n", events.ShortID(b.ID), events.ShortID(b.ID))
		return exitStatus(exitInterrupted)
	case res.Errored():
		return failed(fmt.Errorf("%d of %d trials errored", res.Counts[store.TrialErrored], len(res.Trials)))
	}
	return nil
}

// judgeCount is the least number of judges n trials start: one correctness
// judge each, and at least one per factory scorer that applies.
func judgeCount(p *bench.Plan, n int) int { return n * (1 + len(p.Scorers)) }

// confirmTrials asks on a terminal before a large bench run.
func confirmTrials(cmd *cobra.Command, n, judges int) error {
	in := cmd.InOrStdin()
	if _, ok := terminalFd(in); !ok {
		return fmt.Errorf("this bench run starts %d trials (at least %d judges); pass --yes to run it without a terminal", n, judges)
	}
	_, _ = fmt.Fprintf(cmd.ErrOrStderr(), "Run %d trials (%d agent runs and at least %d judges)? [y/N] ", n, n, judges)
	line, _ := bufio.NewReader(in).ReadString('\n')
	if a := strings.ToLower(strings.TrimSpace(line)); a != "y" && a != "yes" {
		return failed(errors.New("not started"))
	}
	return nil
}

// configModels describes what a configuration changes: each overridden
// worker's effective harness and model, with the source.
type configModels struct {
	Configuration string        `json:"configuration"`
	Workers       []workerModel `json:"workers"`
}

type workerModel struct {
	Worker  string `json:"worker"`
	Harness string `json:"harness"`
	Model   string `json:"model"`
	Source  string `json:"source"`
}

func effectiveModels(res *resolve.Resolution, p *bench.Plan) []configModels {
	var out []configModels
	for _, c := range p.Configurations {
		cm := configModels{Configuration: c, Workers: []workerModel{}}
		ovs := p.Overrides[c]
		r, err := resolve.ApplyOverrides(res, c, ovs)
		if err != nil {
			r = res
		}
		names := []string{}
		for _, o := range ovs {
			if !slices.Contains(names, o.Worker) {
				names = append(names, o.Worker)
			}
		}
		if len(names) == 0 && p.Worker != "" {
			names = append(names, p.Worker)
		}
		for _, n := range names {
			w, ok := r.Worker(n)
			if !ok {
				continue
			}
			h := w.Config.Harness
			cm.Workers = append(cm.Workers, workerModel{Worker: n, Harness: h.Type.Value, Model: h.Model.Value, Source: h.Model.Source.String()})
		}
		out = append(out, cm)
	}
	return out
}

// writeBenchPlan prints fctl bench run --dry-run.
func writeBenchPlan(w io.Writer, format string, f *spec.Factory, res *resolve.Resolution, p *bench.Plan, missing []*store.BenchTrial, resume bool) error {
	cells := p.Cells
	if resume {
		cells = nil
		keys := map[string]bool{}
		for _, t := range missing {
			keys[t.Key()] = true
		}
		for _, c := range p.Cells {
			if keys[c.Key()] {
				cells = append(cells, c)
			}
		}
	}
	cm, cs := score.CorrectnessModel(f, res, p.Suite)
	cr, crs := score.CorrectnessRunner(f, res, p.Suite)
	models := effectiveModels(res, p)
	var scorers []string
	for _, s := range p.Scorers {
		scorers = append(scorers, s.Name.Value())
	}
	if format == outputJSON {
		type cell struct {
			Configuration string `json:"configuration"`
			Task          string `json:"task"`
			Trial         int    `json:"trial"`
		}
		type task struct {
			Task        string            `json:"task"`
			Title       string            `json:"title"`
			Pins        map[string]string `json:"pins"`
			GateAnswers []string          `json:"gateAnswers,omitempty"`
		}
		doc := map[string]any{"suite": p.Suite.Slug, "worker": p.Worker, "configurations": models,
			"correctness": map[string]string{"model": cm, "modelSource": cs, "runner": cr, "runnerSource": crs},
			"scorers":     nonNil(scorers), "agentRuns": len(cells), "judges": judgeCount(p, len(cells))}
		var ts []task
		for _, t := range p.Tasks {
			ts = append(ts, task{Task: t.Slug, Title: t.Title.Value(), Pins: bench.Pins(t), GateAnswers: gateNames(f, t)})
		}
		var cl []cell
		for _, c := range cells {
			cl = append(cl, cell{c.Configuration, c.Task.Slug, c.Trial})
		}
		doc["tasks"], doc["matrix"] = ts, nonNil(cl)
		return writeJSON(w, doc)
	}
	p0 := func(format string, a ...any) { _, _ = fmt.Fprintf(w, format, a...) }
	target := "worker " + p.Worker
	switch p.Suite.Target() {
	case spec.TargetStage:
		target = "stage " + p.Suite.Stage.Value() + " (worker " + p.Worker + ")"
	case spec.TargetTask:
		target = "the whole blueprint (scopeMode: task)"
		if _, ok := f.Blueprint(); !ok {
			target = "the foreman (scopeMode: task)"
		}
	}
	p0("Suite %s (%s): %s\n", p.Suite.Name.Value(), p.Suite.Path, target)
	p0("\nConfigurations:\n")
	tw := tabwriter.NewWriter(w, 0, 4, 2, ' ', 0)
	for _, c := range models {
		for i, wm := range c.Workers {
			name := c.Configuration
			if i > 0 {
				name = ""
			}
			_, _ = fmt.Fprintf(tw, "  %s\t%s\t%s %s\t%s\n", name, wm.Worker, wm.Harness, wm.Model, wm.Source)
		}
		if len(c.Workers) == 0 {
			_, _ = fmt.Fprintf(tw, "  %s\t(no overrides)\n", c.Configuration)
		}
	}
	_ = tw.Flush()
	p0("\nTasks:\n")
	var tasks strings.Builder
	tw = tabwriter.NewWriter(&tasks, 0, 4, 2, ' ', 0)
	for _, t := range p.Tasks {
		var pins []string
		for _, pin := range t.StartingRepoRefs.Value() {
			ref := pin.Ref.Value()
			if len(ref) > 7 {
				ref = ref[:7]
			}
			pins = append(pins, pin.Owner.Value()+"/"+pin.Repo.Value()+"@"+ref)
		}
		extra := ""
		if g := gateNames(f, t); len(g) > 0 {
			extra = "gates answered: " + strings.Join(g, ", ")
		}
		_, _ = fmt.Fprintf(tw, "  %s\t%s\t%s\n", t.Slug, strings.Join(pins, ", "), extra)
	}
	_ = tw.Flush()
	for _, l := range strings.SplitAfter(tasks.String(), "\n") {
		if l != "" {
			p0("%s\n", strings.TrimRight(l, " \n"))
		}
	}
	if cm == "" {
		cm = "(backend default)"
	}
	if cr == "" {
		cr = "(no runner: trials cannot be judged)"
	}
	p0("\nJudges: correctness, sandboxed on %s (%s), %s (%s)", cr, crs, cm, cs)
	if len(scorers) > 0 {
		p0("; then %s", strings.Join(scorers, ", "))
	}
	p0("\n\nMatrix (%d trials):\n", len(cells))
	tw = tabwriter.NewWriter(w, 0, 4, 2, ' ', 0)
	for i, c := range cells {
		_, _ = fmt.Fprintf(tw, "  %d\t%s\t%s\t#%d\n", i+1, c.Configuration, c.Task.Slug, c.Trial)
	}
	_ = tw.Flush()
	p0("\n%d agent runs and at least %d judges; dry run: nothing was started\n", len(cells), judgeCount(p, len(cells)))
	return nil
}

func gateNames(f *spec.Factory, t *spec.BenchmarkTask) []string {
	var out []string
	for _, a := range f.TaskXFctl(t).GateAnswers {
		out = append(out, a.Gate)
	}
	return out
}

// benchView prints a line as each trial starts and ends, with the stage the
// running trial is in and the cost so far, from the engine's events.
type benchView struct {
	w     io.Writer
	p     *bench.Plan
	sub   *events.Subscription
	done  chan struct{}
	order map[string]int
	total int

	mu     sync.Mutex
	stage  map[string]string       // by run ID
	usage  map[string]events.Usage // run cost by run ID
	closed bool
}

func newBenchView(w io.Writer, p *bench.Plan, bus *events.Bus) *benchView {
	v := &benchView{w: w, p: p, done: make(chan struct{}), stage: map[string]string{}, usage: map[string]events.Usage{}}
	v.sub = bus.Subscribe(events.SubscribeOptions{Buffer: 1024, Lossy: true})
	go func() {
		defer close(v.done)
		for ev := range v.sub.C() {
			v.mu.Lock()
			switch d := ev.Data.(type) {
			case events.StageStartedData:
				v.stage[ev.RunID] = d.Stage
			case events.UsageData:
				v.usage[ev.RunID] = d.Usage
			case events.RunFinishedData:
				v.usage[ev.RunID] = d.Usage
			}
			v.mu.Unlock()
		}
	}()
	return v
}

func (v *benchView) begin(b *store.BenchRun, trials []*store.BenchTrial) {
	v.order, v.total = map[string]int{}, len(trials)
	for i, t := range trials {
		v.order[t.Key()] = i + 1
	}
	_, _ = fmt.Fprintf(v.w, "bench run %s: %s, %d trials\n", events.ShortID(b.ID), b.SuiteName, len(trials))
}

func (v *benchView) trial(u bench.TrialUpdate) {
	v.mu.Lock()
	defer v.mu.Unlock()
	t := u.Trial
	head := fmt.Sprintf("[%d/%d] %s · %s #%d", v.order[t.Key()], v.total, t.Configuration, t.Task, t.Trial)
	if !u.Done {
		_, _ = fmt.Fprintf(v.w, "%s: running\n", head)
		return
	}
	line := head + ": " + t.Status
	if c := u.Correctness; c != nil && !c.Errored() {
		line += fmt.Sprintf(" · correctness %s (%g): %s", c.Label, c.Score, oneLine(c.Reason, 100))
	}
	if t.Error != "" && (u.Correctness == nil || u.Correctness.Errored() || t.Status != store.TrialPassed) {
		line += " · " + oneLine(t.Error, 120)
	}
	if r := u.Run; r != nil {
		v.usage[r.ID] = r.Usage
		if s := v.stage[r.ID]; s != "" && t.Status == store.TrialIncomplete {
			line += " · at stage " + s
		}
		cost := r.Usage.CostText(2)
		if r.Usage.CostUnknown {
			cost = "cost unknown"
		}
		line += fmt.Sprintf(" · %s · run %s", cost, events.ShortID(r.ID))
	}
	_, _ = fmt.Fprintf(v.w, "%s (total %s)\n", line, v.spent().CostText(2))
}

// spent adds up the runs' usage. v.mu is held.
func (v *benchView) spent() events.Usage {
	var total events.Usage
	for _, u := range v.usage {
		total = total.Add(u)
	}
	return total
}

func (v *benchView) cost() events.Usage {
	v.mu.Lock()
	defer v.mu.Unlock()
	return v.spent()
}

func (v *benchView) close() {
	v.mu.Lock()
	if v.closed {
		v.mu.Unlock()
		return
	}
	v.closed = true
	v.mu.Unlock()
	v.sub.Close()
	<-v.done
}

// writeBenchResult prints the matrix of trial statuses and the counts.
func writeBenchResult(w io.Writer, p *bench.Plan, res *bench.Result, cost events.Usage) {
	by := map[string][]string{}
	for _, t := range res.Trials {
		k := t.Configuration + "/" + t.Task
		by[k] = append(by[k], t.Status)
	}
	_, _ = fmt.Fprintln(w)
	tw := tabwriter.NewWriter(w, 0, 4, 2, ' ', 0)
	_, _ = fmt.Fprintf(tw, "TASK\t%s\n", strings.ToUpper(strings.Join(p.Configurations, "\t")))
	for _, t := range p.Tasks {
		row := []string{t.Slug}
		for _, c := range p.Configurations {
			s := strings.Join(by[c+"/"+t.Slug], " ")
			if s == "" {
				s = "-"
			}
			row = append(row, s)
		}
		_, _ = fmt.Fprintln(tw, strings.Join(row, "\t"))
	}
	_ = tw.Flush()
	var parts []string
	for _, s := range []string{store.TrialPassed, store.TrialFailed, store.TrialIncomplete, store.TrialErrored, store.TrialPending} {
		if n := res.Counts[s]; n > 0 {
			parts = append(parts, fmt.Sprintf("%d %s", n, s))
		}
	}
	spent := cost.CostText(2)
	if cost.CostUnknown {
		spent = "cost unknown"
	}
	_, _ = fmt.Fprintf(w, "\n%d trials: %s · %s · bench run %s %s\n", len(res.Trials), strings.Join(parts, ", "), spent, events.ShortID(res.Bench.ID), res.Bench.Status)
}
