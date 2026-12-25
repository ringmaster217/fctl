package score

import (
	"crypto/sha256"
	"encoding/binary"
	"fmt"
	"slices"
	"strconv"

	"github.com/ringmaster217/fctl/pkg/events"
	"github.com/ringmaster217/fctl/pkg/resolve"
	"github.com/ringmaster217/fctl/pkg/spec"
	"github.com/ringmaster217/fctl/pkg/store"
)

// Label is one classification label of a rubric.
type Label struct {
	Value       string  `json:"value"`
	Score       float64 `json:"score"`
	Description string  `json:"description,omitempty"`
}

// Rubric is what a judge needs from a scorer: its labels, passing score and
// rubric text. The built-in correctness scorer has one too.
type Rubric struct {
	Name         string
	Slug         string
	Labels       []Label
	PassingScore float64
	Body         string
}

// RubricOf reads a factory scorer's rubric.
func RubricOf(s *spec.Scorer) Rubric {
	r := Rubric{Name: s.Name.Value(), Slug: s.Slug, PassingScore: s.PassingScore.Value(), Body: s.Body}
	for _, l := range s.Labels.Value() {
		r.Labels = append(r.Labels, Label{Value: l.Value.Value(), Score: l.Score.Value(), Description: l.Description.Value()})
	}
	return r
}

// Decide maps a label to its score and whether it passes. ok is false for a
// label the rubric does not have.
func (r Rubric) Decide(label string) (score float64, passed, ok bool) {
	i := slices.IndexFunc(r.Labels, func(l Label) bool { return l.Value == label })
	if i < 0 {
		return 0, false, false
	}
	s := r.Labels[i].Score
	return s, s >= r.PassingScore, true
}

// Values returns the label values, in order.
func (r Rubric) Values() []string {
	out := make([]string, len(r.Labels))
	for i, l := range r.Labels {
		out[i] = l.Value
	}
	return out
}

// Reasons a target is left out.
const (
	SkipNotFinished = "the run did not finish"
	SkipCancelled   = "the run was cancelled"
	SkipRunFailed   = "the run failed; task-scope scorers judge succeeded runs only"
	SkipScript      = "script stage"
	SkipSkipped     = "the stage was skipped"
	SkipFailed      = "the attempt failed"
	SkipUnfinished  = "the attempt did not finish"
	SkipSampledOut  = "sampled out"
	SkipDisabled    = "samplingRate is 0: automatic scoring is off"
)

// Skip is a target left out, and why.
type Skip struct {
	Target
	Reason     string
	SampledOut bool
}

// Selection is what a scoring pass judges, and what it leaves out.
type Selection struct {
	Targets []Target
	Skipped []Skip
	// Rubrics holds each selected scorer's rubric, by slug.
	Rubrics map[string]Rubric
}

// SelectOptions adjust Targets.
type SelectOptions struct {
	// Sample applies each scorer's samplingRate; without it every target is
	// judged (fctl score, benchmarks).
	Sample bool
	// Only, when set, keeps only the scorers it accepts.
	Only func(*spec.Scorer) bool
}

// Targets lists what each of f's scorers judges in the run h describes,
// with the reason for anything left out. A workers scorer judges every
// finished agent attempt of a listed worker; a stages scorer every finished
// attempt of a listed stage (a nested-scope stage covers its inner stages);
// a scopeMode: task scorer the whole run, once, when it succeeded.
func Targets(f *spec.Factory, h *History, opts SelectOptions) Selection {
	sel := Selection{Rubrics: map[string]Rubric{}}
	run := h.Run
	for _, s := range f.Scorers() {
		if opts.Only != nil && !opts.Only(s) {
			continue
		}
		r := RubricOf(s)
		sel.Rubrics[s.Slug] = r
		base := Target{Scorer: r.Name, ScorerSlug: s.Slug}
		var cands []Skip // targets, with Reason set when left out
		switch s.Target() {
		case spec.TargetTask:
			t := base
			t.Kind = store.TargetTask
			cands = append(cands, Skip{Target: t, Reason: runReason(run, true)})
		case spec.TargetWorker:
			names := fieldStrings(s.Workers.Value())
			for _, at := range h.Attempts {
				if !slices.Contains(names, at.Worker) || at.Kind == events.KindScope || at.Kind == events.KindScript {
					continue
				}
				cands = append(cands, attemptCandidate(base, store.TargetWorkers, at, run))
			}
		case spec.TargetStage:
			names := fieldStrings(s.Stages.Value())
			for _, at := range h.Attempts {
				if !slices.Contains(names, at.Stage) {
					continue
				}
				cands = append(cands, attemptCandidate(base, store.TargetStages, at, run))
			}
		}
		rate := s.SamplingRate.Or(100)
		for _, c := range cands {
			switch {
			case c.Reason != "":
				sel.Skipped = append(sel.Skipped, c)
			case opts.Sample && rate <= 0:
				c.Reason, c.SampledOut = SkipDisabled, true
				sel.Skipped = append(sel.Skipped, c)
			case opts.Sample && !Sampled(run.ID, r.Name, c.Stage, c.Attempt, rate):
				c.Reason, c.SampledOut = SkipSampledOut, true
				sel.Skipped = append(sel.Skipped, c)
			default:
				sel.Targets = append(sel.Targets, c.Target)
			}
		}
	}
	return sel
}

