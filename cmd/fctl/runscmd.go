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
	"github.com/ringmaster217/fctl/pkg/store"
	"github.com/ringmaster217/fctl/pkg/store/sqlite"
)

// displayLoc is the time zone runs are shown in. Tests set UTC.
var displayLoc = time.Local

// followInterval is how often runs logs -f polls the store.
var followInterval = 500 * time.Millisecond

func openStore(ctx context.Context, gf *globalFlags) (store.Store, error) {
	dir, err := stateDir(gf)
	if err != nil {
		return nil, err
	}
	return sqlite.Open(ctx, dir)
}

// findRun looks a run up by unique ID prefix.
func findRun(ctx context.Context, st store.Store, id string) (*store.Run, error) {
	rec, err := st.FindRun(ctx, id)
	switch {
	case errors.Is(err, events.ErrNoRun), errors.Is(err, store.ErrNotFound):
		return nil, failed(fmt.Errorf("no run %q (fctl runs list shows them)", id))
	case errors.Is(err, events.ErrAmbiguousRun):
		return nil, fmt.Errorf("%q matches several runs; give more of the ID", id)
	}
	return rec, err
}

func newRunsCmd(gf *globalFlags) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "runs",
		Short: "List, show, resume, cancel and prune runs",
		Long: `runs reads the run store under the state directory (` + "`--state-dir`" + `,
$FCTL_STATE_DIR or ~/.fctl). A run ID can be shortened to any unique prefix,
such as the 7 characters fctl prints.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error { return cmd.Help() },
	}
	cmd.AddCommand(newRunsListCmd(gf), newRunsShowCmd(gf), newRunsLogsCmd(gf), newRunsResumeCmd(gf), newRunsCancelCmd(gf), newRunsPruneCmd(gf))
	return cmd
}

func newRunsListCmd(gf *globalFlags) *cobra.Command {
	var status []string
	var limit int
	var bench string
	var all bool
	cmd := &cobra.Command{
		Use:   "list",
		Short: "List runs, newest first",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			var sts []store.Status
			for _, s := range status {
				st := store.Status(s)
				if !slices.Contains([]store.Status{store.StatusRunning, store.StatusAwaitingGate, store.StatusSucceeded, store.StatusFailed, store.StatusCancelled}, st) {
					return fmt.Errorf("--status %q: use running, awaiting_gate, succeeded, failed or cancelled", s)
				}
				sts = append(sts, st)
			}
			st, err := openStore(cmd.Context(), gf)
			if err != nil {
				return err
			}
			defer func() { _ = st.Close() }()
			if bench != "" {
				b, err := st.GetBenchRun(cmd.Context(), bench)
				if errors.Is(err, store.ErrBenchNotFound) {
					return failed(fmt.Errorf("no bench run %q (fctl bench list shows them)", bench))
				}
				if err != nil {
					return err
				}
				bench = b.ID
			}
			runs, err := st.ListRuns(cmd.Context(), store.ListOptions{Status: sts, Limit: limit, Bench: bench, All: all})
			if err != nil {
				return err
			}
			type listed struct {
				*store.Run
				Scores *scoreTally `json:"scores,omitempty"`
			}
			items := []listed{}
			for _, r := range runs {
				t, err := tallyScores(cmd.Context(), st, r.ID)
				if err != nil {
					return err
				}
				items = append(items, listed{r, t})
			}
			out := cmd.OutOrStdout()
			if gf.output == outputJSON {
				return writeJSON(out, map[string]any{"runs": items})
			}
			if len(runs) == 0 {
				_, _ = fmt.Fprintln(out, "no runs")
				return nil
			}
			tw := tabwriter.NewWriter(out, 0, 4, 2, ' ', 0)
			_, _ = fmt.Fprintln(tw, "ID\tSTATUS\tWORKER\tMODE\tSTARTED\tDURATION\tCOST\tSCORES\tOUTCOME")
			for _, it := range items {
				r := it.Run
				_, _ = fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\n", events.ShortID(r.ID), r.Status, r.Worker, r.Mode,
					r.StartedAt.In(displayLoc).Format("2006-01-02 15:04"), duration(r), r.Usage.CostText(2), it.Scores, outcome(r))
			}
			return tw.Flush()
		},
	}
	cmd.Flags().StringSliceVar(&status, "status", nil, "only runs with this status (running, awaiting_gate, succeeded, failed, cancelled; repeatable)")
	cmd.Flags().IntVar(&limit, "limit", 20, "show at most this many runs (0 for all)")
	cmd.Flags().StringVar(&bench, "bench", "", "only the trial runs of this bench run")
	cmd.Flags().BoolVar(&all, "all", false, "include benchmark trial runs")
	cmd.MarkFlagsMutuallyExclusive("bench", "all")
	return cmd
}

func duration(r *store.Run) string {
	if r.EndedAt.IsZero() {
		return "-"
	}
	return r.Duration(r.EndedAt).Round(time.Second).String()
}

func outcome(r *store.Run) string {
	switch {
	case r.Status == store.StatusFailed && r.Reason != "":
		return r.Reason
	case r.Status == store.StatusAwaitingGate:
		return "gate " + r.Gate + " of " + r.Stage
	case r.Status == store.StatusRunning && r.Stage != "":
		return r.Stage + ": " + r.Phase
	case r.Status == store.StatusRunning:
		return r.Phase
	case len(r.Delivery.PRs) > 0:
		return r.Delivery.Outcome + " " + strings.Join(r.Delivery.PRs, " ")
	}
	return r.Delivery.Outcome
}

// phaseTiming is one phase of a run, from its events.
type phaseTiming struct {
	Phase   events.Phase `json:"phase"`
	Status  string       `json:"status"` // running, done or failed
	Started time.Time    `json:"started"`
	Ended   *time.Time   `json:"ended,omitempty"`
	Seconds float64      `json:"seconds,omitempty"`
	Note    string       `json:"note,omitempty"`
	Error   string       `json:"error,omitempty"`
}

func phaseTimings(evs []events.Event) []phaseTiming {
	var out []phaseTiming
	idx := map[events.Phase]int{}
	for _, ev := range evs {
		d, ok := ev.Data.(events.PhaseData)
		if !ok {
			continue
		}
		switch ev.Type {
		case events.PhaseStarted:
			idx[d.Phase] = len(out)
			out = append(out, phaseTiming{Phase: d.Phase, Status: "running", Started: ev.Time})
		case events.PhaseFinished, events.PhaseFailed:
			i, ok := idx[d.Phase]
			if !ok {
				continue
			}
			end := ev.Time
			p := &out[i]
			p.Ended, p.Seconds = &end, end.Sub(p.Started).Seconds()
			p.Status, p.Note, p.Error = "done", d.Note, d.Error
			if ev.Type == events.PhaseFailed {
				p.Status = "failed"
			}
		}
	}
	return out
}

// tailLines returns the last n lines of r.
func tailLines(r io.Reader, n int) []string {
	var lines []string
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 64<<10), 1<<20)
	for sc.Scan() {
		lines = append(lines, sc.Text())
		if len(lines) > n {
			lines = lines[1:]
		}
	}
	return lines
}

func newRunsShowCmd(gf *globalFlags) *cobra.Command {
	var passN int
	var allPasses bool
	cmd := &cobra.Command{
		Use:   "show <id>",
		Short: "Show a run's record, phases, usage, delivery and scores",
		Long: `show prints a run's record: its task, factory, delivery, usage, repositories,
