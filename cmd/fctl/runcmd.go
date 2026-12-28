package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/spf13/cobra"

	"github.com/ringmaster217/fctl/pkg/auth"
	"github.com/ringmaster217/fctl/pkg/engine"
	"github.com/ringmaster217/fctl/pkg/events"
	"github.com/ringmaster217/fctl/pkg/fault"
	"github.com/ringmaster217/fctl/pkg/forge"
	"github.com/ringmaster217/fctl/pkg/harness"
	hcc "github.com/ringmaster217/fctl/pkg/harness/claudecode"
	"github.com/ringmaster217/fctl/pkg/llm"
	"github.com/ringmaster217/fctl/pkg/store"
	"github.com/ringmaster217/fctl/pkg/store/sqlite"
)

// exitInterrupted is fctl run's exit code after Ctrl-C (the shell's SIGINT
// convention).
const exitInterrupted = 130

// taskRunner runs one task; *engine.Engine is the real one.
type taskRunner interface {
	Run(ctx context.Context, req engine.TaskRequest) (*store.Run, error)
	Resume(ctx context.Context, runID string, opts engine.ResumeOptions) (*store.Run, error)
	Cancel(ctx context.Context, runID string) (*store.Run, error)
}

// newTaskRunner builds the engine with Docker, the store under the state
// directory, the secrets chain and the GitHub token. Tests replace it.
var newTaskRunner = func(ctx context.Context, gf *globalFlags, bus *events.Bus, diag io.Writer, gates engine.GateResponder) (taskRunner, func(), error) {
	dir, err := stateDir(gf)
	if err != nil {
		return nil, nil, err
	}
	st, err := sqlite.Open(ctx, dir)
	if err != nil {
		return nil, nil, err
	}
	b, err := newBackend()
	if err != nil {
		_ = st.Close()
		return nil, nil, failed(dockerErr(err))
	}
	cleanup := func() {
		_ = st.Close()
		if c, ok := b.(io.Closer); ok {
			_ = c.Close()
		}
	}
	// Runs whose fctl died: mark them failed and remove their containers
	// and workspaces, keeping their sessions for fctl runs resume.
	_, _ = engine.RecoverOrphans(ctx, st, b, func(o *store.Run) {
		_, _ = fmt.Fprintf(diag, "fctl: run %s was interrupted; removing its sandbox (resume it with: fctl runs resume %s)\n", events.ShortID(o.ID), events.ShortID(o.ID))
	})
	reg := harness.NewRegistry()
	if err := reg.Register(hcc.New()); err != nil {
		cleanup()
		return nil, nil, err
	}
	chain, err := secretsChain(gf)
	if err != nil {
		cleanup()
		return nil, nil, err
	}
	gh, _, err := githubToken(gf)
	if err != nil {
		cleanup()
		return nil, nil, err
	}
	var fg forge.Forge
	if gh != "" {
		if fg, err = newForge(gh); err != nil {
			cleanup()
			return nil, nil, err
		}
	}
	e := &engine.Engine{
		Backend: b, Harnesses: reg, Store: st, Secrets: chain, Bus: bus, Forge: fg, GitHubToken: gh, Gates: gates,
		Model: func(ctx context.Context, req engine.ModelRequest) (llm.Completer, error) {
			return startModel(ctx, b, req.Runner, req.RunID, req.Token, chain, req.Egress)
		},
	}
	return e, cleanup, nil
}

type runFlags struct {
	file        string
	worker      string
	deliver     string
	pr          string
	out         string
	timeout     time.Duration
	keepSandbox bool
	noScore     bool
	stage       string
	startAt     string
	skip        []string
	issue       string
}

