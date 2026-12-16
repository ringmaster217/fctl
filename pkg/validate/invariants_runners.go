package validate

import (
	"fmt"

	"github.com/ringmaster217/fctl/pkg/diag"
	"github.com/ringmaster217/fctl/pkg/spec"
)

// checkRunnerRefs reports runner references that have no runners/<name>.yaml,
// at every level that can name a runner. A null runner inherits and is skipped.
func checkRunnerRefs(env *checkEnv, c *diag.Collector) {
	var refs []spec.Field[string]
	if m := env.manifest; m != nil {
		if wd, ok := m.WorkerDefaults.Get(); ok {
			refs = append(refs, wd.Runner)
		}
		if sd, ok := m.ScorerDefaults.Get(); ok {
			refs = append(refs, sd.Runner)
		}
	}
	for _, w := range env.f.Workers() {
		refs = append(refs, w.Runner)
	}
	for _, a := range env.f.Automations() {
		refs = append(refs, a.Runner)
	}
	for _, s := range env.f.Scorers() {
		refs = append(refs, s.Runner)
	}
	for _, s := range env.f.Suites() {
		if cs, ok := s.CorrectnessScorer.Get(); ok {
			refs = append(refs, cs.Runner)
		}
	}
	for _, r := range refs {
		name, ok := r.Get()
		if !ok || env.f.Exists(spec.KindRunner, name) {
			continue
		}
		c.Add(diag.Diagnostic{
			Code:    diag.RunnerNotFound,
			Pos:     r.Pos(),
			Message: fmt.Sprintf("runner %q does not exist: there is no runners/%s.yaml", name, name),
			Hint:    notFoundHint(name, env.runners, "create runners/<name>.yaml, or name a runner that exists under runners/"),
		})
	}
}
