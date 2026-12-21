package blueprint

import (
	"slices"

	"github.com/ringmaster217/fctl/pkg/spec"
)

// End is the edge target that completes the enclosing scope (SPEC §5.3).
const End = "end"

// Graph is the model of a factory's blueprint. Build it with New. It is
// read-only after New; accessors return fresh slices but share the spec values.
type Graph struct {
	stages  []*spec.Stage          // every stage, depth-first in document order
	byName  map[string]*spec.Stage // first stage with each name
	imports bool                   // blueprint extends, or any imported-scope stage
	extends bool                   // blueprint extends: no inline graph
	root    *Scope                 // nil when extends
	scopes  []*Scope               // root first, then nested scopes depth-first in document order
	parent  map[*spec.Stage]*Scope // the scope that lists each stage
	nested  map[*spec.Stage]*Scope // the scope each StageScope stage defines
}

// Scope is one scope of the blueprint: the root, or an inline nested scope.
// Imported scopes are not modelled (their contents come from a shared
// blueprint); their wrapper stage is an ordinary stage of its parent scope.
type Scope struct {
	stage      *spec.Stage // the StageScope stage that defines it; nil for the root
	parent     *Scope      // nil for the root
	depth      int         // 0 for the root
	worker     spec.Field[string]
	start      spec.Field[spec.Start]
	parallel   bool                   // x-fctl.parallel on the defining stage
	readOnly   bool                   // x-fctl.readOnly on the defining stage or any enclosing one
	stages     []*spec.Stage          // direct children, document order
	byName     map[string]*spec.Stage // direct children by name
	startEdges []Edge
	edges      map[*spec.Stage][]Edge // outgoing edges of each direct child
}

// Edge is one outgoing transition, from a scope's start or from a stage.
type Edge struct {
	Scope       *Scope             // the scope the edge belongs to
	From        *spec.Stage        // nil when the edge leaves the scope's start
	Index       int                // 0-based position in its "to" (evaluation order)
	Conditional bool               // written as a {stage, when} list entry
	Target      spec.Field[string] // the target as written, with its position
	When        spec.Field[string] // the condition; absent for a single target
	To          *spec.Stage        // the sibling stage named by Target; nil for end or a name that is no sibling
	Item        spec.Edge          // the conditional list entry as written; zero for a single target
	// ExitCodes is the entry's x-fctl.exitCode, read without positions (use
	// Factory.EdgeXFctl(Item) for them); absent for a single target or when
	// not set or invalid.
	ExitCodes spec.Field[spec.ExitCodes]
}

// IsEnd reports whether the edge targets end.
func (e Edge) IsEnd() bool { return e.Target.Value() == End }

// Resolved reports whether the edge targets end or a sibling stage. A start
// edge to end is Resolved but still invalid (SPEC §5.3: start never targets end).
func (e Edge) Resolved() bool { return e.IsEnd() || e.To != nil }

// New builds the graph of bp. It never fails: problems with the graph are
// reported by separate checks.
func New(bp spec.Blueprint) *Graph {
	g := &Graph{
		byName: map[string]*spec.Stage{},
		parent: map[*spec.Stage]*Scope{},
		nested: map[*spec.Stage]*Scope{},
	}
	if bp.IsExtends() {
		g.imports, g.extends = true, true
		return g
	}
	g.root = &Scope{worker: bp.Worker, start: bp.Start}
	g.build(g.root, bp.Stages.Value())
	// Edges are resolved only after every scope lists all its children, because
	// an edge may name a sibling written later in the file.
	for _, sc := range g.scopes {
		sc.resolve()
	}
	return g
}

func (g *Graph) build(sc *Scope, stages spec.Map[*spec.Stage]) {
	g.scopes = append(g.scopes, sc)
	sc.byName = map[string]*spec.Stage{}
	sc.edges = map[*spec.Stage][]Edge{}
	for _, e := range stages {
		s := e.Value
		if s == nil {
			continue
		}
		g.stages = append(g.stages, s)
		if _, dup := g.byName[s.Name]; !dup {
			g.byName[s.Name] = s
		}
		sc.stages = append(sc.stages, s)
		if _, dup := sc.byName[s.Name]; !dup {
			sc.byName[s.Name] = s
		}
		g.parent[s] = sc
		switch s.Kind {
		case spec.StageImport:
			g.imports = true
		case spec.StageScope:
			x := spec.StageXFctlOf(s.Ext)
			in := &Scope{stage: s, parent: sc, depth: sc.depth + 1, worker: s.Worker, start: s.Start,
				parallel: x.IsParallel(), readOnly: sc.readOnly || x.IsReadOnly()}
			g.nested[s] = in
			g.build(in, s.Stages.Value())
		}
	}
}

