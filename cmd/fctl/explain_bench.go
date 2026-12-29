package main

import (
	"fmt"
	"slices"
	"strings"

	"github.com/ringmaster217/fctl/pkg/bench"
	"github.com/ringmaster217/fctl/pkg/harness"
	"github.com/ringmaster217/fctl/pkg/resolve"
	"github.com/ringmaster217/fctl/pkg/score"
	"github.com/ringmaster217/fctl/pkg/spec"
)

// suiteExplain is one benchmark suite in validate --explain: what it
// benchmarks and how its trials are judged for correctness.
type suiteExplain struct {
	Suite          string             `json:"suite"`
	Path           string             `json:"path"`
	Target         string             `json:"target"`
	Worker         string             `json:"worker,omitempty"`
	Configurations []configModels     `json:"configurations"`
	Correctness    correctnessExplain `json:"correctness"`
	Pins           []taskPins         `json:"pins"`
}

type taskPins struct {
	Task string            `json:"task"`
	Pins map[string]string `json:"pins"`
}

// scorerExplain is how a scorer judges, in validate --explain.
type scorerExplain struct {
	Scorer       string  `json:"scorer"`
	Targets      string  `json:"targets"`
	Judge        string  `json:"judge"`
	Model        string  `json:"model"`
	ModelSource  string  `json:"modelSource"`
	Runner       string  `json:"runner,omitempty"`
	RunnerSource string  `json:"runnerSource,omitempty"`
	SamplingRate float64 `json:"samplingRate"`
	SamplingFrom string  `json:"samplingSource"`
	// Egress is what a sandboxed judge may reach: the factory's top-level
	// networkPolicy (scorers declare none). Nil for classification calls.
	Egress *resolve.Egress `json:"egress,omitempty"`
	// JudgeHarness is the harness type a sandboxed judge runs on.
	JudgeHarness string `json:"-"`
}

// judgeHarness is the harness type judges run on: the foreman's.
func judgeHarness(res *resolve.Resolution) string {
	if fw, ok := res.Foreman(); ok {
		return harnessType(&fw.Config)
	}
	return harness.Default
}

func explainScorers(f *spec.Factory, res *resolve.Resolution) map[string]scorerExplain {
	out := map[string]scorerExplain{}
	for _, s := range f.Scorers() {
		e := scorerExplain{Scorer: s.Slug, Judge: "classification", SamplingRate: s.SamplingRate.Or(100), SamplingFrom: "(default)"}
		if s.SamplingRate.IsSet() {
			e.SamplingFrom = resolve.Source{Level: resolve.LevelScorer, Pos: s.SamplingRate.Pos()}.String()
		}
		names := func(fs []spec.Field[string]) string {
			var ns []string
			for _, x := range fs {
				ns = append(ns, x.Value())
			}
			return strings.Join(ns, ", ")
		}
		switch s.Target() {
		case spec.TargetWorker:
			e.Targets = "workers " + names(s.Workers.Value())
		case spec.TargetStage:
			e.Targets = "stages " + names(s.Stages.Value())
		default:
			e.Targets = "the whole run (scopeMode: task)"
		}
		e.Model, e.ModelSource = score.JudgeModel(res, s.Slug)
		if e.Runner, e.RunnerSource = score.JudgeRunner(res, s.Slug); e.Runner != "" {
			e.Judge = "sandboxed"
			judge := judgeHarness(res)
			eg := resolve.EgressOf(resolve.FactoryNetworkPolicy(f), harness.Builtin.PlatformHosts(judge))
			e.JudgeHarness = judge
			e.Egress = &eg
		}
		out[s.Slug] = e
	}
	return out
}

