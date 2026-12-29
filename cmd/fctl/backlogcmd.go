package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"text/tabwriter"
	"time"
	"unicode"

	"github.com/spf13/cobra"

	"github.com/ringmaster217/fctl/pkg/backlog"
	"github.com/ringmaster217/fctl/pkg/engine"
	"github.com/ringmaster217/fctl/pkg/events"
	"github.com/ringmaster217/fctl/pkg/fault"
	"github.com/ringmaster217/fctl/pkg/forge"
	"github.com/ringmaster217/fctl/pkg/store"
	"github.com/ringmaster217/fctl/pkg/store/sqlite"
	"github.com/ringmaster217/fctl/pkg/validate"
)

// issueBacklog is a factory's backlog on GitHub.
type issueBacklog struct {
	dir   string
	repos []backlog.Repo
	label string
	forge forge.Forge
}

// openBacklog reads the factory in dir and signs in to GitHub. An invalid
// factory is an *engine.InvalidFactoryError.
func openBacklog(gf *globalFlags, dir string) (*issueBacklog, error) {
	res, err := validate.Run(dir)
	if err != nil {
		return nil, err
	}
	if res.Summary.Errors > 0 {
		return nil, &engine.InvalidFactoryError{Result: res}
	}
	b := &issueBacklog{dir: dir, label: res.Factory.XFctl().Label()}
	for _, r := range res.Factory.Manifest().Repositories.Value() {
		b.repos = append(b.repos, backlog.Repo{Owner: r.Owner.Value(), Name: r.Name.Value()})
	}
	token, _, err := githubToken(gf)
	if err != nil {
		return nil, err
	}
	if token == "" {
		return nil, failed(fault.New(fault.GitHubTokenMissing, forge.TokenMissingHint, errors.New("reading issues needs a GitHub token")))
	}
	if b.forge, err = newForge(token); err != nil {
		return nil, err
	}
	return b, nil
}

// task fills req with the issue's task.
func (b *issueBacklog) task(ctx context.Context, i forge.Issue, req *engine.TaskRequest) error {
	task, err := backlog.Task(ctx, b.forge, i)
	if err != nil {
		return err
	}
	ref := &store.IssueRef{Owner: i.Owner, Name: i.Name, Number: i.Number, URL: i.URL, Label: b.label}
	req.Task, req.TaskSource, req.Issue = task, "issue "+ref.String(), ref
	return nil
}

// issueRequest fills req for fctl run --issue.
func issueRequest(ctx context.Context, gf *globalFlags, dir, arg string, req *engine.TaskRequest) error {
	ref, err := backlog.ParseRef(arg)
	if err != nil {
		return err
	}
	b, err := openBacklog(gf, dir)
	if err != nil {
		return err
	}
	if ref, err = ref.Resolve(b.repos); err != nil {
		return err
	}
	i, err := b.forge.Issue(ctx, ref.Owner, ref.Name, ref.Number)
	if err != nil {
		return failed(err)
	}
	switch s := backlog.StatusOf(b.label, i.Labels); {
	case i.PullRequest:
		return failed(fmt.Errorf("%s is a pull request, not an issue", ref))
	case i.State != "open":
		return failed(fmt.Errorf("issue %s is %s", ref, i.State))
	case s == backlog.Running || s == backlog.Waiting:
		return failed(fmt.Errorf("issue %s is %s: a run has it; remove the %s label to start another", ref, s, backlog.StatusLabel(b.label, s)))
	}
	return b.task(ctx, i, req)
}

func newBacklogCmd(gf *globalFlags) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "backlog",
		Short: "Work GitHub issues of the factory's repositories as a task backlog",
		Long: `backlog treats the open issues that carry the factory's backlog label
(x-fctl.backlog.label, default fctl) as a queue of tasks. See fctl docs backlog.`,
	}
	cmd.AddCommand(newBacklogListCmd(gf), newBacklogRunCmd(gf))
	return cmd
}

// backlogIn opens the backlog of the factory the command runs on.
func backlogIn(cmd *cobra.Command, gf *globalFlags) (*issueBacklog, error) {
	cwd, err := os.Getwd()
	if err != nil {
		return nil, err
	}
	dir, err := resolveFactoryDir(gf.factory, cwd)
	if err != nil {
		return nil, err
	}
	b, err := openBacklog(gf, dir)
	var ife *engine.InvalidFactoryError
	if errors.As(err, &ife) {
		return nil, runResult(gf, cmd.OutOrStdout(), cmd.ErrOrStderr(), nil, err)
	}
	return b, err
}

