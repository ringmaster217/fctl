package validate

import (
	"fmt"
	"strings"

	"github.com/ringmaster217/fctl/pkg/diag"
	"github.com/ringmaster217/fctl/pkg/spec"
)

// checkAutomationWorker reports an automation whose worker does not exist.
func checkAutomationWorker(env *checkEnv, c *diag.Collector) {
	for _, a := range env.f.Automations() {
		name, ok := a.Worker.Get()
		if !ok || env.f.Exists(spec.KindWorker, name) {
			continue
		}
		c.Add(diag.Diagnostic{
			Code:    diag.AutomationWorkerNotFound,
			Pos:     a.Worker.Pos(),
			Message: fmt.Sprintf("automation targets worker %q, which does not exist", name),
			Hint:    env.workerHint(name),
		})
	}
}

// checkAutomationStageBlueprint reports a stage target when there is no blueprint.
func checkAutomationStageBlueprint(env *checkEnv, c *diag.Collector) {
	if env.graph != nil {
		return
	}
	for _, a := range env.f.Automations() {
		name, ok := a.Stage.Get()
		if !ok {
			continue
		}
		c.Add(diag.Diagnostic{
			Code:    diag.AutomationNoBlueprint,
			Pos:     a.Stage.Pos(),
			Message: fmt.Sprintf("automation targets stage %q, but factory.yaml defines no blueprint", name),
			Hint:    "add a blueprint to factory.yaml, or target a worker with worker: instead",
		})
	}
}

// checkAutomationStage reports a stage that is not in the blueprint.
func checkAutomationStage(env *checkEnv, c *diag.Collector) {
	for _, a := range env.f.Automations() {
		name, ok := a.Stage.Get()
		if !ok || !env.stageMissing(name) {
			continue
		}
		c.Add(diag.Diagnostic{
			Code:    diag.AutomationStageNotFound,
			Pos:     a.Stage.Pos(),
			Message: fmt.Sprintf("automation targets stage %q, which is not in the blueprint", name),
			Hint:    env.stageHint(name),
		})
	}
}

// unnamed reports whether a schedule omits its name: absent, null and blank
// all count.
func unnamed(s spec.Schedule) bool { return strings.TrimSpace(s.Name.Value()) == "" }

// schedules returns the inline schedules of a, in trigger order.
func schedules(a *spec.Automation) []spec.Schedule {
	var out []spec.Schedule
	for _, t := range a.Triggers.Value() {
		if s, ok := t.Schedule.Get(); ok {
			out = append(out, s)
		}
	}
	return out
}

// checkScheduleNamesOmitted reports every unnamed schedule after the first.
func checkScheduleNamesOmitted(env *checkEnv, c *diag.Collector) {
	for _, a := range env.f.Automations() {
		var first *spec.Schedule
		for _, s := range schedules(a) {
			if !unnamed(s) {
				continue
			}
			if first == nil {
				first = &s
				continue
			}
			c.Add(diag.Diagnostic{
				Code:    diag.AutomationScheduleNameMissing,
				Pos:     s.Pos,
				Message: fmt.Sprintf("this schedule has no name, and neither does the schedule at line %d; at most one schedule per automation may omit name", first.Pos.Line),
				Hint:    "add name: to this schedule",
			})
		}
	}
}

// checkScheduleNamesUnique reports a schedule name already used in the same
// automation.
func checkScheduleNamesUnique(env *checkEnv, c *diag.Collector) {
	for _, a := range env.f.Automations() {
		seen := map[string]int{}
		for _, s := range schedules(a) {
			if unnamed(s) {
				continue
			}
			name := s.Name.Value()
			if line, dup := seen[name]; dup {
				c.Add(diag.Diagnostic{
					Code:    diag.AutomationScheduleNameDuplicate,
					Pos:     s.Name.Pos(),
					Message: fmt.Sprintf("schedule name %q is already used at line %d; schedule names must be unique within the automation", name, line),
					Hint:    "rename one of the schedules",
				})
				continue
			}
			seen[name] = s.Name.Pos().Line
		}
	}
}
