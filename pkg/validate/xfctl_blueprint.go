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
	x.scripts(c)
}

// scriptRef is one script in the blueprint and where it is written.
type scriptRef struct {
	label  string // `stage "lint"` or `gate "tests" of stage "implement"`
	script spec.Script
}

// scripts runs the script rules for every stage and gate: where a script may
// go, one script per stage, no when on a script gate, and {file} paths.
func (x xfctlBlueprint) scripts(c *diag.Collector) {
	for _, s := range x.g.Stages() {
		var sources []scriptRef
		if sx := x.f.StageXFctl(s); sx.Script.IsSet() {
			ref := scriptRef{fmt.Sprintf("stage %q", s.Name), sx.Script}
			x.scriptFile(ref, c)
			if s.Kind == spec.StageLeaf {
				sources = append(sources, ref)
			} else {
				x.scriptNotLeaf(s, sx.Script, c)
			}
		}
		for _, e := range x.g.Gates(s) {
			gx := x.f.GateXFctl(e.Value)
			if !gx.Script.IsSet() {
				continue
			}
			ref := scriptRef{fmt.Sprintf("gate %q of stage %q", e.Key, s.Name), gx.Script}
			x.scriptFile(ref, c)
			sources = append(sources, ref)
			if w := e.Value.When; w.IsSet() {
				c.Add(diag.Diagnostic{Code: diag.XFctlScriptGateWhen, Pos: w.KeyPos(),
					Message: fmt.Sprintf("gate %q of stage %q has a script, so it always runs and cannot have when", e.Key, s.Name),
					Hint:    "remove when; to run the script only sometimes, test the condition inside the script and exit 0 when there is nothing to check"})
			}
		}
		if len(sources) > 1 {
			labels := make([]string, len(sources))
			for i, r := range sources {
				labels[i] = r.label
			}
			c.Add(diag.Diagnostic{Code: diag.XFctlScriptMultiple, Pos: sources[1].script.KeyPos,
				Message: fmt.Sprintf("stage %q has %d scripts (%s); its edges can route on the exit code of only one", s.Name, len(sources), andList(labels)),
				Hint:    "combine the checks into one script, or move one of them to a script stage of its own"})
		}
	}
}

// scriptNotLeaf reports a script on a nested-scope or imported stage.
func (x xfctlBlueprint) scriptNotLeaf(s *spec.Stage, sc spec.Script, c *diag.Collector) {
	what := "a nested scope"
	if s.Kind == spec.StageImport {
		what = "an imported scope"
	}
	c.Add(diag.Diagnostic{Code: diag.XFctlScriptNotLeaf, Pos: sc.KeyPos,
		Message: fmt.Sprintf("stage %q is %s, so it cannot be a script stage; only a leaf stage (one with a prompt) can", s.Name, what),
		Hint:    fmt.Sprintf("to run the script after the scope finishes, put it on a gate of %q: gates: {<name>: {prompt: ..., outputs: ..., x-fctl: {script: ...}}}", s.Name)})
}

// scriptFile checks a {file} script's path the way T9 checks {file}
// prompts, then that the file is executable, since fctl runs it directly.
func (x xfctlBlueprint) scriptFile(ref scriptRef, c *diag.Collector) {
	if ref.script.Kind != spec.ScriptFile {
		return
	}
	f := ref.script.File
	p := f.Value()
	add := func(code diag.Code, msg, hint string) {
		c.Add(diag.Diagnostic{Code: code, Pos: f.Pos(), Message: msg, Hint: hint})
	}
	clean, prob := blueprint.CleanPromptPath(p)
	switch prob {
	case blueprint.PathAbsolute:
		add(diag.XFctlScriptPathAbsolute, fmt.Sprintf("the script file %q of %s is an absolute path; script files are given relative to the factory root", p, ref.label),
			"move the script into the factory and give its path from the root, such as \"scripts/check.sh\"")
		return
	case blueprint.PathEscapes:
		add(diag.XFctlScriptPathEscapes, fmt.Sprintf("the script file %q of %s is outside the factory root", p, ref.label),
			"move the script into the factory, such as \"scripts/check.sh\"; fctl copies nothing from outside the root into the sandbox")
		return
	}
	st := blueprint.StatPromptFile(x.f.Root(), clean)
	var msg, hint string
	switch st.State {
	case blueprint.FileRegular:
		if !st.Executable() {
			add(diag.XFctlScriptNotExecutable, fmt.Sprintf("the script file %q of %s is not executable; fctl runs it directly", p, ref.label),
				fmt.Sprintf("run chmod +x %s and commit the change (git keeps the executable bit), and start the file with a #! line", clean))
		}
		return
	case blueprint.FileMissing:
		msg, hint = fmt.Sprintf("the script file %q of %s does not exist", p, ref.label), "create it, or fix the path; it is relative to the factory root"
	case blueprint.FileIsDir:
		msg, hint = fmt.Sprintf("the script file %q of %s is a directory, not a file", p, ref.label), "name the executable file inside it"
	case blueprint.FileSymlink:
		msg, hint = fmt.Sprintf("the script file %q of %s is reached through the symlink %q, which fctl does not follow", p, ref.label, st.Symlink), "replace the symlink with the real file or directory"
	case blueprint.FileNotRegular:
		msg, hint = fmt.Sprintf("the script file %q of %s is not a regular file", p, ref.label), "use a regular executable file"
	default:
		msg = fmt.Sprintf("the script file %q of %s cannot be read: %v", p, ref.label, st.Err)
	}
	add(diag.XFctlScriptFileMissing, msg, hint)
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