// plain drops control characters, which an issue title could use to drive
// the terminal.
func plain(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return -1
		}
		return r
	}, s)
}

func newBacklogListCmd(gf *globalFlags) *cobra.Command {
	var all bool
	cmd := &cobra.Command{
		Use:   "list",
		Short: "List the backlog's ready, blocked and waiting issues, oldest first",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			b, err := backlogIn(cmd, gf)
			if err != nil {
				return err
			}
			items, err := backlog.List(cmd.Context(), b.forge, b.repos, b.label)
			if err != nil {
				return failed(err)
			}
			shown := []backlog.Item{}
			for _, i := range items {
				if all || i.Status == backlog.Ready || i.Status == backlog.Blocked || i.Status == backlog.Waiting {
					shown = append(shown, i)
				}
			}
			out := cmd.OutOrStdout()
			if gf.output == outputJSON {
				return json.NewEncoder(out).Encode(struct {
					Label  string         `json:"label"`
					Issues []backlog.Item `json:"issues"`
				}{b.label, shown})
			}
			if len(shown) == 0 {
				_, err := fmt.Fprintf(out, "no issues to list: label an open issue %q\n", b.label)
				return err
			}
			w := tabwriter.NewWriter(out, 0, 4, 2, ' ', 0)
			_, _ = fmt.Fprintln(w, "ISSUE\tSTATUS\tTITLE")
			for _, i := range shown {
				_, _ = fmt.Fprintf(w, "%s\t%s\t%s\n", i.Ref(), i.Status, oneLine(plain(i.Issue.Title), 80))
			}
			return w.Flush()
		},
	}
	cmd.Flags().BoolVar(&all, "all", false, "list running, done and failed issues too")
	return cmd
}

// minPollInterval keeps fctl backlog run --watch from spending the token's
// API rate limit.
const minPollInterval = 10 * time.Second