func (sc *Scope) resolve() {
	sc.startEdges = sc.edgesOf(nil, sc.start.Value().To)
	for _, s := range sc.stages {
		sc.edges[s] = sc.edgesOf(s, s.To)
	}
}

func (sc *Scope) edgesOf(from *spec.Stage, to spec.Field[spec.Edges]) []Edge {
	ed, ok := to.Get()
	if !ok {
		return nil
	}
	var out []Edge
	switch ed.Kind {
	case spec.EdgeSingle:
		out = append(out, Edge{Target: ed.Target})
	case spec.EdgeConditional:
		for _, c := range ed.Conditional {
			out = append(out, Edge{Conditional: true, Target: c.Stage, When: c.When, Item: c,
				ExitCodes: spec.EdgeXFctlOf(c.Ext).ExitCode})
		}
	}
	for i := range out {
		out[i].Scope, out[i].From, out[i].Index = sc, from, i
		if name := out[i].Target.Value(); name != End {
			out[i].To = sc.byName[name] // nil when no sibling has that name
		}
	}
	return out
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

// IsExtends reports whether the blueprint is a shared blueprint import, so
// there is no inline graph.
func (g *Graph) IsExtends() bool { return g.extends }

// Root returns the root scope; nil when IsExtends.
func (g *Graph) Root() *Scope { return g.root }

// Scopes returns the root scope, then the nested scopes depth-first in
// document order. Empty when IsExtends.
func (g *Graph) Scopes() []*Scope { return slices.Clone(g.scopes) }

// Parent returns the scope that lists s; nil when s is not in this graph.
func (g *Graph) Parent(s *spec.Stage) *Scope { return g.parent[s] }

// NestedScope returns the scope s defines when s is an inline-scope stage; nil
// otherwise.
func (g *Graph) NestedScope(s *spec.Stage) *Scope { return g.nested[s] }

// Edges returns s's outgoing edges in evaluation order; nil when s is not in
// the graph. For a scope or import stage these are the edges taken after its
// inner scope reaches end.
func (g *Graph) Edges(s *spec.Stage) []Edge {
	sc := g.parent[s]
	if sc == nil {
		return nil
	}
	return slices.Clone(sc.edges[s])
}

// Worker returns the effective worker of s: the worker named by a leaf or an
// inline-scope stage. Imported-scope stages and stages not in the graph
// return ("", false): the imported blueprint supplies that worker.
func (g *Graph) Worker(s *spec.Stage) (string, bool) {
	if s == nil || g.parent[s] == nil || s.Kind == spec.StageImport {
		return "", false
	}
	return s.Worker.Get()
}

// IsInline reports whether s runs inline in its parent scope's worker: its
// worker is known and equals the parent scope's worker, and the parent scope
// is not parallel (parallel jobs cannot share one session). Stages that
// start a child run, imports and stages not in the graph are not inline.
func (g *Graph) IsInline(s *spec.Stage) bool {
	w, ok := g.Worker(s)
	if !ok || g.parent[s].parallel {
		return false
	}
	pw, ok := g.parent[s].worker.Get()
	return ok && pw == w
}

// Script returns the script of a script stage: a leaf stage in the graph
// with a valid x-fctl.script. A script on another kind of stage is not a
// script stage (pkg/validate reports it).
func (g *Graph) Script(s *spec.Stage) (spec.Script, bool) {
	if s == nil || g.parent[s] == nil || s.Kind != spec.StageLeaf {
		return spec.Script{}, false
	}
	sc := spec.StageXFctlOf(s.Ext).Script
	return sc, sc.IsSet()
}

// IsScript reports whether s is a script stage (see Script).
func (g *Graph) IsScript(s *spec.Stage) bool {
	_, ok := g.Script(s)
	return ok
}

// GateScript returns gate's valid x-fctl.script, if it has one.
func (g *Graph) GateScript(gate spec.Gate) (spec.Script, bool) {
	sc := spec.GateXFctlOf(gate.Ext).Script
	return sc, sc.IsSet()
}

// ScriptGates returns the names of s's gates that have a script, in
// evaluation order. A valid factory has at most one.
func (g *Graph) ScriptGates(s *spec.Stage) []string {
	var out []string
	for _, e := range g.Gates(s) {
		if _, ok := g.GateScript(e.Value); ok {
			out = append(out, e.Key)
		}
	}
	return out
}

// RoutesOnExitCode reports whether s has a script whose exit code its edges
// route on: s is a script stage or has a script gate.
func (g *Graph) RoutesOnExitCode(s *spec.Stage) bool {
	return g.IsScript(s) || len(g.ScriptGates(s)) > 0
}

// IsReadOnly reports whether x-fctl.readOnly is true on s or on any stage
// that encloses it.
func (g *Graph) IsReadOnly(s *spec.Stage) bool {
	sc := g.parent[s]
	if sc == nil {
		return false
	}
	return sc.readOnly || spec.StageXFctlOf(s.Ext).IsReadOnly()
}

// Writes reports whether s may change code: it is not read-only (IsReadOnly)
// and not a script stage, and, for a nested scope, some stage inside it
// writes. Imported scopes are assumed to write, since their stages are
// unknown. Stages not in the graph do not write.
func (g *Graph) Writes(s *spec.Stage) bool {
	if g.parent[s] == nil || g.IsReadOnly(s) || g.IsScript(s) {
		return false
	}
	in := g.nested[s]
	if in == nil {
		return true
	}
	return slices.ContainsFunc(in.stages, g.Writes)
}

// Gates returns s's gates in document (evaluation) order; nil for a nil s.
// Each entry's KeyPos locates the gate name.
func (g *Graph) Gates(s *spec.Stage) spec.Map[spec.Gate] {
	if s == nil {
		return nil
	}
	return slices.Clone(s.Gates.Value())
}

// IsRoot reports whether sc is the root scope.
func (sc *Scope) IsRoot() bool { return sc.parent == nil }

// IsParallel reports whether sc's defining stage has x-fctl.parallel: true,
// so its direct children run at the same time. Always false for the root.
func (sc *Scope) IsParallel() bool { return sc.parallel }

// ScopeStage returns the stage that defines sc; nil for the root.
func (sc *Scope) ScopeStage() *spec.Stage { return sc.stage }

// Name returns the defining stage's name, or "" for the root.
func (sc *Scope) Name() string {
	if sc.stage == nil {
		return ""
	}
	return sc.stage.Name
}

// Path returns the names of the scope stages from the root's child down to sc,
// joined with "/" (stage names cannot contain "/"); "" for the root.
func (sc *Scope) Path() string {
	if sc.parent == nil {
		return ""
	}
	if sc.parent.parent == nil {
		return sc.stage.Name
	}
	return sc.parent.Path() + "/" + sc.stage.Name
}

// Parent returns the enclosing scope; nil for the root.
func (sc *Scope) Parent() *Scope { return sc.parent }

// Depth returns 0 for the root, 1 for its nested scopes, and so on.
func (sc *Scope) Depth() int { return sc.depth }

// Worker returns the worker that drives the scope: blueprint worker for the
// root, the stage's worker for a nested scope.
func (sc *Scope) Worker() spec.Field[string] { return sc.worker }

// Start returns the scope's start.
func (sc *Scope) Start() spec.Field[spec.Start] { return sc.start }

// StartEdges returns the edges out of start in evaluation order.
func (sc *Scope) StartEdges() []Edge { return slices.Clone(sc.startEdges) }

// Stages returns the scope's direct children in document order.
func (sc *Scope) Stages() []*spec.Stage { return slices.Clone(sc.stages) }

// Child returns the direct child called name.
func (sc *Scope) Child(name string) (*spec.Stage, bool) {
	s, ok := sc.byName[name]
	return s, ok
}

// Reachable returns the direct children reachable from start, in document
// order.
func (sc *Scope) Reachable() []*spec.Stage {
	seen, _ := sc.reach()
	var out []*spec.Stage
	for _, s := range sc.stages {
		if seen[s] {
			out = append(out, s)
		}
	}
	return out
}

// ReachesEnd reports whether some stage reachable from start has an edge to
// end. A start edge to end does not count (it is invalid).
func (sc *Scope) ReachesEnd() bool {
	_, end := sc.reach()
	return end
}

// reach walks the edges breadth-first from start. A nested scope stage counts
// as a node: reaching it means its own "to" is followed. Gates do not affect
// reachability, and unresolved edges are not followed.
func (sc *Scope) reach() (seen map[*spec.Stage]bool, end bool) {
	seen = map[*spec.Stage]bool{}
	var queue []*spec.Stage
	for _, e := range sc.startEdges {
		if e.To != nil && !seen[e.To] {
			seen[e.To] = true
			queue = append(queue, e.To)
		}
	}
	for len(queue) > 0 {
		s := queue[0]
		queue = queue[1:]
		for _, e := range sc.edges[s] {
			switch {
			case e.IsEnd():
				end = true
			case e.To != nil && !seen[e.To]:
				seen[e.To] = true
				queue = append(queue, e.To)
			}
		}
	}
	return seen, end
}
