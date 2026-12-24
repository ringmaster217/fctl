package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"slices"
	"strings"
	"syscall"
	"text/tabwriter"

	"github.com/spf13/cobra"

	"github.com/ringmaster217/fctl/pkg/engine"
	"github.com/ringmaster217/fctl/pkg/events"
	"github.com/ringmaster217/fctl/pkg/harness"
	hcc "github.com/ringmaster217/fctl/pkg/harness/claudecode"
	"github.com/ringmaster217/fctl/pkg/llm"
	"github.com/ringmaster217/fctl/pkg/score"
	"github.com/ringmaster217/fctl/pkg/secrets"
	"github.com/ringmaster217/fctl/pkg/spec"
	"github.com/ringmaster217/fctl/pkg/store"
)

type scoreFlags struct {
	scorers []string
	sample  bool
	dryRun  bool
}

func newScoreCmd(gf *globalFlags) *cobra.Command {
	var sf scoreFlags
	cmd := &cobra.Command{
		Use:   "score <run-id>",
		Short: "Score a saved run with the factory's scorers as they are now",
		Long: `score judges a stored run with the factory's scorers as they are now, as a new
scoring pass next to the run's earlier ones, so a rubric change can be tried on
saved runs. It warns when the factory differs from the one the run used.

Every target is judged: each finished agent attempt of a workers scorer's
workers, each finished attempt of a stages scorer's stages, and the whole run
for a scopeMode: task scorer (succeeded runs only). --sample applies each
scorer's samplingRate as automatic scoring does; --scorer (repeatable, by name
or directory) picks scorers. --dry-run lists the targets, each judge's kind
and model, and what is left out, without calling a model.

A scorer without a runner is judged by one model call on a dossier of the
target (its task, prompt, result, transcript and diff); a scorer with a runner
by an agent session in a sandbox on that runner. See docs/scoring.md.

Exit codes: 0 every judge answered, 1 a judge errored (or the factory is
invalid), 2 usage or internal error, 130 interrupted.`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error { return scoreRun(cmd, gf, sf, args[0]) },
	}
	f := cmd.Flags()
	f.StringArrayVar(&sf.scorers, "scorer", nil, "score with this scorer only (name or directory; repeatable)")
	f.BoolVar(&sf.sample, "sample", false, "apply each scorer's samplingRate, as automatic scoring does")
	f.BoolVar(&sf.dryRun, "dry-run", false, "list what would be judged, and how, without calling a model")
	return cmd
}

// scoreJudge builds fctl score's judge: classification calls through a
// utility container on the foreman's runner (started on first use) and
// sandboxed judges through the engine. Tests replace it.
var scoreJudge = func(_ context.Context, gf *globalFlags, lf *loadedFactory, st store.Store) (score.Judge, func(), error) {
	chain, err := secretsChain(gf)
	if err != nil {
		return nil, nil, err
	}
	gh, _, err := githubToken(gf)
	if err != nil {
		return nil, nil, err
	}
	b, err := newBackend()
	if err != nil {
		return nil, nil, failed(fmt.Errorf("connecting to Docker: %w", err))
	}
	reg := harness.NewRegistry()
	if err := reg.Register(hcc.New()); err != nil {
		return nil, nil, err
	}
	e := &engine.Engine{Backend: b, Harnesses: reg, Store: st, Secrets: chain, Bus: events.NewBus(), GitHubToken: gh}
	lazy := &lazyModel{start: func(ctx context.Context) (llm.Completer, func(), error) {
		c, _, cleanup, err := foremanModel(ctx, gf, lf)
		return c, cleanup, err
	}}
	cleanup := func() {
		lazy.close()
		if c, ok := b.(io.Closer); ok {
			_ = c.Close()
		}
	}
	return score.Judges{Classification: score.Classifier{C: lazy}, Sandboxed: score.Sandboxed{Runner: &engine.JudgeAgents{E: e, F: lf.res.Factory, Res: lf.rsl}}}, cleanup, nil
}

// lazyModel starts the utility container on the first call.
type lazyModel struct {
	start   func(context.Context) (llm.Completer, func(), error)
	c       llm.Completer
	cleanup func()
	err     error
}