func newRunCmd(gf *globalFlags) *cobra.Command {
	var rf runFlags
	cmd := &cobra.Command{
		Use:   `run ["task" | -]`,
		Short: "Run a task with the factory's foreman (or --worker) in a sandbox",
		Long: `run gives a task to the factory's foreman, or to the worker named with --worker,
and runs it in a Docker sandbox: preflight (tokens, permissions, secrets),
clone, setup, the agent, commit, and delivery. See fctl docs run.

The task is the argument, the contents of --file, or standard input when it is
not a terminal (or when the argument is -). With --issue it is a GitHub issue
of one of the factory's repositories instead, and fctl reports back on the
issue (fctl docs backlog). A factory with a blueprint walks
it from start to end; --worker runs that one worker alone instead. When a gate
opens, fctl asks on the terminal; with no terminal the run stops, waiting for
the answer, and fctl exits 3 (answer with fctl runs resume <id> --answer).

The delivery mode comes from --deliver, the worker's x-fctl.delivery, the
factory's x-fctl.delivery.default, or draft-pr: report stores the agent's
summary; local exports a git bundle and patches to --out (default
./fctl-<run id>/); draft-pr and pr push a branch and open a pull request;
update-pr pushes to the pull request named with --pr.

On a terminal a status line shows the phase, the tool in use, the elapsed time
and the tokens and cost so far. Otherwise run prints one line per event, and
with --output json one JSON event per line, then a summary object. The first
Ctrl-C stops the run and removes its sandbox; a second exits at once.

When the factory has scorers, a run that succeeded or failed is scored
afterwards (each scorer's samplingRate applies), and each verdict is shown as
it lands; --no-score skips it. Scoring never changes the run's status or exit
code; fctl score scores a saved run again (fctl docs scoring).

Exit codes: 0 succeeded, 1 the run failed (or the factory is invalid, or
preflight failed), 2 usage or internal error, 130 interrupted.`,
		Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error { return runTask(cmd, gf, rf, args) },
	}
	f := cmd.Flags()
	f.StringVar(&rf.file, "file", "", "read the task from this file")
	f.StringVar(&rf.issue, "issue", "", "run this GitHub issue (number, owner/name#123 or URL)")
	f.StringVar(&rf.worker, "worker", "", "run this worker instead of the foreman")
	f.StringVar(&rf.deliver, "deliver", "", "delivery mode: report, local, draft-pr, pr or update-pr")
	f.StringVar(&rf.pr, "pr", "", "the pull request for --deliver update-pr (number, owner/name#123 or URL)")
	f.StringVar(&rf.out, "out", "", "where local delivery writes the bundle and patches (default ./fctl-<run id>/)")
	f.DurationVar(&rf.timeout, "timeout", engine.DefaultTimeout, "stop the run after this long")
	f.BoolVar(&rf.keepSandbox, "keep-sandbox", false, "keep the run's volumes (containers are always removed)")
	f.BoolVar(&rf.noScore, "no-score", false, "skip the automatic scoring pass after the run")
	f.StringVar(&rf.stage, "stage", "", "run one blueprint stage alone, with its gates")
	f.StringVar(&rf.startAt, "start-at", "", "start the blueprint walk at this stage")
	f.StringSliceVar(&rf.skip, "skip", nil, "record these blueprint stages as skipped when the walk reaches them (repeatable, or comma-separated)")
	return cmd
}

// readTask returns the task and where it came from.
func readTask(cmd *cobra.Command, file string, args []string) (string, string, error) {
	in := cmd.InOrStdin()
	_, stdinTTY := terminalFd(in)
	var task, src string
	switch {
	case file != "" && len(args) > 0:
		return "", "", errors.New("give the task as an argument or with --file, not both")
	case file != "":
		b, err := os.ReadFile(file)
		if err != nil {
			return "", "", err
		}
		task, src = string(b), "file "+file
	case len(args) == 1 && args[0] == "-":
		b, err := io.ReadAll(in)
		if err != nil {
			return "", "", err
		}
		task, src = string(b), "stdin"
	case len(args) == 1:
		task, src = args[0], "argument"
	case !stdinTTY:
		b, err := io.ReadAll(in)
		if err != nil {
			return "", "", err
		}
		task, src = string(b), "stdin"
	default:
		return "", "", errors.New(`give a task: fctl run "fix the flaky test", --file task.md, or pipe it in`)
	}
	if strings.TrimSpace(task) == "" {
		return "", "", fmt.Errorf("the task (from %s) is empty", src)
	}
	return strings.TrimSpace(task), src, nil
}

