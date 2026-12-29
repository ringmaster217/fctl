package bench

import (
	"context"
	"errors"
	"fmt"
	"math"
	"slices"
	"sort"
	"time"

	"github.com/ringmaster217/fctl/pkg/events"
	"github.com/ringmaster217/fctl/pkg/score"
	"github.com/ringmaster217/fctl/pkg/store"
)

// ErrNoBenchRun is returned when a suite has no bench run to report.
var ErrNoBenchRun = errors.New("no bench run to report")

// TrialData is one trial with its run and the scores of its bench pass.
type TrialData struct {
	Trial  *store.BenchTrial
	Run    *store.Run     // nil when the trial never started
	Scores []*store.Score // the trial's bench pass
	Pass   *store.ScoringPass
}

// Data is everything a report reads: bench runs of one suite and their
// trials.
type Data struct {
	Runs   []*store.BenchRun
	Trials []TrialData
}

// PickRuns returns the bench runs a report covers: the given IDs (each a
// unique prefix), all of one suite, or by default the suite's latest
// finished bench run.
func PickRuns(ctx context.Context, st store.Store, suite string, ids []string) ([]*store.BenchRun, error) {
	if len(ids) == 0 {
		runs, err := st.ListBenchRuns(ctx, suite)
		if err != nil {
			return nil, err
		}
		for _, b := range runs {
			if b.Status == store.BenchFinished {
				return []*store.BenchRun{b}, nil
			}
		}
		if len(runs) > 0 {
			return nil, fmt.Errorf("%w: suite %s has no finished bench run (pick one with --run %s)", ErrNoBenchRun, suite, events.ShortID(runs[0].ID))
		}
		return nil, fmt.Errorf("%w: suite %s has not been run (fctl bench run %s)", ErrNoBenchRun, suite, suite)
	}
	var out []*store.BenchRun
	for _, id := range ids {
		b, err := st.GetBenchRun(ctx, id)
		if err != nil {
			return nil, err
		}
		if suite != "" && b.Suite != suite {
			return nil, fmt.Errorf("bench run %s is of suite %s, not %s", events.ShortID(b.ID), b.Suite, suite)
		}
		if len(out) > 0 && b.Suite != out[0].Suite {
			return nil, fmt.Errorf("bench runs %s and %s are of different suites (%s, %s)", events.ShortID(out[0].ID), events.ShortID(b.ID), out[0].Suite, b.Suite)
		}
		if !slices.ContainsFunc(out, func(x *store.BenchRun) bool { return x.ID == b.ID }) {
			out = append(out, b)
		}
	}
	return out, nil
}

// Load reads the trials, runs and bench-pass scores of bench runs.
func Load(ctx context.Context, st store.Store, runs []*store.BenchRun) (*Data, error) {
	d := &Data{Runs: runs}
	for _, b := range runs {
		trials, err := st.BenchTrials(ctx, b.ID)
		if err != nil {
			return nil, err
		}
		for _, t := range trials {
			td := TrialData{Trial: t}
			if p := t.Pruned; p != nil {
				// fctl runs prune deleted the run; its summary stayed.
				td.Run, td.Pass, td.Scores = p.Run, p.Pass, p.Scores
				d.Trials = append(d.Trials, td)
				continue
			}
			if t.RunID != "" {
				r, err := st.GetRun(ctx, t.RunID)
				if err != nil && !errors.Is(err, store.ErrNotFound) {
					return nil, err
				}
				td.Run = r
			}
			if t.PassID != 0 && td.Run != nil {
				if td.Scores, err = st.Scores(ctx, t.RunID, store.ScoreFilter{Pass: t.PassID}); err != nil {
					return nil, err
				}
				passes, err := st.ScoringPasses(ctx, t.RunID)
				if err != nil {
					return nil, err
				}
				for _, p := range passes {
					if p.ID == t.PassID {
						td.Pass = p
					}
				}
			}
			d.Trials = append(d.Trials, td)
		}
	}
	return d, nil
}

// Stat is a mean over n values, with the sample standard deviation when
// n > 1.
type Stat struct {
	N      int     `json:"n"`
	Mean   float64 `json:"mean"`
	StdDev float64 `json:"stdDev,omitempty"`
}

func stat(xs []float64) Stat {
	s := Stat{N: len(xs)}
	if s.N == 0 {
		return s
	}
	for _, x := range xs {
		s.Mean += x
	}
	s.Mean /= float64(s.N)
	if s.N > 1 {
		var v float64
		for _, x := range xs {
			d := x - s.Mean
			// The conversion stops a fused multiply-add, which rounds
			// differently on arm64 than on amd64.
			v += float64(d * d)
		}
		s.StdDev = math.Sqrt(v / float64(s.N-1))
	}
	return s
}

// ScorerStat is one factory scorer's results in a configuration.
type ScorerStat struct {
	Scorer   string  `json:"scorer"`
	Score    Stat    `json:"score"`
	Passed   int     `json:"passed"`
	PassRate float64 `json:"passRate"`
}

