package main

import (
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/spf13/cobra"

	"github.com/ringmaster217/fctl/pkg/bench"
	"github.com/ringmaster217/fctl/pkg/events"
	"github.com/ringmaster217/fctl/pkg/store"
)

type benchReportFlags struct {
	runs   []string
	byTask bool
	format string
}

func newBenchReportCmd(gf *globalFlags) *cobra.Command {
	var rf benchReportFlags
	cmd := &cobra.Command{
		Use:   "report [<suite>]",
		Short: "Compare a suite's configurations: pass rate, scores, time, tokens and cost",
		Long: `report summarizes a suite's latest finished bench run, or the bench runs named
with --run (repeatable; they must be of one suite, and report warns when they
used different factories). Per configuration: trials, pass rate (passed out
of the trials that did not error; an incomplete trial does not pass), mean
correctness score (± the standard deviation over several trials), each other
scorer's mean and pass rate, incomplete and errored trials (errored ones are
left out of every mean), median duration, mean tokens, and mean and total
estimated cost of the trials, with what judging them cost.

The header names the bench runs, the factory commit (and whether it was
dirty) and any repository a trial started from its default branch because
the task did not pin it. --by-task adds a task × configuration table.
--format markdown prints tables to paste into a pull request; --output json
prints every figure.`,
		Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			suite := ""
			if len(args) == 1 {
				suite = args[0]
			}
			return benchReport(cmd, gf, rf, suite)
		},
	}
	f := cmd.Flags()
	f.StringArrayVar(&rf.runs, "run", nil, "report this bench run (ID or unique prefix; repeatable to combine runs of one suite)")
	f.BoolVar(&rf.byTask, "by-task", false, "add a task × configuration table")
	f.StringVar(&rf.format, "format", "text", "text or markdown")
	return cmd
}

func benchReport(cmd *cobra.Command, gf *globalFlags, rf benchReportFlags, suite string) error {
	if rf.format != "text" && rf.format != "markdown" {
		return fmt.Errorf("--format %q: use text or markdown", rf.format)
	}
	if suite == "" && len(rf.runs) == 0 {
		return errors.New("name a suite, or bench runs with --run")
	}
	ctx := cmd.Context()
	if suite != "" {
		// The suite may be named by display name, when the factory is at hand.
		if lf, err := loadValidFactory(gf, io.Discard); err == nil {
			if s, err := bench.FindSuite(lf.res.Factory, suite); err == nil {
				suite = s.Slug
			}
		}
	}
	st, err := openStore(ctx, gf)
	if err != nil {
		return err
	}
	defer func() { _ = st.Close() }()
	runs, err := bench.PickRuns(ctx, st, suite, rf.runs)
	if err != nil {
		return failed(err)
	}
	d, err := bench.Load(ctx, st, runs)
	if err != nil {
		return err
	}
	r := bench.Compute(d)
	out := cmd.OutOrStdout()
	if gf.output == outputJSON {
		if !rf.byTask {
			r.ByTask = nil
		}
		return writeJSON(out, r)
	}
	writeBenchReport(out, r, rf.byTask, rf.format == "markdown")
	return nil
}

// scorerNames is every factory scorer in the report, in order of first
// appearance.
func scorerNames(r *bench.Report) []string {
	var out []string
	for _, c := range r.Configurations {
		for _, s := range c.Scorers {
			if !slices.Contains(out, s.Scorer) {
				out = append(out, s.Scorer)
			}
		}
	}
	return out
}

func pct(x float64) string { return fmt.Sprintf("%.0f%%", x*100) }

func statText(s bench.Stat) string {
	switch {
	case s.N == 0:
		return "-"
	case s.N > 1:
		return fmt.Sprintf("%.2f ± %.2f", s.Mean, s.StdDev)
	}
	return fmt.Sprintf("%.2f", s.Mean)
}

func benchRunLabel(b *store.BenchRun) string {
	return fmt.Sprintf("%s (%s, %s)", events.ShortID(b.ID), b.Status, b.StartedAt.In(displayLoc).Format("2006-01-02 15:04"))
}