func (l *lazyModel) Complete(ctx context.Context, req llm.Request) (llm.Response, error) {
	if l.c == nil && l.err == nil {
		l.c, l.cleanup, l.err = l.start(ctx)
	}
	if l.err != nil {
		return llm.Response{}, l.err
	}
	return l.c.Complete(ctx, req)
}

func (l *lazyModel) close() {
	if l.cleanup != nil {
		l.cleanup()
	}
}

func scoreRun(cmd *cobra.Command, gf *globalFlags, sf scoreFlags, id string) error {
	out, diagw := cmd.OutOrStdout(), cmd.ErrOrStderr()
	ctx, stop := signal.NotifyContext(cmd.Context(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	lf, err := loadValidFactory(gf, diagw)
	if err != nil {
		return err
	}
	f := lf.res.Factory
	if len(f.Scorers()) == 0 {
		return failed(errors.New("the factory has no scorers (scorers/<name>/scorer.md)"))
	}
	only, err := pickScorers(f, sf.scorers)
	if err != nil {
		return err
	}
	st, err := openStore(ctx, gf)
	if err != nil {
		return err
	}
	defer func() { _ = st.Close() }()
	rec, err := findRun(ctx, st, id)
	if err != nil {
		return err
	}
	hash, _ := engine.FactoryHash(lf.dir)
	if rec.FactoryHash != "" && hash != rec.FactoryHash {
		_, _ = fmt.Fprintf(diagw, "fctl: the factory has changed since run %s; scoring with the factory as it is now\n", events.ShortID(rec.ID))
	}
	opts := score.PassOptions{Trigger: store.TriggerScore, FactoryHash: hash, Sample: sf.sample, Only: only}
	if sf.dryRun {
		h, err := score.Load(ctx, st, rec)
		if err != nil {
			return err
		}
		planned, sel := score.Plan(f, lf.rsl, h, opts)
		return writeScorePlan(out, gf.output, rec, planned, sel.Skipped)
	}

	masker, err := scoreMasker(gf, f)
	if err != nil {
		return err
	}
	st.RegisterSecrets(rec.ID, masker)
	j, cleanup, err := scoreJudge(ctx, gf, lf, st)
	if err != nil {
		return err
	}
	defer cleanup()
	emit, err := score.StoreEmitter(ctx, st, nil, rec.ID)
	if err != nil {
		return err
	}
	text := gf.output != outputJSON
	onScore := func(s *store.Score) {
		if text {
			_, _ = fmt.Fprintln(out, scoreLine(scoreEventType(s), scoreEventData(s)))
		}
	}
	opts.OnScore = onScore
	res, err := score.RunPass(ctx, score.PassDeps{Store: st, Factory: f, Res: lf.rsl, Judge: j, Emit: emit, Masker: masker, Now: now}, rec, opts)
	if err != nil {
		return err
	}
	if !text {
		if err := writeJSON(out, map[string]any{"pass": res.Pass, "scores": append(res.Scores, res.Skipped...)}); err != nil {
			return err
		}
	} else {
		_, _ = fmt.Fprintf(out, "pass %d %s: %d judged, %d errored, %d left out · %s\n", res.Pass.N, res.Pass.Status, len(res.Scores), res.Errored, len(res.Skipped), usageText(res.Pass.Usage))
	}
	switch {
	case res.Pass.Status == store.PassCancelled:
		return exitStatus(exitInterrupted)
	case res.Errored > 0:
		return failed(fmt.Errorf("%d of %d judges gave no verdict", res.Errored, len(res.Scores)))
	}
	return nil
}

// pickScorers turns --scorer names (or directories) into a filter.
func pickScorers(f *spec.Factory, names []string) (func(*spec.Scorer) bool, error) {
	if len(names) == 0 {
		return nil, nil
	}
	var known []string
	for _, s := range f.Scorers() {
		known = append(known, s.Name.Value())
	}
	for _, n := range names {
		if !slices.ContainsFunc(f.Scorers(), func(s *spec.Scorer) bool { return s.Name.Value() == n || s.Slug == n }) {
			return nil, fmt.Errorf("no scorer %q (scorers: %s)", n, strings.Join(known, ", "))
		}
	}
	return func(s *spec.Scorer) bool {
		return slices.Contains(names, s.Name.Value()) || slices.Contains(names, s.Slug)
	}, nil
}

// scoreMasker masks the tokens and every scorer secret in what a pass
// stores.
func scoreMasker(gf *globalFlags, f *spec.Factory) (*secrets.Masker, error) {
	chain, err := secretsChain(gf)
	if err != nil {
		return nil, err
	}
	var ss []secrets.Secret
	gh, _, _ := githubToken(gf)
	ss = append(ss, secrets.Secret{Name: secrets.GitHubToken, Value: gh})
	if s, ok, err := chain.Get(secrets.ClaudeCodeToken); err == nil && ok {
		ss = append(ss, s)
	}
	for _, sc := range f.Scorers() {
		for _, n := range sc.Secrets.Value() {
			if s, ok, err := chain.Get(n.Value()); err == nil && ok {
				ss = append(ss, s)
			}
		}
	}
	return secrets.NewMasker(ss), nil
}

func scoreEventType(s *store.Score) events.Type {
	if s.Errored() {
		return events.ScoreFailed
	}
	return events.ScoreRecorded
}

func scoreEventData(s *store.Score) events.ScoreData {
	return events.ScoreData{Scorer: s.Scorer, Target: s.Target, Stage: s.Stage, Scope: s.Scope, Attempt: s.Attempt, Worker: s.Worker,
		Judge: s.Judge, Label: s.Label, Score: s.Score, Passed: s.Passed, Reason: s.Reason, Error: s.Error, Model: s.Model, Usage: s.Usage}
}

// writeScorePlan prints fctl score --dry-run.
func writeScorePlan(w io.Writer, format string, rec *store.Run, planned []score.Planned, skipped []score.Skip) error {
	if format == outputJSON {
		type item struct {
			Scorer      string `json:"scorer"`
			Target      string `json:"target"`
			Judge       string `json:"judge,omitempty"`
			Model       string `json:"model,omitempty"`
			ModelSource string `json:"modelSource,omitempty"`
			Runner      string `json:"runner,omitempty"`
			Skip        string `json:"skip,omitempty"`
		}
		var judged, left []item
		for _, p := range planned {
			judged = append(judged, item{Scorer: p.Scorer, Target: p.Label(), Judge: p.Judge, Model: p.Model, ModelSource: p.ModelSource, Runner: p.Runner})
		}
		for _, s := range skipped {
			left = append(left, item{Scorer: s.Scorer, Target: s.Label(), Skip: s.Reason})
		}
		return writeJSON(w, map[string]any{"run": rec.ID, "judge": nonNil(judged), "leftOut": nonNil(left)})
	}
	_, _ = fmt.Fprintf(w, "run %s: %d to judge, %d left out (dry run: no model is called)\n\n", events.ShortID(rec.ID), len(planned), len(skipped))
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	if len(planned) > 0 {
		_, _ = fmt.Fprintln(tw, "SCORER\tTARGET\tJUDGE\tMODEL")
		for _, p := range planned {
			judge := p.Judge
			if p.Runner != "" {
				judge += " on " + p.Runner
			}
			model := p.Model
			if model == "" {
				model = "(default)"
			}
			_, _ = fmt.Fprintf(tw, "%s\t%s\t%s\t%s (%s)\n", p.Scorer, p.Label(), judge, model, p.ModelSource)
		}
	}
	_ = tw.Flush()
	if len(skipped) > 0 {
		_, _ = fmt.Fprintln(w, "\nleft out:")
		tw = tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
		for _, s := range skipped {
			_, _ = fmt.Fprintf(tw, "  %s\t%s\t%s\n", s.Scorer, s.Label(), s.Reason)
		}
		_ = tw.Flush()
	}
	return nil
}

func nonNil[T any](s []T) []T {
	if s == nil {
		return []T{}
	}
	return s
}