// ConfigReport is one configuration's figures.
type ConfigReport struct {
	Configuration string  `json:"configuration"`
	Trials        int     `json:"trials"` // trials that ended, errored ones included
	Passed        int     `json:"passed"`
	Failed        int     `json:"failed"`
	Incomplete    int     `json:"incomplete"`
	Errored       int     `json:"errored"`
	Pending       int     `json:"pending,omitempty"` // never ran (a cancelled bench run)
	PassRate      float64 `json:"passRate"`          // passed out of trials that did not error
	// Correctness is the correctness score over trials that did not
	// error; an incomplete trial counts as 0.
	Correctness   Stat         `json:"correctness"`
	Scorers       []ScorerStat `json:"scorers"`
	MedianSeconds float64      `json:"medianSeconds"`
	MeanTokens    float64      `json:"meanTokens"`
	// The costs are null when a run or judge they cover reported none: a
	// partial sum would read as a cheaper configuration.
	MeanCostUSD  *float64 `json:"meanCostUsd"`
	TotalCostUSD *float64 `json:"totalCostUsd"`
	JudgeCostUSD *float64 `json:"judgeCostUsd"` // every judge of every trial
}

// TaskCell is one task in one configuration, for --by-task.
type TaskCell struct {
	Trials      int      `json:"trials"`
	Passed      int      `json:"passed"`
	Errored     int      `json:"errored,omitempty"`
	Correctness Stat     `json:"correctness"`
	Statuses    []string `json:"statuses"`
}

// Report is a suite's results over one or more bench runs.
type Report struct {
	Suite          string                         `json:"suite"`
	SuiteName      string                         `json:"suiteName"`
	Runs           []*store.BenchRun              `json:"benchRuns"`
	Warnings       []string                       `json:"warnings"`
	Unpinned       []string                       `json:"unpinned"` // repositories some trial started from a default branch
	Configurations []*ConfigReport                `json:"configurations"`
	Tasks          []string                       `json:"tasks"`
	ByTask         map[string]map[string]TaskCell `json:"byTask"` // configuration → task → cell
}

// Compute makes the report from loaded data, from trial records, scores
// and run usage only. Incomplete trials count as not passing; errored
// trials are left out of the means and counted apart.
func Compute(d *Data) *Report {
	r := &Report{Runs: d.Runs, Warnings: []string{}, Unpinned: []string{}, ByTask: map[string]map[string]TaskCell{}}
	if len(d.Runs) > 0 {
		r.Suite, r.SuiteName = d.Runs[0].Suite, d.Runs[0].SuiteName
	}
	hashes := map[string]bool{}
	for _, b := range d.Runs {
		hashes[b.FactoryHash] = true
		for _, c := range b.Configurations {
			if !slices.ContainsFunc(r.Configurations, func(x *ConfigReport) bool { return x.Configuration == c }) {
				r.Configurations = append(r.Configurations, &ConfigReport{Configuration: c, Scorers: []ScorerStat{}})
			}
		}
		for _, t := range b.Tasks {
			if !slices.Contains(r.Tasks, t) {
				r.Tasks = append(r.Tasks, t)
			}
		}
	}
	if len(hashes) > 1 {
		r.Warnings = append(r.Warnings, "the bench runs used different factories (their hashes differ): the figures mix them")
	}
	type acc struct {
		corr, secs, tokens, cost []float64
		scorers                  map[string][]*store.Score
		order                    []string
		total, judge             events.Usage
		costUnknown              bool // a run in the mean reported no cost
	}
	accs := map[string]*acc{}
	cells := map[string]map[string][]float64{}
	for _, cr := range r.Configurations {
		accs[cr.Configuration] = &acc{scorers: map[string][]*store.Score{}}
		r.ByTask[cr.Configuration] = map[string]TaskCell{}
		cells[cr.Configuration] = map[string][]float64{}
	}
	for _, td := range d.Trials {
		t := td.Trial
		cr := find(r.Configurations, t.Configuration)
		if cr == nil {
			continue
		}
		a := accs[t.Configuration]
		cell := r.ByTask[t.Configuration][t.Task]
		cell.Statuses = append(cell.Statuses, t.Status)
		switch t.Status {
		case store.TrialPending, store.TrialRunning:
			cr.Pending++
			r.ByTask[t.Configuration][t.Task] = cell
			continue
		case store.TrialPassed:
			cr.Passed++
			cell.Passed++
		case store.TrialFailed:
			cr.Failed++
		case store.TrialIncomplete:
			cr.Incomplete++
		case store.TrialErrored:
			cr.Errored++
			cell.Errored++
		}
		cr.Trials++
		cell.Trials++
		if td.Pass != nil {
			a.judge = a.judge.Add(td.Pass.Usage)
		}
		if run := td.Run; run != nil {
			for _, b := range run.Bases {
				if b.Unpinned && !slices.Contains(r.Unpinned, b.Repo) {
					r.Unpinned = append(r.Unpinned, b.Repo)
				}
			}
			a.total = a.total.Add(run.Usage)
		}
		if t.Status == store.TrialErrored {
			r.ByTask[t.Configuration][t.Task] = cell
			continue
		}
		c := 0.0
		for _, s := range td.Scores {
			if s.ScorerSlug == score.CorrectnessSlug && s.Scorer == score.CorrectnessName {
				if s.Judged() {
					c = s.Score
				}
				continue
			}
			if !s.Judged() {
				continue
			}
			if _, ok := a.scorers[s.Scorer]; !ok {
				a.order = append(a.order, s.Scorer)
			}
			a.scorers[s.Scorer] = append(a.scorers[s.Scorer], s)
		}
		a.corr = append(a.corr, c)
		cells[t.Configuration][t.Task] = append(cells[t.Configuration][t.Task], c)
		if run := td.Run; run != nil {
			if !run.EndedAt.IsZero() {
				a.secs = append(a.secs, run.EndedAt.Sub(run.StartedAt).Seconds())
			}
			a.tokens = append(a.tokens, float64(run.Usage.Total()))
			a.cost = append(a.cost, run.Usage.CostUSD)
			a.costUnknown = a.costUnknown || run.Usage.CostUnknown
		}
		r.ByTask[t.Configuration][t.Task] = cell
	}
	for _, cr := range r.Configurations {
		a := accs[cr.Configuration]
		if n := cr.Trials - cr.Errored; n > 0 {
			cr.PassRate = float64(cr.Passed) / float64(n)
		}
		cr.Correctness = stat(a.corr)
		cr.MedianSeconds = median(a.secs)
		cr.MeanTokens = stat(a.tokens).Mean
		if !a.costUnknown {
			mean := stat(a.cost).Mean
			cr.MeanCostUSD = &mean
		}
		cr.TotalCostUSD, cr.JudgeCostUSD = knownCost(a.total), knownCost(a.judge)
		if cr.MeanCostUSD == nil || cr.TotalCostUSD == nil || cr.JudgeCostUSD == nil {
			r.Warnings = append(r.Warnings, fmt.Sprintf("some calls in configuration %s reported no cost, so its cost is unknown: do not compare configurations by cost", cr.Configuration))
		}
		for _, name := range a.order {
			ss := a.scorers[name]
			st := ScorerStat{Scorer: name}
			var xs []float64
			for _, s := range ss {
				xs = append(xs, s.Score)
				if s.Passed {
					st.Passed++
				}
			}
			st.Score = stat(xs)
			st.PassRate = float64(st.Passed) / float64(len(ss))
			cr.Scorers = append(cr.Scorers, st)
		}
		for task, cell := range r.ByTask[cr.Configuration] {
			cell.Correctness = stat(cells[cr.Configuration][task])
			r.ByTask[cr.Configuration][task] = cell
		}
	}
	sort.Strings(r.Unpinned)
	return r
}