func runTask(cmd *cobra.Command, gf *globalFlags, rf runFlags, args []string) error {
	var task, src string
	var err error
	if rf.issue == "" {
		if task, src, err = readTask(cmd, rf.file, args); err != nil {
			return err
		}
	} else if rf.file != "" || len(args) > 0 || rf.pr != "" {
		return errors.New("--issue is the task: it cannot be used with a task argument, --file or --pr")
	}
	cwd, err := os.Getwd()
	if err != nil {
		return err
	}
	dir, err := resolveFactoryDir(gf.factory, cwd)
	if err != nil {
		return err
	}
	req := engine.TaskRequest{
		FactoryDir: dir, Task: task, TaskSource: src, Worker: rf.worker, Deliver: rf.deliver, PR: rf.pr,
		OutDir: rf.out, Timeout: rf.timeout, KeepSandbox: rf.keepSandbox, NoScore: rf.noScore, Stage: rf.stage, StartAt: rf.startAt, Skip: rf.skip,
	}
	if rf.issue != "" {
		if err := issueRequest(cmd.Context(), gf, dir, rf.issue, &req); err != nil {
			var ife *engine.InvalidFactoryError
			if errors.As(err, &ife) {
				return runResult(gf, cmd.OutOrStdout(), cmd.ErrOrStderr(), nil, err)
			}
			return err
		}
	}
	return drive(cmd, gf, func(ctx context.Context, runner taskRunner) (*store.Run, error) {
		return runner.Run(ctx, req)
	})
}

// drive runs a run in the foreground, as fctl run and fctl runs resume do:
// Ctrl-C stops it, gates are asked on the terminal when there is one, the
// live, line or JSON view shows its events, and the outcome maps to an exit
// code.
func drive(cmd *cobra.Command, gf *globalFlags, start func(ctx context.Context, runner taskRunner) (*store.Run, error)) error {
	rec, runErr, err := driveRun(cmd, gf, true, start)
	if err != nil {
		return err
	}
	return runResult(gf, cmd.OutOrStdout(), cmd.ErrOrStderr(), rec, runErr)
}

// driveRun is drive without the outcome: it returns the run record and the
// run's error for the caller to judge. err is set when no run was tried.
// Without askGates, a run pauses at its first open gate.
func driveRun(cmd *cobra.Command, gf *globalFlags, askGates bool, start func(ctx context.Context, runner taskRunner) (*store.Run, error)) (rec *store.Run, runErr, err error) {
	stdout, stderr := cmd.OutOrStdout(), cmd.ErrOrStderr()

	ctx, cancel := context.WithCancel(cmd.Context())
	defer cancel()
	sig := make(chan os.Signal, 2)
	signal.Notify(sig, os.Interrupt, syscall.SIGTERM)
	defer signal.Stop(sig)
	go func() {
		select {
		case <-sig:
		case <-ctx.Done():
			return
		}
		_, _ = fmt.Fprintln(stderr, "\nfctl: stopping the run and removing its sandbox (Ctrl-C again to quit now)")
		cancel()
		<-sig
		os.Exit(exitInterrupted)
	}()

	// Gates are asked on the terminal when there is one; otherwise the run
	// pauses at its first open gate.
	var gates engine.GateResponder
	var tg *termGates
	_, inTTY := terminalFd(cmd.InOrStdin())
	if _, errTTY := terminalFd(stderr); askGates && inTTY && errTTY && gf.output != outputJSON {
		tg = newTermGates(cmd.InOrStdin(), stderr)
		dir, err := stateDir(gf)
		if err != nil {
			return nil, nil, err
		}
		tg.runsDir = filepath.Join(dir, "runs")
		gates = tg
	}
	bus := events.NewBus()
	runner, cleanup, err := newTaskRunner(ctx, gf, bus, stderr, gates)
	if err != nil {
		return nil, nil, err
	}
	defer cleanup()

	var v view
	lossy := false
	if gf.output == outputJSON {
		v = &jsonView{w: stdout}
	} else if _, tty := terminalFd(stderr); tty {
		lv := newLiveView(stderr, time.Now)
		if tg != nil {
			tg.hold = lv.hold
		}
		v, lossy = lv, true
	} else {
		v = &lineView{w: stderr}
	}
	sub := bus.Subscribe(events.SubscribeOptions{Buffer: 256, Lossy: lossy})
	viewDone := make(chan struct{})
	go func() {
		defer close(viewDone)
		for ev := range sub.C() {
			v.event(ev)
		}
	}()

	rec, runErr = start(ctx, runner)
	bus.Close()
	<-viewDone
	v.done()
	return rec, runErr, nil
}

