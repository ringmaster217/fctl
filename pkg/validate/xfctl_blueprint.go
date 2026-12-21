package validate

import (
	"fmt"
	"strings"

	"github.com/ringmaster217/fctl/pkg/blueprint"
	"github.com/ringmaster217/fctl/pkg/diag"
	"github.com/ringmaster217/fctl/pkg/spec"
)

// xfctlBlueprint holds what the x-fctl blueprint checks share: the factory
// (for positioned x-fctl values) and the graph.
type xfctlBlueprint struct {
	f *spec.Factory
	g *blueprint.Graph
}

// checkXFctlBlueprint runs the x-fctl rules that depend on the blueprint
// graph: parallel scopes, scripts and exit-code routing. It does nothing
// without an inline blueprint. Values the per-block checks rejected read as
// absent (spec accessors), so one bad value is reported once.
func checkXFctlBlueprint(f *spec.Factory, c *diag.Collector) {
	bp, ok := f.Blueprint()
	if !ok {
		return
	}
	g := blueprint.New(bp)
	if g.IsExtends() {
		return
	}
	x := xfctlBlueprint{f: f, g: g}
	x.parallelNotScope(c)
	for _, sc := range g.Scopes() {
		if !sc.IsParallel() {
			continue
		}
		x.parallelChain(sc, c)
		x.parallelGates(sc, c)
		x.parallelWriters(sc, c)
	}
}

// parallelLabel names a parallel scope in messages.
func parallelLabel(sc *blueprint.Scope) string {
	return fmt.Sprintf("parallel scope %q", sc.Name())
}

// parallelPos is where a parallel scope's x-fctl parallel key is written.
func (x xfctlBlueprint) parallelPos(sc *blueprint.Scope) diag.Pos {
	return x.f.StageXFctl(sc.ScopeStage()).Parallel.KeyPos()
}

// parallelNotScope reports parallel: true on a stage that is not an inline
// nested scope.
func (x xfctlBlueprint) parallelNotScope(c *diag.Collector) {
	for _, s := range x.g.Stages() {
		p := x.f.StageXFctl(s).Parallel
		if !p.Value() || s.Kind == spec.StageScope {
			continue
		}
		what, hint := "a leaf stage", fmt.Sprintf("to run jobs in parallel, make %q a nested scope (start and stages) whose stages are the jobs; otherwise remove parallel", s.Name)
		if s.Kind == spec.StageImport {
			what, hint = "an imported scope", "parallel applies only to a nested scope written inline (start and stages); remove it here"
		}
		c.Add(diag.Diagnostic{Code: diag.XFctlParallelNotScope, Pos: p.KeyPos(),
			Message: fmt.Sprintf("stage %q is %s, so it has no stages to run in parallel", s.Name, what),
			Hint:    hint})
	}
}

// parallelChain checks that a parallel scope is written as one chain of
// single targets, start -> a -> b -> ... -> end, through every child exactly
// once. A scope with an unresolved edge or a start edge to end is left to
// the blueprint.* checks. It reports the first problem only.
func (x xfctlBlueprint) parallelChain(sc *blueprint.Scope, c *diag.Collector) {
	for _, e := range scopeEdges(x.g, sc) {
		if !e.Resolved() || (e.From == nil && e.IsEnd()) {
			return
		}
	}
	hint := "fctl starts every job at once and ignores the order; write start and each job's to as a single target, so the jobs form one chain that ends at end"
	notChain := func(pos diag.Pos, msg string) {
		c.Add(diag.Diagnostic{Code: diag.XFctlParallelNotChain, Pos: pos, Message: msg, Hint: hint})
	}
	start := sc.StartEdges()
	if len(start) != 1 || start[0].Conditional {
		notChain(sc.Start().Value().To.KeyPos(), fmt.Sprintf("the start of %s has conditional edges; a parallel scope's start names its first job as a single target", parallelLabel(sc)))
		return
	}
	seen := map[*spec.Stage]bool{}
	path := []string{"start"}
	cur := start[0]
	for !cur.IsEnd() {
		s := cur.To
		if seen[s] {
			notChain(x.parallelPos(sc), fmt.Sprintf("the chain of %s visits %q twice (%s → %s) and never reaches end", parallelLabel(sc), s.Name, strings.Join(path, " → "), s.Name))
			return
		}
		seen[s] = true
		path = append(path, s.Name)
		edges := x.g.Edges(s)
		if len(edges) != 1 || edges[0].Conditional {
			notChain(s.To.KeyPos(), fmt.Sprintf("stage %q is a job of %s, so its to must be a single target, not a conditional list", s.Name, parallelLabel(sc)))
			return
		}
		cur = edges[0]
	}
	path = append(path, "end")
	var left []string
	for _, s := range sc.Stages() {
		if !seen[s] {
			left = append(left, s.Name)
		}
	}
	if len(left) > 0 {
		notChain(x.parallelPos(sc), fmt.Sprintf("the chain of %s (%s) leaves out %s; every job must be on the chain, or other runtimes will not run it",
			parallelLabel(sc), strings.Join(path, " → "), andList(quoteAll(left))))
	}
}

// parallelGates reports gates on the direct children of a parallel scope.
func (x xfctlBlueprint) parallelGates(sc *blueprint.Scope, c *diag.Collector) {
	for _, s := range sc.Stages() {
		if !s.Gates.IsSet() {
			continue
		}
		c.Add(diag.Diagnostic{Code: diag.XFctlParallelGate, Pos: s.Gates.KeyPos(),
			Message: fmt.Sprintf("stage %q is a job of %s, so it cannot have gates: fctl ignores a job's edges, so a gate there could not route", s.Name, parallelLabel(sc)),
			Hint:    fmt.Sprintf("move the gate to stage %q, where it runs after every job has finished, or make %q a nested scope and put the gate on a stage inside it", sc.Name(), s.Name)})
	}
}

// parallelWriters reports a parallel scope with more than one direct child
// that may change code.
func (x xfctlBlueprint) parallelWriters(sc *blueprint.Scope, c *diag.Collector) {
	var writers []string
	for _, s := range sc.Stages() {
		if x.g.Writes(s) {
			writers = append(writers, s.Name)
		}
	}
	if len(writers) < 2 {
		return
	}
	c.Add(diag.Diagnostic{Code: diag.XFctlParallelWriters, Pos: x.parallelPos(sc),
		Message: fmt.Sprintf("%d jobs of %s may change code (%s); at most one may", len(writers), parallelLabel(sc), andList(quoteAll(writers))),
		Hint:    "every job starts from the same code and only one job's changes can be kept: mark the others x-fctl: {readOnly: true}"})
}
