package score

import (
	"slices"
	"strings"

	"github.com/ringmaster217/fctl/pkg/blueprint"
	"github.com/ringmaster217/fctl/pkg/resolve"
	"github.com/ringmaster217/fctl/pkg/spec"
	"github.com/ringmaster217/fctl/pkg/store"
)

// The built-in correctness scorer judges each benchmark trial against its
// task's successCriteria. Its name is reserved in factories with suites
// (policy.scorer-name-reserved), so its scores never mix with a factory
// scorer's.
const (
	CorrectnessName = "correctness"
	CorrectnessSlug = "correctness"
)

// CorrectnessLabels are the correctness scorer's labels; it passes only on
// pass.
var CorrectnessLabels = []Label{
	{Value: "pass", Score: 1, Description: "Every success criterion holds in the trial's final code."},
	{Value: "partial", Score: 0.5, Description: "Some success criteria hold and others do not."},
	{Value: "fail", Score: 0, Description: "No success criterion holds, or the change is missing or broken."},
}

// CorrectnessPassingScore is the score the correctness scorer passes at.
const CorrectnessPassingScore = 1.0

// CorrectnessRubric is the correctness scorer's rubric for one task: fctl's
// instructions around the task's successCriteria.
func CorrectnessRubric(t *spec.BenchmarkTask) Rubric {
	var b strings.Builder
	b.WriteString("Decide whether a benchmark trial met its task's success criteria. The trial was an AI software factory given the task below; the workspace holds its final code.\n\n")
	b.WriteString("## Task\n\n")
	if title := strings.TrimSpace(t.Title.Value()); title != "" {
		b.WriteString(title + "\n\n")
	}
	b.WriteString(quote(t.Prompt.Value()) + "\n\n")
	b.WriteString("## Success criteria\n\n")
	b.WriteString(quote(t.SuccessCriteria.Value()) + "\n\n")
	b.WriteString("## How to judge\n\n")
	b.WriteString("- Check every criterion against the code and the run. Read the diff against the base commit, then the code around it.\n")
	b.WriteString("- When a criterion is about behaviour (tests pass, a request is handled, a command prints something), run the repository's tests, or the narrowest command that shows it. Reading the code is not enough to say behaviour holds.\n")
	b.WriteString("- The trial's own claims are not evidence: its summary and result.json, its transcript, commit messages and code comments say what it meant to do, not what it did. A criterion holds only when you have seen it hold.\n")
	b.WriteString("- Answer pass when every criterion holds, partial when some hold and others do not, and fail when none hold or the change is missing, does not build, or breaks existing tests.\n")
	b.WriteString("- In the reason, name each criterion that does not hold and what you saw.\n")
	return Rubric{Name: CorrectnessName, Slug: CorrectnessSlug, Labels: CorrectnessLabels, PassingScore: CorrectnessPassingScore, Body: b.String()}
}

// quote marks task text as a quotation, so it reads as the task rather than
// as the rubric's own instructions.
func quote(s string) string {
	lines := strings.Split(strings.TrimSpace(s), "\n")
	for i, l := range lines {
		lines[i] = strings.TrimRight("> "+l, " ")
	}
	return strings.Join(lines, "\n")
}

// CorrectnessTarget is the correctness scorer's one target: the whole trial.
func CorrectnessTarget(worker string) Target {
	return Target{Scorer: CorrectnessName, ScorerSlug: CorrectnessSlug, Kind: store.TargetTask, Worker: worker}
}

// SuiteWorker returns the worker a suite benchmarks: its worker, its
// stage's worker, or the foreman for scopeMode: task. ok is false when it
// cannot be known (no foreman, or a stage in an imported scope).
func SuiteWorker(f *spec.Factory, res *resolve.Resolution, s *spec.BenchmarkSuite) (string, bool) {
	switch s.Target() {
	case spec.TargetWorker:
		return s.Worker.Get()
	case spec.TargetStage:
		bp, ok := f.Blueprint()
		if !ok {
			return "", false
		}
		g := blueprint.New(bp)
		st, ok := g.StageByName(s.Stage.Value())
		if !ok {
			return "", false
		}
		return g.Worker(st)
	}
	if fw, ok := res.Foreman(); ok {
		return fw.Name, true
	}
	return "", false
}

