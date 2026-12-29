package main

import (
	"context"
	"fmt"
	"io"
	"slices"
	"strings"
	"text/tabwriter"

	"github.com/ringmaster217/fctl/pkg/events"
	"github.com/ringmaster217/fctl/pkg/score"
	"github.com/ringmaster217/fctl/pkg/store"
)

// runScores is a run's scoring passes and the scores of the ones shown.
type runScores struct {
	Passes []*store.ScoringPass // every pass, oldest first
	Shown  []*store.ScoringPass // the passes whose scores are shown
	Scores []*store.Score       // their scores, in pass order
}

// loadScores reads a run's passes and the scores of pass n (0: the latest)
// or of every pass.
func loadScores(ctx context.Context, st store.Store, r *store.Run, n int, all bool) (*runScores, error) {
	passes, err := st.ScoringPasses(ctx, r.ID)
	if err != nil {
		return nil, err
	}
	rs := &runScores{Passes: passes, Scores: []*store.Score{}}
	if rs.Passes == nil {
		rs.Passes = []*store.ScoringPass{}
	}
	switch {
	case len(passes) == 0:
		if n != 0 {
			return nil, failed(fmt.Errorf("run %s has not been scored", events.ShortID(r.ID)))
		}
		return rs, nil
	case all:
		rs.Shown = passes
	case n != 0:
		i := slices.IndexFunc(passes, func(p *store.ScoringPass) bool { return p.N == n })
		if i < 0 {
			return nil, failed(fmt.Errorf("run %s has no scoring pass %d (passes 1 to %d)", events.ShortID(r.ID), n, len(passes)))
		}
		rs.Shown = passes[i : i+1]
	default:
		rs.Shown = passes[len(passes)-1:]
	}
	f := store.ScoreFilter{All: all}
	if !all {
		f.Pass = rs.Shown[0].ID
	}
	if rs.Scores, err = st.Scores(ctx, r.ID, f); err != nil {
		return nil, err
	}
	return rs, nil
}

// scoreTally is the latest pass's result in runs list: targets that passed
// out of those judged.
type scoreTally struct {
	Pass    int `json:"pass"`
	Passed  int `json:"passed"`
	Judged  int `json:"judged"`
	Errored int `json:"errored,omitempty"`
}

func tallyScores(ctx context.Context, st store.Store, runID string) (*scoreTally, error) {
	passes, err := st.ScoringPasses(ctx, runID)
	if err != nil || len(passes) == 0 {
		return nil, err
	}
	last := passes[len(passes)-1]
	scores, err := st.Scores(ctx, runID, store.ScoreFilter{Pass: last.ID})
	if err != nil {
		return nil, err
	}
	t := &scoreTally{Pass: last.N}
	for _, s := range scores {
		switch {
		case s.Judged():
			t.Judged++
			if s.Passed {
				t.Passed++
			}
		case s.Errored():
			t.Errored++
		}
	}
	return t, nil
}

func (t *scoreTally) String() string {
	if t == nil {
		return "-"
	}
	s := fmt.Sprintf("%d/%d", t.Passed, t.Judged)
	if t.Errored > 0 {
		s += fmt.Sprintf(" (%d errored)", t.Errored)
	}
	return s
}

// scoreTarget describes a score's target as score.Target does.
func scoreTarget(s *store.Score) string {
	return score.Target{Kind: s.Target, Stage: s.Stage, Attempt: s.Attempt}.Label()
}