func newBacklogRunCmd(gf *globalFlags) *cobra.Command {
	var opts backlogRunOptions
	cmd := &cobra.Command{
		Use:   "run",
		Short: "Resume answered runs and work ready issues one at a time",
		Long: `run first marks issues failed whose run on this machine died, then resumes the
runs waiting at a gate that has a /fctl reply on its issue, then runs the ready
issues, oldest first. An issue that an open issue blocks is not ready. It never asks a gate on the terminal: it posts the
question on the issue. Then it exits. See fctl docs backlog.

With --watch it does not exit: it waits --interval and starts over, until
Ctrl-C or until it has started --limit runs. A GitHub error while reading the
backlog that may pass, such as a network failure, is tried again at the next
check.

A failed run does not stop it. A failed preflight, an invalid factory, a
rejected token, a rate limit on a run or Ctrl-C does.

Exit codes: 0 every run succeeded or is waiting at a gate, 1 a run failed, 2
usage or internal error, 130 interrupted.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			switch {
			case opts.limit < 0:
				return errors.New("--limit must not be negative")
			case !opts.watch && cmd.Flags().Changed("interval"):
				return errors.New("--interval needs --watch")
			case opts.interval < minPollInterval:
				return fmt.Errorf("--interval must be at least %s", minPollInterval)
			}
			b, err := backlogIn(cmd, gf)
			if err != nil {
				return err
			}
			return b.work(cmd, gf, opts)
		},
	}
	cmd.Flags().IntVar(&opts.limit, "limit", 0, "start at most this many runs (0: no limit)")
	cmd.Flags().StringVar(&opts.deliver, "deliver", "", "delivery mode for new runs: report, local, draft-pr or pr")
	cmd.Flags().BoolVar(&opts.watch, "watch", false, "keep checking the backlog for ready issues and gate replies")
	cmd.Flags().DurationVar(&opts.interval, "interval", 5*time.Minute, "with --watch, how long to wait between checks")
	return cmd
}

// localRuns are this machine's runs for issues: the latest of each, by
// "owner/name#n".
func localRuns(ctx context.Context, st store.Store) (map[string]*store.Run, error) {
	runs, err := st.ListRuns(ctx, store.ListOptions{})
	if err != nil {
		return nil, err
	}
	out := map[string]*store.Run{}
	for _, r := range runs { // newest first
		if r.Issue == nil {
			continue
		}
		if k := strings.ToLower(r.Issue.String()); out[k] == nil {
			out[k] = r
		}
	}
	return out, nil
}

// waitingReply is a waiting run and the reply to its gate.
type waitingReply struct {
	run  *store.Run
	text string
}

// sync marks the issues of dead runs failed and returns the waiting runs
// that have a reply, oldest issue first.
func (b *issueBacklog) sync(cmd *cobra.Command, gf *globalFlags, items []backlog.Item) ([]waitingReply, error) {
	ctx := cmd.Context()
	dir, err := stateDir(gf)
	if err != nil {
		return nil, err
	}
	st, err := sqlite.Open(ctx, dir)
	if err != nil {
		return nil, err
	}
	defer func() { _ = st.Close() }()
	runs, err := localRuns(ctx, st)
	if err != nil {
		return nil, err
	}
	var out []waitingReply
	for _, it := range items {
		ref := it.Ref()
		r := runs[strings.ToLower(ref.String())]
		if r == nil {
			continue // another machine's run, or none
		}
		switch {
		case it.Status == backlog.Running:
			pid, err := st.LockHolder(ctx, r.ID)
			if err != nil {
				return nil, err
			}
			if pid != 0 || (r.Status != store.StatusRunning && r.Status != store.StatusFailed) {
				continue
			}
			_, _ = fmt.Fprintf(cmd.ErrOrStderr(), "fctl: run %s of %s was interrupted; marking the issue failed\n", events.ShortID(r.ID), ref)
			err = backlog.SetStatus(ctx, b.forge, ref, b.label, backlog.Failed)
			if err == nil {
				err = b.forge.CreateIssueComment(ctx, ref.Owner, ref.Name, ref.Number, backlog.FailedComment(backlog.Source{RunID: r.ID, Stage: r.Stage}, b.label, store.ReasonInterrupted,
					"", "Continue it with `fctl runs resume "+events.ShortID(r.ID)+"`."))
			}
			if err != nil {
				return nil, errPoll{failed(err)}
			}
		case it.Status == backlog.Waiting && r.Status == store.StatusAwaitingGate:
			evs, err := st.Events(ctx, r.ID, 0)
			if err != nil {
				return nil, err
			}
			attempt := 0
			for _, ev := range evs {
				if d, ok := ev.Data.(events.GateData); ok && ev.Type == events.GateOpened && d.Gate == r.Gate {
					attempt = d.Attempt
				}
			}
			text, ok, err := backlog.Reply(ctx, b.forge, ref, r.ID, r.Gate, attempt)
			if err != nil {
				return nil, errPoll{failed(err)}
			}
			if ok {
				out = append(out, waitingReply{run: r, text: text})
			}
		}
	}
	return out, nil
}

// errStop ends fctl backlog run early with the error it carries.
type errStop struct{ err error }

func (e errStop) Error() string { return e.err.Error() }
func (e errStop) Unwrap() error { return e.err }

// errPoll is a failure to read the backlog from GitHub. --watch tries again
// after one that carries no fault code.
type errPoll struct{ err error }

func (e errPoll) Error() string { return e.err.Error() }
func (e errPoll) Unwrap() error { return e.err }

// pollWait waits d between two checks of the backlog. It returns an error if
// Ctrl-C or SIGTERM ends the wait. The signals are caught only while it
// waits, so a run handles its own. Tests replace it.
var pollWait = func(ctx context.Context, d time.Duration) error {
	ctx, stop := signal.NotifyContext(ctx, os.Interrupt, syscall.SIGTERM)
	defer stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(d):
		return nil
	}
}

// backlogRunOptions are the flags of fctl backlog run.
type backlogRunOptions struct {
	limit    int
	deliver  string
	watch    bool
	interval time.Duration
}

// backlogWork is what one fctl backlog run keeps between its passes over the
// backlog.
type backlogWork struct {
	backlogRunOptions
	started   int
	anyFailed bool
	skipped   map[string]bool // waiting runs that cannot be resumed, by ID
}

func (w *backlogWork) full() bool { return w.limit > 0 && w.started >= w.limit }

// work does fctl backlog run.
func (b *issueBacklog) work(cmd *cobra.Command, gf *globalFlags, opts backlogRunOptions) error {
	stderr := cmd.ErrOrStderr()
	w := &backlogWork{backlogRunOptions: opts, skipped: map[string]bool{}}
	every := shortDuration(w.interval)
	idle := false // the waiting message is printed and nothing has run since
	for {
		before := w.started
		err := b.pass(cmd, gf, w)
		if w.started > before {
			idle = false
		}
		var poll errPoll
		var stop errStop
		switch {
		case errors.As(err, &stop):
			return stop.err
		case errors.As(err, &poll):
			if _, classified := fault.Of(poll.err); !w.watch || classified {
				return poll.err
			}
			_, _ = fmt.Fprintf(stderr, "fctl: warning: %s; trying again in %s\n", fault.Clean(poll.Error()), every)
		case err != nil:
			return err
		}
		if !w.watch || w.full() {
			break
		}
		if err == nil && !idle {
			_, _ = fmt.Fprintf(stderr, "fctl: waiting for issues (checking every %s)\n", every)
			idle = true
		}
		if err := pollWait(cmd.Context(), w.interval); err != nil {
			return exitStatus(exitInterrupted)
		}
	}
	if w.started == 0 {
		_, _ = fmt.Fprintln(stderr, "fctl: nothing to run")
	}
	if w.anyFailed {
		return failed(errReported)
	}
	return nil
}

// shortDuration is d without its zero units: 5m, not 5m0s.
func shortDuration(d time.Duration) string {
	s := d.String()
	if strings.HasSuffix(s, "m0s") {
		s = strings.TrimSuffix(s, "0s")
	}
	if strings.HasSuffix(s, "h0m") {
		s = strings.TrimSuffix(s, "0m")
	}
	return s
}

// pass reads the backlog once, resumes the runs that have a reply and runs
// the ready issues.
func (b *issueBacklog) pass(cmd *cobra.Command, gf *globalFlags, w *backlogWork) error {
	ctx := cmd.Context()
	items, err := backlog.List(ctx, b.forge, b.repos, b.label)
	if err != nil {
		return errPoll{failed(err)}
	}
	replies, err := b.sync(cmd, gf, items)
	if err != nil {
		return err
	}
	stderr := cmd.ErrOrStderr()

	// one runs one run and judges whether to go on.
	one := func(start func(context.Context, taskRunner) (*store.Run, error)) error {
		rec, runErr, err := driveRun(cmd, gf, false, start)
		if err != nil {
			return errStop{err}
		}
		if errors.Is(runErr, engine.ErrFactoryChanged) || errors.Is(runErr, engine.ErrNotResumable) {
			_, _ = fmt.Fprintf(stderr, "fctl: skipped: %v\n", runErr)
			return nil
		}
		w.started++
		res := runResult(gf, cmd.OutOrStdout(), stderr, rec, runErr)
		switch {
		case res == nil || (rec != nil && rec.Status == store.StatusAwaitingGate):
			return nil
		case rec == nil || rec.Status == store.StatusCancelled || rec.Reason == engine.ReasonAuth || rec.Reason == engine.ReasonRateLimit:
			return errStop{res}
		}
		w.anyFailed = true
		return nil
	}

	for _, r := range replies {
		if w.full() {
			break
		}
		if w.skipped[r.run.ID] {
			continue
		}
		if err := one(func(ctx context.Context, runner taskRunner) (*store.Run, error) {
			rec, err := runner.Resume(ctx, r.run.ID, engine.ResumeOptions{Answer: &engine.Answer{Text: r.text, Source: events.AnswerIssue}})
			if errors.Is(err, engine.ErrFactoryChanged) || errors.Is(err, engine.ErrNotResumable) {
				w.skipped[r.run.ID] = true
			}
			return rec, err
		}); err != nil {
			return err
		}
	}
	for _, it := range items {
		if w.full() {
			break
		}
		if it.Status != backlog.Ready {
			continue
		}
		req := engine.TaskRequest{FactoryDir: b.dir, Deliver: w.deliver}
		if err := b.task(ctx, it.Issue, &req); err != nil {
			return errPoll{failed(err)}
		}
		_, _ = fmt.Fprintf(stderr, "fctl: issue %s: %s\n", it.Ref(), oneLine(plain(it.Issue.Title), 80))
		if err := one(func(ctx context.Context, runner taskRunner) (*store.Run, error) { return runner.Run(ctx, req) }); err != nil {
			return err
		}
	}
	return nil
}