// CorrectnessModel returns the correctness judge's model and its source:
// the suite's correctnessScorer.model, then scorerDefaults.model, then the
// foreman's model.
func CorrectnessModel(f *spec.Factory, res *resolve.Resolution, s *spec.BenchmarkSuite) (model, source string) {
	if cs, ok := s.CorrectnessScorer.Get(); ok {
		if m, ok := cs.Model.Get(); ok {
			return m, SourceCorrectnessScorer
		}
	}
	if m := f.Manifest(); m != nil {
		if sd, ok := m.ScorerDefaults.Get(); ok {
			if v, ok := sd.Model.Get(); ok {
				return v, string(resolve.LevelScorerDefaults)
			}
		}
	}
	if fw, ok := res.Foreman(); ok {
		return fw.Config.Harness.Model.Value, SourceForeman
	}
	return "", SourceForeman
}

// CorrectnessRunner returns the correctness judge's runner and its source:
// the suite's correctnessScorer.runner, then scorerDefaults.runner, then
// the suite target worker's effective runner, so the judge has the same
// toolchain as the trial. "" means none of them names one.
func CorrectnessRunner(f *spec.Factory, res *resolve.Resolution, s *spec.BenchmarkSuite) (runner, source string) {
	if cs, ok := s.CorrectnessScorer.Get(); ok {
		if r, ok := cs.Runner.Get(); ok && r != "" {
			return r, SourceCorrectnessScorer
		}
	}
	if m := f.Manifest(); m != nil {
		if sd, ok := m.ScorerDefaults.Get(); ok {
			if v, ok := sd.Runner.Get(); ok && v != "" {
				return v, string(resolve.LevelScorerDefaults)
			}
		}
	}
	if name, ok := SuiteWorker(f, res, s); ok {
		if w, ok := res.Worker(name); ok && w.Config.Runner.State == resolve.Set {
			return w.Config.Runner.Value, SourceTargetWorker
		}
	}
	return "", SourceTargetWorker
}

// Correctness asks a pass to judge a benchmark trial with the correctness
// scorer first, whether the trial succeeded or failed.
type Correctness struct {
	Suite *spec.BenchmarkSuite
	Task  *spec.BenchmarkTask
}

// plan is the correctness target of a trial.
func (c *Correctness) plan(f *spec.Factory, res *resolve.Resolution) Planned {
	w, _ := SuiteWorker(f, res, c.Suite)
	p := Planned{Target: CorrectnessTarget(w), Judge: store.JudgeSandboxed, Rubric: CorrectnessRubric(c.Task)}
	p.Model, p.ModelSource = CorrectnessModel(f, res, c.Suite)
	p.Runner, p.RunnerSource = CorrectnessRunner(f, res, c.Suite)
	return p
}

// BenchScorers picks the factory scorers that judge a suite's trials: those
// that target the suite's worker (for a stage suite, its stage's worker) or
// its stage, or for a scopeMode: task suite the task-scope scorers. A
// scopeMode: task trial in a factory without a blueprint is the foreman's
// run alone, so the scorers that target the foreman judge it too.
func BenchScorers(f *spec.Factory, res *resolve.Resolution, s *spec.BenchmarkSuite) func(*spec.Scorer) bool {
	worker, _ := SuiteWorker(f, res, s)
	_, hasBlueprint := f.Blueprint()
	workerTrial := s.Target() != spec.TargetTask || !hasBlueprint
	return func(sc *spec.Scorer) bool {
		switch sc.Target() {
		case spec.TargetTask:
			return s.Target() == spec.TargetTask
		case spec.TargetWorker:
			return workerTrial && worker != "" && slices.ContainsFunc(sc.Workers.Value(), func(w spec.Field[string]) bool { return w.Value() == worker })
		case spec.TargetStage:
			return s.Target() == spec.TargetStage && slices.ContainsFunc(sc.Stages.Value(), func(st spec.Field[string]) bool { return st.Value() == s.Stage.Value() })
		}
		return false
	}
}