func fieldStrings(fs []spec.Field[string]) []string {
	out := make([]string, 0, len(fs))
	for _, f := range fs {
		out = append(out, f.Value())
	}
	return out
}

// runReason says why nothing in a run is judged, or "".
func runReason(run *store.Run, task bool) string {
	switch run.Status {
	case store.StatusSucceeded:
		return ""
	case store.StatusFailed:
		if task {
			return SkipRunFailed
		}
		return ""
	case store.StatusCancelled:
		return SkipCancelled
	}
	return SkipNotFinished
}

func attemptCandidate(base Target, kind string, at *Attempt, run *store.Run) Skip {
	t := base
	t.Kind, t.Stage, t.Scope, t.Worker, t.Attempt = kind, at.Stage, at.Scope, at.Worker, at.N
	c := Skip{Target: t}
	switch {
	case runReason(run, false) != "":
		c.Reason = runReason(run, false)
	case at.Kind == events.KindScript:
		c.Reason = SkipScript
	case at.Status == AttemptSkipped:
		c.Reason = SkipSkipped
	case at.Status == AttemptFailed:
		c.Reason = SkipFailed
	case at.Status != AttemptFinished:
		c.Reason = SkipUnfinished
	}
	return c
}

// Sampled reports whether a target is in a scorer's sample: it is when
// sha256(run ID, scorer name, stage, attempt) mod 10000 is below
// samplingRate × 100. The same run gives the same sample everywhere, so a
// re-score with --sample compares like with like.
func Sampled(runID, scorer, stage string, attempt int, rate float64) bool {
	if rate >= 100 {
		return true
	}
	if rate <= 0 {
		return false
	}
	h := sha256.New()
	for _, part := range []string{runID, scorer, stage, strconv.Itoa(attempt)} {
		h.Write([]byte(part))
		h.Write([]byte{0})
	}
	sum := h.Sum(nil)
	v := binary.BigEndian.Uint64(sum[:8]) % 10000
	return float64(v) < rate*100
}

// Judge model sources beyond the cascade levels.
const (
	SourceForeman           = "foreman"           // the foreman's model, when no scorer level sets one
	SourceCorrectnessScorer = "correctnessScorer" // a suite's correctnessScorer
	SourceTargetWorker      = "target worker"     // the suite target worker's runner
)

// JudgeModel returns a scorer's effective judge model and where it came
// from: the scorer, then scorerDefaults, then the foreman's model ("" when
// the factory has no foreman: the backend's default).
func JudgeModel(res *resolve.Resolution, slug string) (model, source string) {
	if s, ok := res.Scorer(slug); ok && s.Config.Model.State == resolve.Set {
		return s.Config.Model.Value, string(s.Config.Model.Source.Level)
	}
	if fw, ok := res.Foreman(); ok {
		return fw.Config.Harness.Model.Value, SourceForeman
	}
	return "", SourceForeman
}

// JudgeRunner returns a scorer's effective runner and its source; "" means
// the scorer is judged by a classification call.
func JudgeRunner(res *resolve.Resolution, slug string) (runner, source string) {
	if s, ok := res.Scorer(slug); ok && s.Config.Runner.State == resolve.Set && s.Config.Runner.Value != "" {
		return s.Config.Runner.Value, string(s.Config.Runner.Source.Level)
	}
	return "", ""
}

// String describes a skip in one line.
func (s Skip) String() string {
	return fmt.Sprintf("%s: %s: %s", s.Scorer, s.Label(), s.Reason)
}
