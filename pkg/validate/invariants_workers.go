package validate

import (
	"fmt"

	"github.com/ringmaster217/fctl/pkg/diag"
	"github.com/ringmaster217/fctl/pkg/spec"
)

// checkHasWorkers reports a factory with no worker files at all.
func checkHasWorkers(env *checkEnv, c *diag.Collector) {
	if len(env.workers) > 0 {
		return
	}
	c.Add(diag.Diagnostic{
		Code:    diag.WorkerNone,
		Message: "the factory has no workers; it needs at least one, and exactly one with workerRole: foreman",
		Hint:    "create workers/foreman/worker.md with workerRole: foreman in its frontmatter",
	})
}

// checkForemanPresent reports a factory where no worker is the foreman. It
// skips when a worker file failed to decode (it may be the foreman) or when a
// worker extends a shared worker (the role may come from there).
func checkForemanPresent(env *checkEnv, c *diag.Collector) {
	if len(env.workers) == 0 || !env.f.Complete(spec.KindWorker) {
		return
	}
	for _, w := range env.f.Workers() {
		if w.IsForeman() || w.Extends.IsSet() {
			return
		}
	}
	c.Add(diag.Diagnostic{
		Code:    diag.WorkerForemanMissing,
		Message: "no worker declares workerRole: foreman; the factory needs exactly one foreman",
		Hint:    "set workerRole: foreman in the frontmatter of the worker that coordinates the others",
	})
}

// checkForemanUnique reports each worker when several are the foreman.
func checkForemanUnique(env *checkEnv, c *diag.Collector) {
	var foremen []*spec.Worker
	var names []string
	for _, w := range env.f.Workers() {
		if w.IsForeman() {
			foremen = append(foremen, w)
			names = append(names, w.Name)
		}
	}
	if len(foremen) < 2 {
		return
	}
	for _, w := range foremen {
		c.Add(diag.Diagnostic{
			Code:    diag.WorkerForemanDuplicate,
			Pos:     w.WorkerRole.Pos(),
			Message: fmt.Sprintf("workerRole: foreman is declared by %d workers (%s); the factory needs exactly one foreman", len(foremen), andList(quoteAll(names))),
			Hint:    "keep workerRole: foreman on one worker and give the others another role",
		})
	}
}

// checkSpawnableByNames reports spawnableBy entries that name no worker.
func checkSpawnableByNames(env *checkEnv, c *diag.Collector) {
	for _, w := range env.f.Workers() {
		for _, item := range w.SpawnableBy.Value() {
			name := item.Value()
			if env.f.Exists(spec.KindWorker, name) {
				continue
			}
			c.Add(diag.Diagnostic{
				Code:    diag.WorkerSpawnableUnknown,
				Pos:     item.Pos(),
				Message: fmt.Sprintf("spawnableBy names worker %q, which does not exist", name),
				Hint:    notFoundHint(name, env.workers, "spawnableBy lists directory names under workers/"),
			})
		}
	}
}

// checkSpawnableByWithBlueprint reports spawnableBy next to a blueprint.
func checkSpawnableByWithBlueprint(env *checkEnv, c *diag.Collector) {
	if env.graph == nil {
		return
	}
	for _, w := range env.f.Workers() {
		if !w.SpawnableBy.IsSet() {
			continue
		}
		c.Add(diag.Diagnostic{
			Code:    diag.WorkerSpawnableWithBlueprint,
			Pos:     w.SpawnableBy.KeyPos(),
			Message: "spawnableBy cannot be used because factory.yaml defines a blueprint, which decides which workers may spawn which",
			Hint:    "remove spawnableBy from this worker",
		})
	}
}