func judgeRows(e scorerExplain) []explainRow {
	model := e.Model
	if model == "" {
		model = "(backend default)"
	}
	judge := e.Judge
	if e.Runner != "" {
		judge += " on " + e.Runner
	}
	src := ""
	if e.Runner != "" {
		src = e.RunnerSource
	}
	rows := []explainRow{
		{label: "targets", value: e.Targets},
		{label: "judge", value: judge, source: src},
	}
	if e.Egress != nil {
		rows = append(rows, egressRows("judge egress", *e.Egress, e.JudgeHarness)...)
	}
	return append(rows,
		explainRow{label: "judge model", value: model, source: e.ModelSource},
		explainRow{label: "sampling", value: fmt.Sprintf("%g%%", e.SamplingRate), source: e.SamplingFrom},
	)
}

type correctnessExplain struct {
	Judge        string `json:"judge"`
	Model        string `json:"model"`
	ModelSource  string `json:"modelSource"`
	Runner       string `json:"runner"`
	RunnerSource string `json:"runnerSource"`
}

func explainSuites(f *spec.Factory, res *resolve.Resolution) []suiteExplain {
	var out []suiteExplain
	for _, s := range f.Suites() {
		e := suiteExplain{Suite: s.Slug, Path: s.Path}
		switch s.Target() {
		case spec.TargetWorker:
			e.Target = "worker " + s.Worker.Value()
		case spec.TargetStage:
			e.Target = "stage " + s.Stage.Value()
		default:
			e.Target = "scopeMode task"
		}
		e.Worker, _ = score.SuiteWorker(f, res, s)
		e.Configurations = effectiveModels(res, suitePlan(f, res, s))
		for _, t := range f.Tasks(s.Slug) {
			e.Pins = append(e.Pins, taskPins{Task: t.Slug, Pins: bench.Pins(t)})
		}
		c := &e.Correctness
		c.Judge = "sandboxed"
		c.Model, c.ModelSource = score.CorrectnessModel(f, res, s)
		c.Runner, c.RunnerSource = score.CorrectnessRunner(f, res, s)
		out = append(out, e)
	}
	return out
}

// suitePlan is the whole-suite plan of s, for its configurations' models.
func suitePlan(f *spec.Factory, res *resolve.Resolution, s *spec.BenchmarkSuite) *bench.Plan {
	p := &bench.Plan{Suite: s, Configurations: resolve.Configurations(s), Overrides: map[string][]resolve.WorkerOverride{}}
	p.Worker, _ = score.SuiteWorker(f, res, s)
	for _, c := range p.Configurations {
		p.Overrides[c], _ = resolve.ConfigurationOverrides(s, c)
	}
	return p
}

func suiteBlocks(suites []suiteExplain) []explainBlock {
	var out []explainBlock
	for _, s := range suites {
		target := s.Target
		if s.Worker != "" && s.Target != "worker "+s.Worker {
			target += " (worker " + s.Worker + ")"
		}
		c := s.Correctness
		model, runner := c.Model, c.Runner
		if model == "" {
			model = "(backend default)"
		}
		if runner == "" {
			runner = "(none: trials cannot be judged)"
		}
		rows := []explainRow{{label: "target", value: target}}
		for _, cm := range s.Configurations {
			for i, wm := range cm.Workers {
				label := ""
				if i == 0 {
					label = "configuration " + cm.Configuration
				}
				rows = append(rows, explainRow{label: label, value: wm.Worker + ": " + wm.Harness + " " + wm.Model, source: wm.Source})
			}
		}
		rows = append(rows,
			explainRow{label: "correctness model", value: model, source: c.ModelSource},
			explainRow{label: "correctness runner", value: runner, source: c.RunnerSource})
		for _, tp := range s.Pins {
			var pins []string
			for repo, sha := range tp.Pins {
				if len(sha) > 7 {
					sha = sha[:7]
				}
				pins = append(pins, repo+"@"+sha)
			}
			slices.Sort(pins)
			if len(pins) == 0 {
				pins = []string{"(no pins: default branches)"}
			}
			rows = append(rows, explainRow{label: "task " + tp.Task, value: strings.Join(pins, ", ")})
		}
		out = append(out, explainBlock{header: fmt.Sprintf("benchmark %s (%s)", s.Suite, s.Path), rows: rows})
	}
	return out
}
