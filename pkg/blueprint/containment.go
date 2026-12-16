package blueprint

import "github.com/ringmaster217/fctl/pkg/spec"

// Containment is a worker staffing a nested scope that an enclosing scope's
// worker already drives (SPEC §5.3: a worker cannot directly or indirectly
// contain a scope staffed by itself).
type Containment struct {
	Stage    *spec.Stage // the nested-scope stage whose worker repeats
	Worker   string      // that worker
	Ancestor *Scope      // the nearest enclosing nested scope driven by the same worker
}

// ContainmentViolations returns every nested scope whose worker equals the
// worker of an enclosing scope, at any depth, one entry per offending scope in
// document order, naming the nearest such ancestor. The check follows nesting
// chains only: the same two workers nested in opposite orders in separate
// branches is fine. Scopes staffed by the root scope's worker are left out,
// because staffing the root worker inside a nested scope is its own rule and
// would otherwise be reported twice. Nil when IsExtends.
func (g *Graph) ContainmentViolations() []Containment {
	if g.root == nil {
		return nil
	}
	rootW, _ := g.root.worker.Get()
	var out []Containment
	for _, s := range g.stages {
		if s.Kind != spec.StageScope {
			continue
		}
		w, ok := s.Worker.Get()
		if !ok || w == rootW {
			continue
		}
		for a := g.parent[s]; a != nil && !a.IsRoot(); a = a.parent {
			if aw, ok := a.worker.Get(); ok && aw == w {
				out = append(out, Containment{Stage: s, Worker: w, Ancestor: a})
				break
			}
		}
	}
	return out
}
