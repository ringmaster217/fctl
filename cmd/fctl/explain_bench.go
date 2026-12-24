package main

import (
	"fmt"

	"github.com/ringmaster217/fctl/pkg/resolve"
	"github.com/ringmaster217/fctl/pkg/score"
	"github.com/ringmaster217/fctl/pkg/spec"
)

// suiteExplain is one benchmark suite in validate --explain: what it
// benchmarks and how its trials are judged for correctness.
type suiteExplain struct {
	Suite       string             `json:"suite"`
	Path        string             `json:"path"`
	Target      string             `json:"target"`
	Worker      string             `json:"worker,omitempty"`
	Correctness correctnessExplain `json:"correctness"`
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
		c := &e.Correctness
		c.Judge = "sandboxed"
		c.Model, c.ModelSource = score.CorrectnessModel(f, res, s)
		c.Runner, c.RunnerSource = score.CorrectnessRunner(f, res, s)
		out = append(out, e)
	}
	return out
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
		out = append(out, explainBlock{
			header: fmt.Sprintf("benchmark %s (%s)", s.Suite, s.Path),
			rows: []explainRow{
				{label: "target", value: target},
				{label: "correctness model", value: model, source: c.ModelSource},
				{label: "correctness runner", value: runner, source: c.RunnerSource},
			},
		})
	}
	return out
}