// knownCost is u's cost, or nil when part of it went unreported.
func knownCost(u events.Usage) *float64 {
	if u.CostUnknown {
		return nil
	}
	return &u.CostUSD
}

func find(crs []*ConfigReport, name string) *ConfigReport {
	for _, c := range crs {
		if c.Configuration == name {
			return c
		}
	}
	return nil
}

func median(xs []float64) float64 {
	if len(xs) == 0 {
		return 0
	}
	s := slices.Clone(xs)
	slices.Sort(s)
	if n := len(s); n%2 == 1 {
		return s[n/2]
	}
	return (s[len(s)/2-1] + s[len(s)/2]) / 2
}

// Summary is one bench run in fctl bench list.
type Summary struct {
	Run       *store.BenchRun `json:"benchRun"`
	Trials    int             `json:"trials"`
	Ended     int             `json:"ended"` // trials that are not pending
	Passed    int             `json:"passed"`
	Errored   int             `json:"errored"`
	CostUSD   *float64        `json:"costUsd"` // trial runs and their judges; null when unknown
	Duration  time.Duration   `json:"-"`
	DurationS float64         `json:"seconds,omitempty"`
}

// Summarize counts a bench run's trials and adds up its cost.
func Summarize(ctx context.Context, st store.Store, b *store.BenchRun) (Summary, error) {
	d, err := Load(ctx, st, []*store.BenchRun{b})
	if err != nil {
		return Summary{}, err
	}
	s := Summary{Run: b}
	var spent events.Usage
	for _, td := range d.Trials {
		s.Trials++
		switch td.Trial.Status {
		case store.TrialPending, store.TrialRunning:
			continue
		case store.TrialPassed:
			s.Passed++
		case store.TrialErrored:
			s.Errored++
		}
		s.Ended++
		if td.Run != nil {
			spent = spent.Add(td.Run.Usage)
		}
		if td.Pass != nil {
			spent = spent.Add(td.Pass.Usage)
		}
	}
	s.CostUSD = knownCost(spent)
	if !b.EndedAt.IsZero() {
		s.Duration = b.EndedAt.Sub(b.StartedAt)
		s.DurationS = s.Duration.Seconds()
	}
	return s, nil
}