stages, phases and summary, then its scores. Scores come from the latest
scoring pass: each judged target with its label, score, pass or fail, judge
kind and model, and reason, then the targets left out and why. --pass <n>
shows an earlier pass and --all-passes shows every one.`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx := cmd.Context()
			st, err := openStore(ctx, gf)
			if err != nil {
				return err
			}
			defer func() { _ = st.Close() }()
			r, err := findRun(ctx, st, args[0])
			if err != nil {
				return err
			}
			fillHint(r)
			evs, err := st.Events(ctx, r.ID, 0)
			if err != nil {
				return err
			}
			egress := egressViews(ctx, st, r.ID, evs, 0)
			var path *runPath
			setupLog := store.ArtifactSetupLog
			if r.Blueprint {
				// Phases repeat per stage attempt; the path shows those.
				path = pathFromEvents(evs)
				evs = slices.DeleteFunc(slices.Clone(evs), func(ev events.Event) bool { return attemptOf(ev) != 0 })
				setupLog = failedSetupLog(r, path)
			}
			phases := phaseTimings(evs)
			var setup []string
			if rc, err := st.OpenArtifact(ctx, r.ID, setupLog); setupLog != "" && err == nil {
				setup = tailLines(rc, 10)
				_ = rc.Close()
			}
			arts, err := st.Artifacts(ctx, r.ID)
			if err != nil {
				return err
			}
			if passN != 0 && allPasses {
				return errors.New("--pass and --all-passes cannot be used together")
			}
			rs, err := loadScores(ctx, st, r, passN, allPasses)
			if err != nil {
				return err
			}
			out := cmd.OutOrStdout()
			if gf.output == outputJSON {
				if arts == nil {
					arts = []store.ArtifactInfo{}
				}
				doc := map[string]any{"run": r, "phases": phases, "setupTail": setup, "artifacts": arts, "passes": rs.Passes, "scores": rs.Scores}
				if path != nil {
					doc["path"] = path
				}
				if egress != nil {
					doc["egress"] = egress
				}
				return writeJSON(out, doc)
			}
			writeRunText(out, r, phases, setup, arts, path, rs, egress)
			return nil
		},
	}
	cmd.Flags().IntVar(&passN, "pass", 0, "show the scores of this scoring pass (1 is the first) instead of the latest")
	cmd.Flags().BoolVar(&allPasses, "all-passes", false, "show the scores of every scoring pass")
	return cmd
}

// failedSetupLog names the setup log of the stage attempt whose setup
// failed the run; "" when none did.
func failedSetupLog(r *store.Run, p *runPath) string {
	if r.Reason != "setup-failed" {
		return ""
	}
	for i := len(p.Stages) - 1; i >= 0; i-- {
		if sv := p.Stages[i]; sv.Reason == "setup-failed" {
			return store.AttemptArtifact(sv.Attempt, sv.Stage, store.KindSetupLog)
		}
	}
	return ""
}

func writeRunText(w io.Writer, r *store.Run, phases []phaseTiming, setup []string, arts []store.ArtifactInfo, path *runPath, rs *runScores, egress []egressView) {
	p := func(format string, a ...any) { _, _ = fmt.Fprintf(w, format, a...) }
	p("Run %s (%s)\n", r.ID, r.Status)
	tw := tabwriter.NewWriter(w, 0, 4, 2, ' ', 0)
	row := func(k, v string) { _, _ = fmt.Fprintf(tw, "%s\t%s\n", k, v) }
	row("Task:", oneLine(r.Task, 100)+" ("+r.TaskSource+")")
	if r.Issue != nil {
		row("Issue:", r.Issue.String()+" "+r.Issue.URL)
	}
	fac := r.Factory
	if r.FactoryDir != "" {
		fac += " in " + r.FactoryDir
	}
	if r.FactoryCommit != "" {
		c := r.FactoryCommit
		if len(c) > 12 {
			c = c[:12]
		}
		fac += " at " + c
		if r.FactoryDirty {
			fac += " (dirty)"
		}
	}
	row("Factory:", fac)
	if b := r.Bench; b != nil {
		row("Bench:", fmt.Sprintf("bench run %s, suite %s, configuration %s, task %s, trial %d", events.ShortID(b.BenchID), b.Suite, b.Configuration, b.Task, b.Trial))
	}
	row("Worker:", r.Worker)
	mode := r.Mode + " (from " + r.ModeSource + ")"
	if r.TargetPR != 0 {
		mode += fmt.Sprintf(", pull request #%d", r.TargetPR)
	}
	row("Delivery:", mode)
	if r.Delivery.Outcome != "" {
		row("Outcome:", r.Delivery.Outcome)
	}
	for _, u := range r.Delivery.PRs {
		row("", u)
	}
	if len(r.Delivery.Branches) > 0 {
		row("Branches:", strings.Join(r.Delivery.Branches, ", "))
	}
	if r.Delivery.PatchDir != "" {
		row("Exported:", r.Delivery.PatchDir)
	}
	started := r.StartedAt.In(displayLoc).Format("2006-01-02 15:04:05")
	if d := duration(r); d != "-" {
		started += ", took " + d
	}
	row("Started:", started)
	u, turns := r.Usage, r.Turns
	if path != nil {
		// A blueprint run's turns are its stages'; each stage lists its
		// own session.
		turns = 0
		for _, sv := range path.Stages {
			turns += sv.Turns
		}
	}
	cost := u.CostText(4)
	if u.CostUnknown {
		cost = "cost unknown"
	}
	row("Usage:", fmt.Sprintf("%s tokens (%s in, %s out, %s cache read, %s cache write), %s, %d turns",
		tokens(u.Total()), tokens(u.InputTokens), tokens(u.OutputTokens), tokens(u.CacheReadTokens), tokens(u.CacheWriteTokens), cost, turns))
	if r.SessionID != "" && path == nil {
		row("Session:", r.SessionID)
	}
	if r.ResultSource != "" {
		res := "from " + r.ResultSource
		if r.ResultNote != "" {
			res += " (" + r.ResultNote + ")"
		}
		row("Result:", res)
	}
	if r.Status == store.StatusAwaitingGate && r.Gate != "" {
		row("Waiting:", "gate "+r.Gate+" of stage "+r.Stage+" (fctl runs resume "+events.ShortID(r.ID)+" --answer ...)")
	} else if r.Status == store.StatusRunning && r.Stage != "" {
		row("Stage:", r.Stage)
	}
	if r.Reason != "" {
		row("Reason:", r.Reason)
	}
	if r.Error != "" {
		row("Error:", oneLine(r.Error, 300))
	}
	if r.Status == store.StatusFailed || r.Status == store.StatusCancelled {
		if h := runHintLine(r); h != "" {
			row("Hint:", h)
		}
	}
	if r.KeepSandbox {
		row("Sandbox:", "volumes kept (--keep-sandbox)")
	}
	_ = tw.Flush()
	if len(r.Bases) > 0 {
		p("\nRepositories:\n")
		tw = tabwriter.NewWriter(w, 0, 4, 2, ' ', 0)
		for _, b := range r.Bases {
			sha := b.SHA
			if len(sha) > 7 {
				sha = sha[:7]
			}
			work := b.Work
			if work == "" {
				work = b.Branch
			}
			_, _ = fmt.Fprintf(tw, "  %s\t%s@%s\t-> %s\n", b.Repo, b.Branch, sha, work)
		}
		_ = tw.Flush()
	}
	if path != nil {
		writePath(w, path)
	}
	if len(phases) > 0 {
		p("\nPhases:\n")
		var buf strings.Builder
		tw = tabwriter.NewWriter(&buf, 0, 4, 2, ' ', 0)
		for _, ph := range phases {
			t := "running"
			if ph.Ended != nil {
				t = time.Duration(ph.Seconds * float64(time.Second)).Round(time.Second).String()
			}
			extra := ph.Note
			if ph.Status == "failed" {
				extra = "failed: " + oneLine(ph.Error, 120)
			}
			_, _ = fmt.Fprintf(tw, "  %s\t%s\t%s\n", ph.Phase, t, extra)
		}
		_ = tw.Flush()
		for _, l := range strings.SplitAfter(buf.String(), "\n") {
			p("%s", strings.TrimRight(l, " \n")+strings.Repeat("\n", strings.Count(l, "\n")))
		}
	}
	writeEgressText(w, egress, r.Blueprint)
	if len(setup) > 0 {
		p("\nSetup output (last %d lines):\n", len(setup))
		for _, l := range setup {
			p("  %s\n", l)
		}
	}
	if s := strings.TrimSpace(r.Delivery.Report); s != "" {
		p("\nSummary:\n")
		for _, l := range strings.Split(s, "\n") {
			p("  %s\n", l)
		}
	}
	if r.Delivery.Note != "" {
		p("\nNote: %s\n", r.Delivery.Note)
	}
	if rs != nil {
		writeScoresText(w, rs)
	}
	if len(arts) > 0 {
		var names []string
		for _, a := range arts {
			names = append(names, a.Name)
		}
		p("\nArtifacts: %s\n", strings.Join(names, ", "))
	}
}

// pickAttempt finds the stage attempt runs logs --stage/--attempt names:
// attempt n, or stage's latest. It returns the attempt and its stage.
func pickAttempt(r *store.Run, evs []events.Event, stage string, n int) (int, string, error) {
	var names []string
	found, name := 0, ""
	for _, ev := range evs {
		var at int
		var st string
		switch d := ev.Data.(type) {
		case events.StageStartedData:
			at, st = d.Attempt, d.Stage
		default:
			continue
		}
		if !slices.Contains(names, st) {
			names = append(names, st)
		}
		if (stage == "" || st == stage) && (n == 0 || at == n) {
			found, name = at, st
		}
	}
	if found != 0 {
		return found, name, nil
	}
	id := events.ShortID(r.ID)
	switch {
	case stage != "" && n != 0:
		return 0, "", failed(fmt.Errorf("run %s has no attempt %d of stage %s", id, n, stage))
	case n != 0:
		return 0, "", failed(fmt.Errorf("run %s has no attempt %d", id, n))
	case len(names) == 0:
		return 0, "", failed(fmt.Errorf("no stage of run %s has started", id))
	}
	return 0, "", failed(fmt.Errorf("stage %s did not run in run %s (stages that ran: %s)", stage, id, strings.Join(names, ", ")))
}

func newRunsLogsCmd(gf *globalFlags) *cobra.Command {
	var follow, raw, egress bool
	var stage, judge string
	var attempt int
	cmd := &cobra.Command{
		Use:   "logs <id>",
		Short: "Show what a run's agent did: messages, tool calls and phases",
		Long: `logs prints a run's log: its phases, setup output, the agent's messages and