// writeScoresText is runs show's Scores section: for each pass shown, each
// judged target with its verdict, judge and reason, then what was left out.
func writeScoresText(w io.Writer, rs *runScores) {
	p := func(format string, a ...any) { _, _ = fmt.Fprintf(w, format, a...) }
	for _, pass := range rs.Shown {
		var judged, left []*store.Score
		errored := 0
		for _, s := range rs.Scores {
			if s.PassID != pass.ID {
				continue
			}
			if s.Skip != "" {
				left = append(left, s)
				continue
			}
			if s.Errored() {
				errored++
			}
			judged = append(judged, s)
		}
		head := fmt.Sprintf("pass %d of %d: %s, %s, %d judged", pass.N, len(rs.Passes), pass.Trigger, pass.Status, len(judged))
		if errored > 0 {
			head += fmt.Sprintf(", %d errored", errored)
		}
		cost := pass.Usage.CostText(4)
		if pass.Usage.CostUnknown {
			cost = "cost unknown"
		}
		p("\nScores (%s, %s):\n", head, cost)
		if pass.Error != "" {
			p("  error: %s\n", oneLine(pass.Error, 300))
		}
		if len(judged) == 0 {
			p("  nothing judged\n")
		}
		var buf strings.Builder
		tw := tabwriter.NewWriter(&buf, 0, 4, 2, ' ', 0)
		for _, s := range judged {
			verdict := "error"
			if !s.Errored() {
				pf := "fail"
				if s.Passed {
					pf = "pass"
				}
				verdict = fmt.Sprintf("%s %s (%g)", pf, s.Label, s.Score)
			}
			judge := s.Judge
			if s.Model != "" {
				judge += ", " + s.Model
			}
			_, _ = fmt.Fprintf(tw, "  %s\t%s\t%s\t%s\n", s.Scorer, scoreTarget(s), verdict, judge)
		}
		_ = tw.Flush()
		// Each reason goes under its row, which tabwriter cannot do, so
		// the aligned rows are interleaved afterwards.
		rows := strings.Split(strings.TrimSuffix(buf.String(), "\n"), "\n")
		for i, s := range judged {
			p("%s\n", strings.TrimRight(rows[i], " "))
			why := s.Reason
			if s.Errored() {
				why = "judge error: " + s.Error
			}
			if why = oneLine(why, 300); why != "" {
				p("      %s\n", why)
			}
		}
		if len(left) > 0 {
			p("  left out:\n")
			tw = tabwriter.NewWriter(w, 0, 4, 2, ' ', 0)
			for _, s := range left {
				_, _ = fmt.Fprintf(tw, "    %s\t%s\t%s\n", s.Scorer, scoreTarget(s), s.Skip)
			}
			_ = tw.Flush()
		}
	}
	if len(rs.Shown) == 1 && len(rs.Passes) > 1 {
		earlier := "1 earlier pass"
		if n := len(rs.Passes) - 1; n > 1 {
			earlier = fmt.Sprintf("%d earlier passes", n)
		}
		p("  (%s: --pass <n> or --all-passes)\n", earlier)
	}
}

// judgeTranscript finds the transcript of scorer's sandboxed judge in the
// latest pass that judged it: of the target at attempt (0 for the whole run,
// or the only target).
func judgeTranscript(ctx context.Context, st store.Store, r *store.Run, scorer string, attempt int) (string, error) {
	all, err := st.Scores(ctx, r.ID, store.ScoreFilter{All: true})
	if err != nil {
		return "", err
	}
	passes, err := st.ScoringPasses(ctx, r.ID)
	if err != nil {
		return "", err
	}
	passN := map[int64]int{}
	for _, p := range passes {
		passN[p.ID] = p.N
	}
	id := events.ShortID(r.ID)
	var named bool
	var latest int64
	var cands []*store.Score
	for _, s := range all {
		if s.Scorer != scorer && s.ScorerSlug != scorer {
			continue
		}
		named = true
		if s.Judge != store.JudgeSandboxed || s.Skip != "" {
			continue
		}
		if s.PassID > latest {
			latest, cands = s.PassID, nil
		}
		cands = append(cands, s)
	}
	switch {
	case !named:
		return "", failed(fmt.Errorf("no scorer %q has scored run %s", scorer, id))
	case len(cands) == 0:
		return "", failed(fmt.Errorf("scorer %s has no sandboxed judge in run %s: classification calls have no transcript", scorer, id))
	}
	var pick *store.Score
	var attempts []string
	for _, s := range cands {
		attempts = append(attempts, scoreTarget(s))
		if (attempt != 0 && s.Attempt == attempt) || (attempt == 0 && len(cands) == 1) {
			pick = s
		}
	}
	if pick == nil {
		if attempt == 0 {
			return "", failed(fmt.Errorf("scorer %s judged several targets in pass %d (%s): pick one with --attempt", scorer, passN[latest], strings.Join(attempts, "; ")))
		}
		return "", failed(fmt.Errorf("scorer %s did not judge attempt %d in pass %d (it judged %s)", scorer, attempt, passN[latest], strings.Join(attempts, "; ")))
	}
	t := score.Target{Kind: pick.Target, Stage: pick.Stage, Attempt: pick.Attempt}
	return score.JudgeArtifact(int64(passN[pick.PassID]), pick.ScorerSlug, t, store.KindTranscript), nil
}
