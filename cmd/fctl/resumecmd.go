package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/ringmaster217/fctl/pkg/engine"
	"github.com/ringmaster217/fctl/pkg/events"
	"github.com/ringmaster217/fctl/pkg/store"
)

type resumeFlags struct {
	answer             string
	answerFile         string
	allowFactoryChange bool
	timeout            time.Duration
	keepSandbox        bool
	noScore            bool
}

func newRunsResumeCmd(gf *globalFlags) *cobra.Command {
	var rf resumeFlags
	cmd := &cobra.Command{
		Use:   "resume <id>",
		Short: "Continue a run that did not succeed",
		Long: `resume continues a run that is waiting at a gate, failed (including one whose
fctl process died) or was cancelled with Ctrl-C. It replays the run's event log,
restarts a stage that was mid-flight from the commits it started from, and walks
on; preflight runs again first.

A run waiting at a gate needs its answer: --answer "text", --answer-file <path>
(- for standard input), or, on a terminal, the gate is asked again.

Resume refuses when the factory changed since the run started; with
--allow-factory-change it resumes anyway if every stage the run went through
still exists. --timeout defaults to what the run had left of its own.`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error { return resumeRun(cmd, gf, rf, args[0]) },
	}
	f := cmd.Flags()
	f.StringVar(&rf.answer, "answer", "", "the answer to the gate the run is waiting at")
	f.StringVar(&rf.answerFile, "answer-file", "", "read the gate answer from this file (- for standard input)")
	f.BoolVar(&rf.allowFactoryChange, "allow-factory-change", false, "resume although the factory changed, if every stage on the run's path still exists")
	f.DurationVar(&rf.timeout, "timeout", 0, "stop the resumed run after this long (default: what the run had left)")
	f.BoolVar(&rf.keepSandbox, "keep-sandbox", false, "keep the run's volumes (containers are always removed)")
	f.BoolVar(&rf.noScore, "no-score", false, "skip the automatic scoring pass after the run")
	cmd.MarkFlagsMutuallyExclusive("answer", "answer-file")
	return cmd
}

// readAnswer returns the gate answer from --answer or --answer-file.
func readAnswer(cmd *cobra.Command, rf resumeFlags) (*engine.Answer, error) {
	switch {
	case rf.answer != "":
		if strings.TrimSpace(rf.answer) == "" {
			return nil, errors.New("--answer is empty")
		}
		return &engine.Answer{Text: rf.answer, Source: events.AnswerFlag}, nil
	case rf.answerFile != "":
		var data []byte
		var err error
		if rf.answerFile == "-" {
			data, err = io.ReadAll(cmd.InOrStdin())
		} else {
			data, err = os.ReadFile(rf.answerFile)
		}
		if err != nil {
			return nil, fmt.Errorf("--answer-file: %w", err)
		}
		text := strings.TrimSpace(string(data))
		if text == "" {
			return nil, fmt.Errorf("--answer-file %s is empty", rf.answerFile)
		}
		return &engine.Answer{Text: text, Source: events.AnswerFile}, nil
	}
	return nil, nil
}

func resumeRun(cmd *cobra.Command, gf *globalFlags, rf resumeFlags, id string) error {
	ans, err := readAnswer(cmd, rf)
	if err != nil {
		return err
	}
	rec, err := lookupRun(cmd.Context(), gf, id)
	if err != nil {
		return err
	}
	return drive(cmd, gf, func(ctx context.Context, runner taskRunner) (*store.Run, error) {
		return runner.Resume(ctx, rec.ID, engine.ResumeOptions{Answer: ans, AllowFactoryChange: rf.allowFactoryChange, Timeout: rf.timeout, KeepSandbox: rf.keepSandbox, NoScore: rf.noScore})
	})
}

// lookupRun finds a run by ID prefix in the state directory's store.
func lookupRun(ctx context.Context, gf *globalFlags, id string) (*store.Run, error) {
	st, err := openStore(ctx, gf)
	if err != nil {
		return nil, err
	}
	defer func() { _ = st.Close() }()
	return findRun(ctx, st, id)
}

func newRunsCancelCmd(gf *globalFlags) *cobra.Command {
	return &cobra.Command{
		Use:   "cancel <id>",
		Short: "Throw a run away: stop it and remove all its volumes",
		Long: `cancel throws a run away. A run still going in another fctl process is
stopped (its process gets an interrupt, as with Ctrl-C). The run is then marked
cancelled with reason cancelled-by-user and every volume it has is removed,
including its saved agent sessions, so its stages cannot pick up where they
left off. Ctrl-C, by contrast, stops a run for now and keeps it resumable.`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			rec, err := lookupRun(cmd.Context(), gf, args[0])
			if err != nil {
				return err
			}
			runner, cleanup, err := newTaskRunner(cmd.Context(), gf, events.NewBus(), cmd.ErrOrStderr(), nil)
			if err != nil {
				return err
			}
			defer cleanup()
			rec, err = runner.Cancel(cmd.Context(), rec.ID)
			switch {
			case errors.Is(err, engine.ErrUsage):
				return failed(err)
			case err != nil:
				return err
			case rec.Status == store.StatusSucceeded:
				_, _ = fmt.Fprintf(cmd.OutOrStdout(), "run %s succeeded before it stopped; its volumes are removed\n", events.ShortID(rec.ID))
			default:
				_, _ = fmt.Fprintf(cmd.OutOrStdout(), "run %s is cancelled; its volumes are removed\n", events.ShortID(rec.ID))
			}
			return nil
		},
	}
}
