package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/spf13/cobra"

	"github.com/ringmaster217/fctl/pkg/auth"
	"github.com/ringmaster217/fctl/pkg/bench"
	"github.com/ringmaster217/fctl/pkg/engine"
	"github.com/ringmaster217/fctl/pkg/events"
	"github.com/ringmaster217/fctl/pkg/harness"
	"github.com/ringmaster217/fctl/pkg/llm"
	"github.com/ringmaster217/fctl/pkg/resolve"
	"github.com/ringmaster217/fctl/pkg/sandbox"
	"github.com/ringmaster217/fctl/pkg/store"
	"github.com/ringmaster217/fctl/pkg/workspace"
)

func newBenchCmd(gf *globalFlags) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "bench",
		Short: "Run and compare benchmark suites, and grow them from real runs",
		Long: `bench works with the factory's benchmark suites (benchmarks/<suite>/). See
docs/benchmarks.md.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error { return cmd.Help() },
	}
	cmd.AddCommand(newBenchRunCmd(gf), newBenchReportCmd(gf), newBenchListCmd(gf), newBenchAddCmd(gf))
	return cmd
}

type benchAddFlags struct {
	fromRun      string
	slug         string
	title        string
	criteria     string
	criteriaFile string
	draft        bool
	tags         []string
}

func newBenchAddCmd(gf *globalFlags) *cobra.Command {
	var af benchAddFlags
	cmd := &cobra.Command{
		Use:   "add <suite> --from-run <run-id>",
		Short: "Turn a finished run into a benchmark task pinned to its starting commits",
		Long: `add writes benchmarks/<suite>/tasks/<slug>.yaml from a stored run: the run's
task as the prompt, a title (--title, or the task's first line cut to 80
characters), and startingRepoRefs pinning every repository at the commit the
run started from. The slug (--slug, or the title in kebab case) is appended to
the suite's tasks list, keeping suite.yaml's comments, key order and quoting.

Success criteria are the one thing fctl cannot know: give them with --criteria
or --criteria-file, or ask the foreman's model for a draft with
--draft-criteria, which is written under a comment asking you to review it.

