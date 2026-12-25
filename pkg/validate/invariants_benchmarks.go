package validate

import (
	"fmt"

	"github.com/ringmaster217/fctl/pkg/diag"
	"github.com/ringmaster217/fctl/pkg/spec"
)

// checkSuiteNamesUnique reports each suite that reuses an earlier name.
func checkSuiteNamesUnique(env *checkEnv, c *diag.Collector) {
	first := map[string]string{}
	for _, s := range env.f.Suites() {
		name := s.Name.Value()
		if path, dup := first[name]; dup {
			c.Add(diag.Diagnostic{
				Code:    diag.BenchmarkSuiteNameDuplicate,
				Pos:     s.Name.Pos(),
				Message: fmt.Sprintf("suite name %q is already used by %s; suite names must be unique", name, path),
				Hint:    "rename one of the suites",
			})
			continue
		}
		first[name] = s.Path
	}
}

// checkSuiteWorker reports a suite whose worker does not exist.
func checkSuiteWorker(env *checkEnv, c *diag.Collector) {
	for _, s := range env.f.Suites() {
		name, ok := s.Worker.Get()
		if !ok || env.f.Exists(spec.KindWorker, name) {
			continue
		}
		c.Add(diag.Diagnostic{
			Code:    diag.BenchmarkWorkerNotFound,
			Pos:     s.Worker.Pos(),
			Message: fmt.Sprintf("suite targets worker %q, which does not exist", name),
			Hint:    env.workerHint(name),
		})
	}
}

// checkSuiteStageBlueprint reports a suite stage when there is no blueprint.
func checkSuiteStageBlueprint(env *checkEnv, c *diag.Collector) {
	if env.graph != nil {
		return
	}
	for _, s := range env.f.Suites() {
		name, ok := s.Stage.Get()
		if !ok {
			continue
		}
		c.Add(diag.Diagnostic{
			Code:    diag.BenchmarkNoBlueprint,
			Pos:     s.Stage.Pos(),
			Message: fmt.Sprintf("suite targets stage %q, but factory.yaml defines no blueprint", name),
			Hint:    "add a blueprint to factory.yaml, or target a worker or scopeMode: task instead",
		})
	}
}

// checkSuiteStage reports a suite stage that is not in the blueprint.
func checkSuiteStage(env *checkEnv, c *diag.Collector) {
	for _, s := range env.f.Suites() {
		name, ok := s.Stage.Get()
		if !ok || !env.stageMissing(name) {
			continue
		}
		c.Add(diag.Diagnostic{
			Code:    diag.BenchmarkStageNotFound,
			Pos:     s.Stage.Pos(),
			Message: fmt.Sprintf("suite targets stage %q, which is not in the blueprint", name),
			Hint:    env.stageHint(name),
		})
	}
}

// taskEntries returns the inventory task files of the suite in slug, matched
// by inventory rather than by decoded tasks so a task file that failed the
// schema still counts as present.
func (e *checkEnv) taskEntries(slug string) []spec.Entry {
	var out []spec.Entry
	for _, en := range e.inv.ByKind(spec.KindBenchmarkTask) {
		if en.Owner == slug {
			out = append(out, en)
		}
	}
	return out
}

// checkSuiteTaskFiles reports listed tasks that have no file.
func checkSuiteTaskFiles(env *checkEnv, c *diag.Collector) {
	for _, s := range env.f.Suites() {
		files := env.taskEntries(s.Slug)
		listed := map[string]bool{}
		for _, item := range s.Tasks.Value() {
			listed[item.Value()] = true
		}
		var unlisted []string
		have := map[string]bool{}
		for _, en := range files {
			have[en.Name] = true
			if !listed[en.Name] {
				unlisted = append(unlisted, en.Name)
			}
		}
		for _, item := range s.Tasks.Value() {
			task := item.Value()
			if have[task] {
				continue
			}
			path := fmt.Sprintf("benchmarks/%s/tasks/%s.yaml", s.Slug, task)
			c.Add(diag.Diagnostic{
				Code:    diag.BenchmarkTaskFileMissing,
				Pos:     item.Pos(),
				Message: fmt.Sprintf("task %q has no file %s", task, path),
				Hint:    notFoundHint(task, unlisted, fmt.Sprintf("add %s, or remove %q from tasks", path, task)),
			})
		}
	}
}

// checkSuiteTasksListed reports task files missing from their suite's tasks.
func checkSuiteTasksListed(env *checkEnv, c *diag.Collector) {
	for _, s := range env.f.Suites() {
		listed := map[string]bool{}
		for _, item := range s.Tasks.Value() {
			listed[item.Value()] = true
		}
		pos := s.Pos
		if s.Tasks.IsSet() {
			pos = s.Tasks.KeyPos()
		}
		for _, en := range env.taskEntries(s.Slug) {
			if listed[en.Name] {
				continue
			}
			c.Add(diag.Diagnostic{
				Code:    diag.BenchmarkTaskUnlisted,
				Pos:     pos,
				Message: fmt.Sprintf("task file %s is not listed in tasks", en.Path),
				Hint:    fmt.Sprintf("add %q to tasks, or delete the file", en.Name),
			})
		}
	}
}

// checkConfigurationNamesUnique reports a configuration name already used in the suite.
func checkConfigurationNamesUnique(env *checkEnv, c *diag.Collector) {
	for _, s := range env.f.Suites() {
		seen := map[string]int{}
		for _, cfg := range s.Configurations.Value() {
			name := cfg.Name.Value()
			if line, dup := seen[name]; dup {
				c.Add(diag.Diagnostic{
					Code:    diag.BenchmarkConfigurationNameDuplicate,
					Pos:     cfg.Name.Pos(),
					Message: fmt.Sprintf("configuration name %q is already used at line %d; configuration names must be unique within the suite", name, line),
					Hint:    "rename one of the configurations",
				})
				continue
			}
			seen[name] = cfg.Name.Pos().Line
		}
	}
}

// checkConfigurationWorkers reports configuration overrides of unknown workers.
func checkConfigurationWorkers(env *checkEnv, c *diag.Collector) {
	for _, s := range env.f.Suites() {
		for _, cfg := range s.Configurations.Value() {
			for _, wo := range cfg.Workers.Value() {
				name := wo.Worker.Value()
				if env.f.Exists(spec.KindWorker, name) {
					continue
				}
				c.Add(diag.Diagnostic{
					Code:    diag.BenchmarkConfigurationWorkerNotFound,
					Pos:     wo.Worker.Pos(),
					Message: fmt.Sprintf("configuration %q overrides worker %q, which does not exist", cfg.Name.Value(), name),
					Hint:    env.workerHint(name),
				})
			}
		}
	}
}
