package blueprint

import (
	"slices"

	"github.com/ringmaster217/fctl/pkg/spec"
)

// Graph is the model of a factory's blueprint. It indexes the stages; later
// tasks add scopes, edges, gates, effective workers, IsInline and the static
// checks to this type without changing the methods below.
type Graph struct {
	stages  []*spec.Stage          // every stage, depth-first in document order
	byName  map[string]*spec.Stage // first stage with each name
	imports bool
}

// New builds the graph of bp. It never fails: problems with the graph are
// reported by separate checks.
func New(bp spec.Blueprint) *Graph {
	g := &Graph{byName: map[string]*spec.Stage{}}
	if bp.IsExtends() {
		g.imports = true
		return g
	}
	g.add(bp.Stages.Value())
	return g
}

func (g *Graph) add(stages spec.Map[*spec.Stage]) {
	for _, e := range stages {
		s := e.Value
		if s == nil {
			continue
		}
		g.stages = append(g.stages, s)
		if _, dup := g.byName[s.Name]; !dup {
			g.byName[s.Name] = s
		}
		switch s.Kind {
		case spec.StageImport:
			g.imports = true
		case spec.StageScope:
			g.add(s.Stages.Value())
		}
	}
}

// StageByName returns the stage called name anywhere in the blueprint,
// nested scopes included. With duplicate names it returns the first in
// depth-first document order.
func (g *Graph) StageByName(name string) (*spec.Stage, bool) {
	s, ok := g.byName[name]
	return s, ok
}

// Stages returns every stage, depth-first in document order.
func (g *Graph) Stages() []*spec.Stage { return slices.Clone(g.stages) }

// HasImports reports whether part of the graph comes from a shared blueprint
// (blueprint extends or an imported-scope stage). Stage names supplied by an
// import are unknown, so a name missing from StageByName may still exist.
func (g *Graph) HasImports() bool { return g.imports }