tool calls, the result and the delivery, one line each. -f follows a running
run until it ends. --raw prints the harness transcript instead (the harness's
own JSON lines, with secrets redacted). With --output json each event is a JSON
line.

In a blueprint run, --stage <name> picks that stage's latest attempt and
--attempt <n> a given one: the log shows only that attempt, and --raw prints
its transcript.

--judge <scorer> prints the redacted transcript of that scorer's sandboxed
judge from the latest pass that ran one, for the whole run or, with
--attempt <n>, for the attempt it judged.

--egress prints the egress proxy's decisions for the run's containers under
a network policy (fctl docs network), one request per line: allowed or
denied, the host and port, and the rule that decided. With --stage or
--attempt, only that attempt's; with --output json, one decision per line.`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx := cmd.Context()
			st, err := openStore(ctx, gf)
			if err != nil {
				return err
			}
			defer func() { _ = st.Close() }()
			r, err := findRun(ctx, st, args[0])
			if err != nil {
				return err
			}
			out := cmd.OutOrStdout()
			if judge != "" {
				if follow || stage != "" {
					return errors.New("--judge cannot be used with -f or --stage")
				}
				name, err := judgeTranscript(ctx, st, r, judge, attempt)
				if err != nil {
					return err
				}
				rc, err := st.OpenArtifact(ctx, r.ID, name)
				if err != nil {
					return failed(fmt.Errorf("the judge left no transcript (%s)", name))
				}
				defer func() { _ = rc.Close() }()
				_, err = io.Copy(out, rc)
				return err
			}
			pick := 0 // the attempt to show; 0 for all
			transcript := store.ArtifactTranscript
			if stage != "" || attempt != 0 {
				if follow {
					return errors.New("--stage and --attempt cannot be used with -f")
				}
				evs, err := st.Events(ctx, r.ID, 0)
				if err != nil {
					return err
				}
				n, name, err := pickAttempt(r, evs, stage, attempt)
				if err != nil {
					return err
				}
				pick, transcript = n, store.AttemptArtifact(n, name, store.KindTranscript)
			}
			if egress {
				if follow || raw {
					return errors.New("--egress cannot be used with -f or --raw")
				}
				evs, err := st.Events(ctx, r.ID, 0)
				if err != nil {
					return err
				}
				vs := egressViews(ctx, st, r.ID, evs, pick)
				if len(vs) == 0 {
					return failed(fmt.Errorf("run %s ran no container under a network policy", events.ShortID(r.ID)))
				}
				return writeEgressLogs(ctx, out, st, r.ID, vs, r.Blueprint, gf.output == outputJSON)
			}
			if raw {
				if follow {
					return errors.New("--raw and -f cannot be used together")
				}
				rc, err := st.OpenArtifact(ctx, r.ID, transcript)
				if err != nil {
					if pick != 0 {
						return failed(fmt.Errorf("attempt %d of run %s has no transcript", pick, events.ShortID(r.ID)))
					}
					return failed(fmt.Errorf("run %s has no transcript", events.ShortID(r.ID)))
				}
				defer func() { _ = rc.Close() }()
				_, err = io.Copy(out, rc)
				return err
			}
			var v view = &logView{w: out}
			if gf.output == outputJSON {
				v = &jsonView{w: out}
			}
			var seq int64
			for {
				evs, err := st.Events(ctx, r.ID, seq)
				if err != nil {
					return err
				}
				finished := false
				for _, ev := range evs {
					if pick == 0 || attemptOf(ev) == pick {
						v.event(ev)
					} else if lv, ok := v.(*logView); ok {
						lv.observe(ev)
					}
					seq = ev.Seq
					if ev.Type == events.RunFinished {
						finished = true
					}
				}
				if !follow || finished {
					return nil
				}
				if cur, err := st.GetRun(ctx, r.ID); err == nil && cur.Status.Terminal() && len(evs) == 0 {
					return nil
				}
				select {
				case <-ctx.Done():
					return nil
				case <-time.After(followInterval):
				}
			}
		},
	}
	cmd.Flags().BoolVarP(&follow, "follow", "f", false, "keep printing until the run ends")
	cmd.Flags().BoolVar(&raw, "raw", false, "print the redacted harness transcript (stream-json)")
	cmd.Flags().BoolVar(&egress, "egress", false, "print the egress proxy's decisions (runs under a network policy)")
	cmd.Flags().StringVar(&stage, "stage", "", "show only this stage's latest attempt (blueprint runs)")
	cmd.Flags().IntVar(&attempt, "attempt", 0, "show only this stage attempt (blueprint runs); with --judge, the attempt judged")
	cmd.Flags().StringVar(&judge, "judge", "", "print this scorer's sandboxed judge transcript (name or directory)")
	return cmd
}

// logIndent lines continuation lines up under the text after the time.
const logIndent = "          "

// logView prints events with their time.
type logView struct {
	w  io.Writer
	ri *runInfo
}

func (v *logView) event(ev events.Event) {
	if v.ri == nil {
		v.ri = newRunInfo()
	}
	s := v.ri.line(ev)
	if d, ok := ev.Data.(events.MessageData); ok {
		// Logs show whole messages, continuation lines under the first.
		s = d.Role + ": " + strings.ReplaceAll(strings.TrimSpace(d.Text), "\n", "\n"+logIndent)
		if name := v.ri.stages[d.Attempt]; v.ri.blueprint && name != "" {
			s = "[" + name + "] " + s
		}
	}
	if s == "" {
		return
	}
	_, _ = fmt.Fprintf(v.w, "%s  %s\n", ev.Time.In(displayLoc).Format("15:04:05"), s)
}

// observe learns from an event the log does not print.
func (v *logView) observe(ev events.Event) {
	if v.ri == nil {
		v.ri = newRunInfo()
	}
	v.ri.observe(ev)
}

func (v *logView) done() {}