// runSummary is the last line of --output json.
type runSummary struct {
	V      int         `json:"v"`
	Type   string      `json:"type"`
	OK     bool        `json:"ok"`
	Run    *store.Run  `json:"run,omitempty"`
	Error  string      `json:"error,omitempty"`
	Reason string      `json:"reason,omitempty"` // a failed run's reason, or an environment error's code
	Hint   string      `json:"hint,omitempty"`
	Docs   string      `json:"docs,omitempty"`
	Checks auth.Report `json:"checks,omitempty"`
}

// runResult prints the outcome and maps it to an exit code.
func runResult(gf *globalFlags, stdout, stderr io.Writer, rec *store.Run, err error) error {
	var ife *engine.InvalidFactoryError
	var pe *engine.PreflightError
	jsonOut := gf.output == outputJSON
	if jsonOut {
		s := runSummary{V: events.Version, Type: "run.summary", OK: err == nil, Run: rec}
		if err != nil {
			s.Error = fault.Clean(err.Error())
			if f, ok := fault.Of(err); ok {
				s.Reason, s.Hint, s.Docs = f.Code, f.Hint, fault.Docs(f.Code)
			} else if rec != nil && rec.Reason != "" {
				fillHint(rec)
				s.Reason, s.Hint, s.Docs = rec.Reason, rec.Hint, rec.Docs
			}
		}
		if errors.As(err, &pe) {
			s.Checks = pe.Report
		}
		b, mErr := json.Marshal(s)
		if mErr != nil {
			return mErr
		}
		_, _ = fmt.Fprintf(stdout, "%s\n", b)
	}
	switch {
	case err == nil:
		if !jsonOut {
			writeOutcome(stdout, rec)
		}
		return nil
	case errors.As(err, &ife):
		if !jsonOut {
			if werr := writeReportText(stderr, ife.Result, false); werr != nil {
				return werr
			}
		}
		return invalidFactoryReported()
	case errors.As(err, &pe):
		if !jsonOut {
			_, _ = fmt.Fprintln(stderr, "fctl: preflight failed; nothing was started:")
			writeReport(stderr, pe.Report)
		}
		return failed(errReported)
	case errors.Is(err, engine.ErrUsage):
		return err
	case errors.Is(err, engine.ErrNotResumable), errors.Is(err, engine.ErrFactoryChanged):
		return failed(err)
	case rec == nil:
		return err
	case rec.Status == store.StatusAwaitingGate:
		if !jsonOut {
			_, _ = fmt.Fprintf(stderr, "fctl: run %s is waiting for an answer to gate %s of stage %s\n", events.ShortID(rec.ID), rec.Gate, rec.Stage)
			_, _ = fmt.Fprintf(stderr, "fctl: answer it with: fctl runs resume %s --answer \"...\" (or --answer-file <path>)\n", events.ShortID(rec.ID))
		}
		return exitStatus(exitPaused)
	case rec.Status == store.StatusCancelled:
		if !jsonOut {
			_, _ = fmt.Fprintf(stderr, "fctl: run %s was cancelled\n", events.ShortID(rec.ID))
		}
		return exitStatus(exitInterrupted)
	}
	if !jsonOut {
		writeOutcome(stdout, rec)
		_, _ = fmt.Fprintf(stderr, "fctl: run %s failed (%s): %s\n", events.ShortID(rec.ID), rec.Reason, rec.Error)
		if h := runHintLine(rec); h != "" {
			_, _ = fmt.Fprintf(stderr, "fctl: hint: %s\n", h)
		}
		_, _ = fmt.Fprintf(stderr, "fctl: see `fctl runs show %s` and `fctl runs logs %s`\n", events.ShortID(rec.ID), events.ShortID(rec.ID))
	}
	return failed(errReported)
}