// writeBenchReport prints a report as aligned text or markdown tables.
func writeBenchReport(w io.Writer, r *bench.Report, byTask, md bool) {
	p := func(format string, a ...any) { _, _ = fmt.Fprintf(w, format, a...) }
	var labels, commits []string
	for _, b := range r.Runs {
		labels = append(labels, benchRunLabel(b))
		c := b.FactoryCommit
		if len(c) > 12 {
			c = c[:12]
		}
		if c == "" {
			c = "(not a git repository)"
		}
		if b.FactoryDirty {
			c += " (dirty)"
		}
		if !slices.Contains(commits, c) {
			commits = append(commits, c)
		}
	}
	runWord := "bench run"
	if len(r.Runs) > 1 {
		runWord = "bench runs"
	}
	if md {
		p("## %s\n\n", r.SuiteName)
		p("- %s: %s\n- factory: %s\n", runWord, strings.Join(labels, ", "), strings.Join(commits, ", "))
		if len(r.Unpinned) > 0 {
			p("- unpinned: %s started from the default branch in some trials\n", strings.Join(r.Unpinned, ", "))
		}
		for _, wn := range r.Warnings {
			p("- **warning:** %s\n", wn)
		}
		p("\n")
	} else {
		p("%s · %s %s\n", r.SuiteName, runWord, strings.Join(labels, ", "))
		p("factory: %s\n", strings.Join(commits, ", "))
		if len(r.Unpinned) > 0 {
			p("unpinned: %s started from the default branch in some trials\n", strings.Join(r.Unpinned, ", "))
		}
		for _, wn := range r.Warnings {
			p("warning: %s\n", wn)
		}
		p("\n")
	}
	scorers := scorerNames(r)
	head := []string{"configuration", "trials", "pass rate", "correctness"}
	head = append(head, scorers...)
	head = append(head, "incomplete", "errored", "median", "tokens", "cost (mean)", "cost (total)", "judging")
	var rows [][]string
	for _, c := range r.Configurations {
		row := []string{c.Configuration, fmt.Sprint(c.Trials), fmt.Sprintf("%s (%d/%d)", pct(c.PassRate), c.Passed, c.Trials-c.Errored), statText(c.Correctness)}
		for _, name := range scorers {
			cell := "-"
			for _, s := range c.Scorers {
				if s.Scorer == name {
					cell = fmt.Sprintf("%.2f, %s pass", s.Score.Mean, pct(s.PassRate))
				}
			}
			row = append(row, cell)
		}
		row = append(row, fmt.Sprint(c.Incomplete), fmt.Sprint(c.Errored),
			(time.Duration(c.MedianSeconds * float64(time.Second))).Round(time.Second).String(), tokens(int64(c.MeanTokens)),
			dollars(c.MeanCostUSD), dollars(c.TotalCostUSD), dollars(c.JudgeCostUSD))
		if c.Pending > 0 {
			row[1] += fmt.Sprintf(" (+%d not run)", c.Pending)
		}
		rows = append(rows, row)
	}
	writeTable(w, head, rows, md)
	if !byTask {
		return
	}
	p("\n")
	if md {
		p("### By task\n\n")
	}
	head = append([]string{"task"}, nil...)
	for _, c := range r.Configurations {
		head = append(head, c.Configuration)
	}
	rows = nil
	for _, t := range r.Tasks {
		row := []string{t}
		for _, c := range r.Configurations {
			cell := r.ByTask[c.Configuration][t]
			if cell.Trials == 0 {
				row = append(row, "-")
				continue
			}
			text := fmt.Sprintf("%d/%d passed, %s", cell.Passed, cell.Trials-cell.Errored, statText(cell.Correctness))
			if cell.Errored > 0 {
				text += fmt.Sprintf(" (%d errored)", cell.Errored)
			}
			row = append(row, text)
		}
		rows = append(rows, row)
	}
	writeTable(w, head, rows, md)
}

// dollars is a report's cost; nil is one that was not wholly reported.
func dollars(usd *float64) string {
	if usd == nil {
		return "unknown"
	}
	return fmt.Sprintf("$%.2f", *usd)
}

// writeTable prints rows under head: aligned columns with an upper-case
// header, or a markdown table.
func writeTable(w io.Writer, head []string, rows [][]string, md bool) {
	if md {
		_, _ = fmt.Fprintf(w, "| %s |\n|%s\n", strings.Join(head, " | "), strings.Repeat(" --- |", len(head)))
		for _, r := range rows {
			_, _ = fmt.Fprintf(w, "| %s |\n", strings.Join(r, " | "))
		}
		return
	}
	var b strings.Builder
	tw := tabwriter.NewWriter(&b, 0, 4, 2, ' ', 0)
	_, _ = fmt.Fprintln(tw, strings.ToUpper(strings.Join(head, "\t")))
	for _, r := range rows {
		_, _ = fmt.Fprintln(tw, strings.Join(r, "\t"))
	}
	_ = tw.Flush()
	for _, l := range strings.SplitAfter(b.String(), "\n") {
		if l != "" {
			_, _ = fmt.Fprintln(w, strings.TrimRight(l, " \n"))
		}
	}
}

func newBenchListCmd(gf *globalFlags) *cobra.Command {
	return &cobra.Command{
		Use:   "list [<suite>]",
		Short: "List bench runs, newest first",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx := cmd.Context()
			st, err := openStore(ctx, gf)
			if err != nil {
				return err
			}
			defer func() { _ = st.Close() }()
			suite := ""
			if len(args) == 1 {
				suite = args[0]
			}
			runs, err := st.ListBenchRuns(ctx, suite)
			if err != nil {
				return err
			}
			sums := []bench.Summary{}
			for _, b := range runs {
				s, err := bench.Summarize(ctx, st, b)
				if err != nil {
					return err
				}
				sums = append(sums, s)
			}
			out := cmd.OutOrStdout()
			if gf.output == outputJSON {
				return writeJSON(out, map[string]any{"benchRuns": sums})
			}
			if len(sums) == 0 {
				_, _ = fmt.Fprintln(out, "no bench runs")
				return nil
			}
			var rows [][]string
			for _, s := range sums {
				b := s.Run
				dur := "-"
				if s.Duration > 0 {
					dur = s.Duration.Round(time.Second).String()
				}
				rows = append(rows, []string{events.ShortID(b.ID), b.Suite, b.Status, b.StartedAt.In(displayLoc).Format("2006-01-02 15:04"), dur,
					strings.Join(b.Configurations, ", "), fmt.Sprintf("%d/%d", s.Ended, s.Trials), fmt.Sprint(s.Passed), fmt.Sprint(s.Errored), dollars(s.CostUSD)})
			}
			writeTable(out, []string{"id", "suite", "status", "started", "duration", "configurations", "trials", "passed", "errored", "cost"}, rows, false)
			return nil
		},
	}
}
