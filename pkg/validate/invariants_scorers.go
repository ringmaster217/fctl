package validate

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/ringmaster217/fctl/pkg/diag"
	"github.com/ringmaster217/fctl/pkg/spec"
)

// checkScorerRubric reports a scorer.md with nothing after its frontmatter.
func checkScorerRubric(env *checkEnv, c *diag.Collector) {
	for _, s := range env.f.Scorers() {
		if strings.TrimSpace(s.Body) != "" {
			continue
		}
		// BodyPos is the line after the closing fence; point at the fence.
		c.Add(diag.Diagnostic{
			Code:    diag.ScorerRubricEmpty,
			Pos:     diag.Pos{File: s.Path, Line: max(s.BodyPos.Line-1, 1), Column: 1},
			Message: "the rubric is empty: scorer.md needs an evaluation rubric after the frontmatter",
			Hint:    "write the rubric below the closing ---",
		})
	}
}

// checkScorerNamesUnique reports each scorer that reuses an earlier name.
func checkScorerNamesUnique(env *checkEnv, c *diag.Collector) {
	first := map[string]string{}
	for _, s := range env.f.Scorers() {
		name := s.Name.Value()
		if path, dup := first[name]; dup {
			c.Add(diag.Diagnostic{
				Code:    diag.ScorerNameDuplicate,
				Pos:     s.Name.Pos(),
				Message: fmt.Sprintf("scorer name %q is already used by %s; scorer names must be unique", name, path),
				Hint:    "rename one of the scorers",
			})
			continue
		}
		first[name] = s.Path
	}
}

// checkScorerWorkers reports scorer workers that do not exist.
func checkScorerWorkers(env *checkEnv, c *diag.Collector) {
	for _, s := range env.f.Scorers() {
		for _, item := range s.Workers.Value() {
			name := item.Value()
			if env.f.Exists(spec.KindWorker, name) {
				continue
			}
			c.Add(diag.Diagnostic{
				Code:    diag.ScorerWorkerNotFound,
				Pos:     item.Pos(),
				Message: fmt.Sprintf("scorer targets worker %q, which does not exist", name),
				Hint:    env.workerHint(name),
			})
		}
	}
}

// checkScorerStagesBlueprint reports scorer stages when there is no blueprint.
func checkScorerStagesBlueprint(env *checkEnv, c *diag.Collector) {
	if env.graph != nil {
		return
	}
	for _, s := range env.f.Scorers() {
		if !s.Stages.IsSet() {
			continue
		}
		c.Add(diag.Diagnostic{
			Code:    diag.ScorerNoBlueprint,
			Pos:     s.Stages.KeyPos(),
			Message: "scorer targets stages, but factory.yaml defines no blueprint",
			Hint:    "add a blueprint to factory.yaml, or target workers or scopeMode: task instead",
		})
	}
}

// checkScorerStages reports scorer stages that are not in the blueprint.
func checkScorerStages(env *checkEnv, c *diag.Collector) {
	for _, s := range env.f.Scorers() {
		for _, item := range s.Stages.Value() {
			name := item.Value()
			if !env.stageMissing(name) {
				continue
			}
			c.Add(diag.Diagnostic{
				Code:    diag.ScorerStageNotFound,
				Pos:     item.Pos(),
				Message: fmt.Sprintf("scorer targets stage %q, which is not in the blueprint", name),
				Hint:    env.stageHint(name),
			})
		}
	}
}

// checkLabelValuesUnique reports a label value already used in the scorer.
func checkLabelValuesUnique(env *checkEnv, c *diag.Collector) {
	for _, s := range env.f.Scorers() {
		seen := map[string]int{}
		for _, l := range s.Labels.Value() {
			v := l.Value.Value()
			if line, dup := seen[v]; dup {
				c.Add(diag.Diagnostic{
					Code:    diag.ScorerLabelDuplicate,
					Pos:     l.Value.Pos(),
					Message: fmt.Sprintf("label value %q is already used at line %d; label values must be unique", v, line),
					Hint:    "rename or remove one of the labels",
				})
				continue
			}
			seen[v] = l.Value.Pos().Line
		}
	}
}

// checkLabelsStraddlePassingScore reports labels that all pass or all fail.
// A score equal to passingScore passes.
func checkLabelsStraddlePassingScore(env *checkEnv, c *diag.Collector) {
	for _, s := range env.f.Scorers() {
		ps, ok := s.PassingScore.Get()
		if !ok {
			continue
		}
		var pass, fail int
		for _, l := range s.Labels.Value() {
			if l.Score.Value() >= ps {
				pass++
			} else {
				fail++
			}
		}
		p := strconv.FormatFloat(ps, 'g', -1, 64)
		switch {
		case fail == 0:
			c.Add(diag.Diagnostic{
				Code:    diag.ScorerLabelsOneSided,
				Pos:     s.PassingScore.Pos(),
				Message: fmt.Sprintf("no label scores below passingScore %s, so every result would pass", p),
				Hint:    fmt.Sprintf("add a label with a score below %s, or raise passingScore", p),
			})
		case pass == 0:
			c.Add(diag.Diagnostic{
				Code:    diag.ScorerLabelsOneSided,
				Pos:     s.PassingScore.Pos(),
				Message: fmt.Sprintf("no label scores at or above passingScore %s, so no result could pass", p),
				Hint:    fmt.Sprintf("add a label with a score of at least %s, or lower passingScore", p),
			})
		}
	}
}