The factory is validated after the edit; on any error both files are restored
and the problems printed. A run that recorded no starting commits, a slug that
exists, and a run whose repositories the factory no longer declares are
refused.`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error { return benchAdd(cmd, gf, af, args[0]) },
	}
	f := cmd.Flags()
	f.StringVar(&af.fromRun, "from-run", "", "the run to turn into a task (ID or unique prefix)")
	f.StringVar(&af.slug, "slug", "", "the task's file name (default: the title in kebab case)")
	f.StringVar(&af.title, "title", "", "the task's title (default: the task's first line)")
	f.StringVar(&af.criteria, "criteria", "", "the task's success criteria")
	f.StringVar(&af.criteriaFile, "criteria-file", "", "read the success criteria from this file")
	f.BoolVar(&af.draft, "draft-criteria", false, "ask the foreman's model to draft the success criteria, for review")
	f.StringArrayVar(&af.tags, "tag", nil, "a tag for the task (repeatable)")
	_ = cmd.MarkFlagRequired("from-run")
	cmd.MarkFlagsMutuallyExclusive("criteria", "criteria-file", "draft-criteria")
	cmd.MarkFlagsOneRequired("criteria", "criteria-file", "draft-criteria")
	return cmd
}

// draftModel is the foreman's model for --draft-criteria. Tests replace it.
var draftModel = foremanModel

// foremanModel starts a utility container on the foreman's runner and
// returns its model, the model name and a cleanup.
func foremanModel(ctx context.Context, gf *globalFlags, lf *loadedFactory) (llm.Completer, string, func(), error) {
	w, err := pickWorker(lf, "")
	if err != nil {
		return nil, "", nil, err
	}
	sr, ok := lf.res.Factory.Runner(w.Config.Runner.Value)
	if !ok {
		return nil, "", nil, failed(fmt.Errorf("worker %s's runner %q does not exist", w.Name, w.Config.Runner.Value))
	}
	rc, err := workspace.RunnerFor(sr)
	if err != nil {
		return nil, "", nil, failed(err)
	}
	chain, err := secretsChain(gf)
	if err != nil {
		return nil, "", nil, err
	}
	var a resolve.HarnessAuth
	if w.Config.Harness.Auth.State == resolve.Set {
		a = w.Config.Harness.Auth.Value
	}
	tok, err := auth.ClaudeToken(a, chain, os.Getenv)
	if err != nil {
		return nil, "", nil, failed(err)
	}
	b, err := newBackend()
	if err != nil {
		return nil, "", nil, failed(fmt.Errorf("connecting to Docker: %w", err))
	}
	runID := events.NewRunID(now())
	cleanup := func() {
		sctx, cancel := context.WithTimeout(context.Background(), sweepTimeout)
		defer cancel()
		_ = b.Sweep(sctx, runID)
		if c, ok := b.(io.Closer); ok {
			_ = c.Close()
		}
	}
	var eg *sandbox.Egress
	if engine.HasPolicy(harness.Builtin, lf.res.Factory, lf.rsl) {
		eg = engine.UtilityEgress(harness.Builtin)
	}
	c, err := startModel(ctx, b, rc, runID, tok.Value, chain, eg)
	if err != nil {
		cleanup()
		return nil, "", nil, failed(err)
	}
	return c, w.Config.Harness.Model.Value, cleanup, nil
}

func benchAdd(cmd *cobra.Command, gf *globalFlags, af benchAddFlags, suite string) error {
	ctx := cmd.Context()
	out, diagw := cmd.OutOrStdout(), cmd.ErrOrStderr()
	criteria := af.criteria
	if af.criteriaFile != "" {
		b, err := os.ReadFile(af.criteriaFile)
		if err != nil {
			return err
		}
		criteria = string(b)
	}
	if !af.draft && strings.TrimSpace(criteria) == "" {
		return errors.New("the success criteria are empty")
	}
	lf, err := loadValidFactory(gf, diagw)
	if err != nil {
		return err
	}
	st, err := openStore(ctx, gf)
	if err != nil {
		return err
	}
	defer func() { _ = st.Close() }()
	rec, err := findRun(ctx, st, af.fromRun)
	if err != nil {
		return err
	}
	req := bench.AddRequest{FactoryDir: lf.dir, Suite: suite, Run: rec, Slug: af.slug, Title: af.title, Tags: af.tags, Criteria: criteria}
	if af.draft {
		req.Summary = lastSummary(ctx, st, rec)
		c, model, cleanup, err := draftModel(ctx, gf, lf)
		if err != nil {
			return err
		}
		defer cleanup()
		req.Draft, req.Model = c, model
	}
	res, err := bench.Add(ctx, lf.res.Factory, req)
	var ve *bench.ValidationError
	switch {
	case errors.As(err, &ve):
		if werr := writeReportText(diagw, ve.Result, false); werr != nil {
			return werr
		}
		return failed(err)
	case errors.Is(err, bench.ErrRefused):
		return failed(err)
	case err != nil:
		return err
	}
	if gf.output == outputJSON {
		return writeJSON(out, map[string]any{"slug": res.Slug, "task": res.TaskPath, "suite": res.SuitePath, "drafted": res.Drafted, "usage": res.Usage})
	}
	_, _ = fmt.Fprintf(out, "wrote %s and added %s to %s\n", res.TaskPath, res.Slug, res.SuitePath)
	if res.Drafted {
		_, _ = fmt.Fprintf(out, "the success criteria are a draft from the foreman's model ($%.4f): review them before committing\n", res.Usage.CostUSD)
	}
	return nil
}

// lastSummary is a run's last result summary, for drafting criteria.
func lastSummary(ctx context.Context, st store.Store, rec *store.Run) string {
	evs, err := st.Events(ctx, rec.ID, 0)
	if err != nil {
		return ""
	}
	summary := ""
	for _, ev := range evs {
		switch d := ev.Data.(type) {
		case events.StageFinishedData:
			summary = d.Result.Summary
		case events.ResultData:
			summary = d.Summary
		}
	}
	return summary
}
