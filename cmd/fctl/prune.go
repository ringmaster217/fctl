package main

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/spf13/cobra"

	"github.com/ringmaster217/fctl/pkg/events"
	"github.com/ringmaster217/fctl/pkg/sandbox"
	"github.com/ringmaster217/fctl/pkg/store"
)

// defaultPruneAge is --older-than's default: a week.
const defaultPruneAge = 168 * time.Hour

type pruneFlags struct {
	olderThan   time.Duration
	status      []string
	volumesOnly bool
	dryRun      bool
	yes         bool
}

func newRunsPruneCmd(gf *globalFlags) *cobra.Command {
	var pf pruneFlags
	cmd := &cobra.Command{
		Use:   "prune",
		Short: "Remove old runs' volumes, records and artifacts",
		Long: `prune removes what stopped runs keep: the volumes that hold their
workspaces and saved agent sessions and, unless --volumes-only is given, their
records, events, scores and artifacts. A run is stopped when no fctl process
holds it: succeeded, failed, cancelled, or waiting at a gate. A pruned run
cannot be resumed.

It picks runs that ended more than --older-than ago (a week by default), of
the statuses --status lists (all stopped statuses by default). It never touches
a run a live fctl process holds.

It also removes orphans: containers, volumes and networks labelled with a run
this state directory has no record of (left by a crash, or by records already
pruned), created before the same cutoff, with no container still running.
Several state directories share one Docker daemon, so prune from the right
one, or use --dry-run first.

A benchmark trial's run keeps a summary on its trial, so fctl bench report
still works after its trials are pruned.

On a terminal, prune lists what it would remove and asks first. Elsewhere it
needs --yes. --dry-run only lists.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error { return runPrune(cmd, gf, pf) },
	}
	f := cmd.Flags()
	f.DurationVar(&pf.olderThan, "older-than", defaultPruneAge, "prune runs that ended at least this long ago")
	f.StringSliceVar(&pf.status, "status", nil, "prune only runs with these statuses: succeeded, failed, cancelled, awaiting_gate (repeatable or comma-separated)")
	f.BoolVar(&pf.volumesOnly, "volumes-only", false, "remove only the volumes, and keep the records and artifacts")
	f.BoolVar(&pf.dryRun, "dry-run", false, "list what would be removed, and remove nothing")
	f.BoolVar(&pf.yes, "yes", false, "do not ask before removing")
	return cmd
}

// prunedRun is one run prune picked.
type prunedRun struct {
	ID      string             `json:"id"`
	Status  store.Status       `json:"status"`
	Ended   time.Time          `json:"ended"`
	Bench   string             `json:"bench,omitempty"` // the trial's bench run
	Volumes []sandbox.Resource `json:"volumes"`
	Record  bool               `json:"record"` // the record and artifacts go too
}

// prunePlan is everything prune would remove.
type prunePlan struct {
	Cutoff  time.Time          `json:"cutoff"`
	DryRun  bool               `json:"dryRun"`
	Runs    []prunedRun        `json:"runs"`
	Orphans []sandbox.Resource `json:"orphans"`
	Removed bool               `json:"removed"`
}

func (p *prunePlan) volumes() int {
	n := 0
	for _, r := range p.Runs {
		n += len(r.Volumes)
	}
	return n
}

func (p *prunePlan) empty() bool { return len(p.Runs) == 0 && len(p.Orphans) == 0 }

// stoppedStatuses are what --status accepts.
var stoppedStatuses = []store.Status{store.StatusSucceeded, store.StatusFailed, store.StatusCancelled, store.StatusAwaitingGate}

func runPrune(cmd *cobra.Command, gf *globalFlags, pf pruneFlags) error {
	ctx := cmd.Context()
	var want []store.Status
	for _, s := range pf.status {
		st := store.Status(s)
		if !slices.Contains(stoppedStatuses, st) {
			return fmt.Errorf("--status %q: use succeeded, failed, cancelled or awaiting_gate (a running run is never pruned)", s)
		}
		want = append(want, st)
	}
	if pf.olderThan < 0 {
		return fmt.Errorf("--older-than %s: must not be negative", pf.olderThan)
	}
	st, err := openStore(ctx, gf)
	if err != nil {
		return err
	}
	defer func() { _ = st.Close() }()
	b, err := newBackend()
	if err != nil {
		return dockerErr(err)
	}
	if c, ok := b.(io.Closer); ok {
		defer func() { _ = c.Close() }()
	}
	lister, ok := b.(sandbox.Lister)
	if !ok {
		return errors.New("this sandbox backend cannot list its resources")
	}
	plan, err := planPrune(ctx, st, lister, pf, want)
	if err != nil {
		return err
	}
	out := cmd.OutOrStdout()
	jsonOut := gf.output == outputJSON
	if plan.empty() {
		if jsonOut {
			return writeJSON(out, plan)
		}
		_, _ = fmt.Fprintf(out, "Nothing to prune: no stopped run ended before %s, and no orphans.\n", plan.Cutoff.In(displayLoc).Format("2006-01-02 15:04"))
		return nil
	}
	if !jsonOut {
		writePrunePlan(out, plan)
	}
	if !pf.dryRun && !pf.yes {
		if err := confirmPrune(cmd, plan); err != nil {
			return err
		}
	}
	if !pf.dryRun {
		if err := doPrune(ctx, st, b, plan); err != nil {
			return err
		}
		plan.Removed = true
	}
	if jsonOut {
		return writeJSON(out, plan)
	}
	verb := "Would remove"
	if plan.Removed {
		verb = "Removed"
	}
	what := "records"
	if pf.volumesOnly {
		what = "volumes only"
	}
	_, _ = fmt.Fprintf(out, "%s %s (%s; %s) and %s.\n", verb, count(len(plan.Runs), "run", "runs"), count(plan.volumes(), "volume", "volumes"), what,
		count(len(plan.Orphans), "orphaned resource", "orphaned resources"))
	return nil
}

// planPrune picks the runs and orphans to remove.
func planPrune(ctx context.Context, st store.Store, lister sandbox.Lister, pf pruneFlags, want []store.Status) (*prunePlan, error) {
	plan := &prunePlan{Cutoff: now().Add(-pf.olderThan).UTC(), DryRun: pf.dryRun, Runs: []prunedRun{}, Orphans: []sandbox.Resource{}}
	runs, err := st.ListRuns(ctx, store.ListOptions{All: true})
	if err != nil {
		return nil, err
	}
	res, err := lister.Resources(ctx)
	if err != nil {
		return nil, err
	}
	byRun := map[string][]sandbox.Resource{}
	for _, r := range res {
		byRun[r.RunID] = append(byRun[r.RunID], r)
	}
	known := map[string]bool{}
	for _, r := range runs {
		known[r.ID] = true
		pid, err := st.LockHolder(ctx, r.ID)
		if err != nil {
			return nil, err
		}
		if pid != 0 {
			continue // live: never touched
		}
		status := r.Status
		if status == store.StatusRunning {
			// No process holds it: it was interrupted.
			status = store.StatusFailed
		}
		if len(want) > 0 && !slices.Contains(want, status) {
			continue
		}
		ended := r.EndedAt
		if ended.IsZero() {
			ended = r.StartedAt
		}
		if !ended.Before(plan.Cutoff) {
			continue
		}
		p := prunedRun{ID: r.ID, Status: status, Ended: ended, Record: !pf.volumesOnly, Volumes: []sandbox.Resource{}}
		if r.Bench != nil {
			p.Bench = r.Bench.BenchID
		}
		for _, x := range byRun[r.ID] {
			if x.Kind == sandbox.KindVolume {
				p.Volumes = append(p.Volumes, x)
			}
		}
		if p.Record || len(p.Volumes) > 0 {
			plan.Runs = append(plan.Runs, p)
		}
	}
	for id, rs := range byRun {
		if known[id] || id == "" {
			continue
		}
		if slices.ContainsFunc(rs, func(x sandbox.Resource) bool { return x.Running || !x.Created.Before(plan.Cutoff) }) {
			continue // something may still be using it
		}
		plan.Orphans = append(plan.Orphans, rs...)
	}
	slices.SortFunc(plan.Orphans, func(a, b sandbox.Resource) int {
		return strings.Compare(a.RunID+a.Kind+a.Name, b.RunID+b.Kind+b.Name)
	})
	return plan, nil
}

func writePrunePlan(w io.Writer, plan *prunePlan) {
	verb := "Would remove"
	if !plan.DryRun {
		verb = "Removing"
	}
	if len(plan.Runs) > 0 {
		_, _ = fmt.Fprintf(w, "%s %s that ended before %s:\n", verb, count(len(plan.Runs), "run", "runs"), plan.Cutoff.In(displayLoc).Format("2006-01-02 15:04"))
		tw := tabwriter.NewWriter(w, 0, 4, 2, ' ', 0)
		for _, r := range plan.Runs {
			what := count(len(r.Volumes), "volume", "volumes")
			if r.Record {
				what += ", record and artifacts"
			}
			if r.Bench != "" {
				what += " (trial of bench run " + events.ShortID(r.Bench) + ", summary kept)"
			}
			_, _ = fmt.Fprintf(tw, "  %s\t%s\t%s\t%s\n", events.ShortID(r.ID), r.Status, r.Ended.In(displayLoc).Format("2006-01-02 15:04"), what)
		}
		_ = tw.Flush()
	}
	if len(plan.Orphans) > 0 {
		_, _ = fmt.Fprintf(w, "%s %s (their run has no record here):\n", verb, count(len(plan.Orphans), "orphaned resource", "orphaned resources"))
		tw := tabwriter.NewWriter(w, 0, 4, 2, ' ', 0)
		for _, o := range plan.Orphans {
			_, _ = fmt.Fprintf(tw, "  %s\t%s\trun %s\n", o.Kind, o.Name, o.RunID)
		}
		_ = tw.Flush()
	}
}

// confirmPrune asks on a terminal before removing anything.
func confirmPrune(cmd *cobra.Command, plan *prunePlan) error {
	in := cmd.InOrStdin()
	if _, ok := terminalFd(in); !ok {
		return failed(errors.New("pass --yes to prune without a terminal, or --dry-run to only list"))
	}
	_, _ = fmt.Fprintf(cmd.ErrOrStderr(), "Remove %s and %s? [y/N] ", count(len(plan.Runs), "run", "runs"), count(len(plan.Orphans), "orphaned resource", "orphaned resources"))
	line, _ := bufio.NewReader(in).ReadString('\n')
	if a := strings.ToLower(strings.TrimSpace(line)); a != "y" && a != "yes" {
		return failed(errors.New("nothing was removed"))
	}
	return nil
}

// doPrune removes what plan lists. A run's lock is taken first, so a run
// resumed since planning is left alone.
func doPrune(ctx context.Context, st store.Store, b sandbox.Backend, plan *prunePlan) error {
	var errs []error
	for _, r := range plan.Runs {
		unlock, err := st.Lock(ctx, r.ID)
		if err != nil {
			errs = append(errs, fmt.Errorf("run %s: %w", events.ShortID(r.ID), err))
			continue
		}
		// The lock is held through DeleteRun, which removes the lock file
		// with the run directory; the open descriptor keeps the flock.
		err = b.Sweep(ctx, r.ID)
		if err == nil && r.Record {
			err = st.DeleteRun(ctx, r.ID)
		}
		_ = unlock()
		if err != nil {
			errs = append(errs, fmt.Errorf("run %s: %w", events.ShortID(r.ID), err))
		}
	}
	seen := map[string]bool{}
	for _, o := range plan.Orphans {
		if seen[o.RunID] {
			continue
		}
		seen[o.RunID] = true
		if err := b.Sweep(ctx, o.RunID); err != nil {
			errs = append(errs, fmt.Errorf("orphans of run %s: %w", o.RunID, err))
		}
	}
	return errors.Join(errs...)
}

// count is "1 run" or "2 runs".
func count(n int, one, many string) string {
	if n == 1 {
		return "1 " + one
	}
	return fmt.Sprintf("%d %s", n, many)
}
