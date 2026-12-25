package validate

import (
	"fmt"
	"strconv"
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
	x.exitCodes(c)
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

// hasXFctlKey reports whether ext has an x-fctl mapping holding key, valid
// or not. The exit-code rules use it so that an invalid script or exitCode
// value, already reported, does not also count as missing.
func hasXFctlKey(ext spec.Extensions, key string) bool {
	e, ok := ext.Lookup(spec.XFctlKey)
	if !ok {
		return false
	}
	m, _ := e.Value.AnyValue().(map[string]any)
	_, ok = m[key]
	return ok
}

// writesScript reports whether s or one of its gates has a script key, valid
// or not, and wherever it is (a script on a scope is reported elsewhere).
func (x xfctlBlueprint) writesScript(s *spec.Stage) bool {
	if hasXFctlKey(s.Ext, "script") {
		return true
	}
	for _, e := range x.g.Gates(s) {
		if hasXFctlKey(e.Value.Ext, "script") {
			return true
		}
	}
	return false
}

// exitCodes runs the exit-code routing rules on every stage's conditional
// edges.
func (x xfctlBlueprint) exitCodes(c *diag.Collector) {
	for _, s := range x.g.Stages() {
		var cond []blueprint.Edge
		for _, e := range x.g.Edges(s) {
			if e.Conditional {
				cond = append(cond, e)
			}
		}
		if len(cond) == 0 {
			continue
		}
		switch {
		case !x.writesScript(s):
			x.exitCodeWithoutScript(s, cond, c)
		case x.g.RoutesOnExitCode(s):
			x.exitCodeCoverage(s, cond, c)
		}
	}
}

// exitCodeWithoutScript reports each exitCode on the edges of a stage with no
// script.
func (x xfctlBlueprint) exitCodeWithoutScript(s *spec.Stage, cond []blueprint.Edge, c *diag.Collector) {
	for _, e := range cond {
		if !hasXFctlKey(e.Item.Ext, "exitCode") {
			continue
		}
		pos := x.f.EdgeXFctl(e.Item).Pos
		if ec := x.f.EdgeXFctl(e.Item).ExitCode; ec.IsSet() {
			pos = ec.KeyPos()
		}
		c.Add(diag.Diagnostic{Code: diag.XFctlExitCodeWithoutScript, Pos: pos,
			Message: fmt.Sprintf("edge %d of stage %q has exitCode, but stage %q has no script whose exit code it could match", e.Index+1, s.Name, s.Name),
			Hint:    "add a script to the stage (x-fctl: {script: ...}) or to one of its gates, or remove exitCode so the edge's when is used"})
	}
}

// exitCodeCoverage checks the conditional edges of a stage that routes on a
// script's exit code: every edge needs exitCode; with all of them valid, an
// edge matched entirely by earlier edges, and codes no edge matches, are
// warnings.
func (x xfctlBlueprint) exitCodeCoverage(s *spec.Stage, cond []blueprint.Edge, c *diag.Collector) {
	src := x.scriptSource(s)
	complete := true
	for _, e := range cond {
		if hasXFctlKey(e.Item.Ext, "exitCode") {
			complete = complete && e.ExitCodes.IsSet()
			continue
		}
		complete = false
		c.Add(diag.Diagnostic{Code: diag.XFctlExitCodeMissing, Pos: e.Target.KeyPos(),
			Message: fmt.Sprintf("edge %d of stage %q has no exitCode, but the stage routes on the exit code of %s", e.Index+1, s.Name, src),
			Hint:    fmt.Sprintf("add x-fctl: {exitCode: ...} to the edge: a code from %d to %d, a list such as [1, 2], or %s; fctl does not ask a model about when on these edges", spec.ExitCodeMin, spec.ExitCodeMax, spec.ExitCodeAny)})
	}
	if !complete {
		return
	}
	var covered [spec.ExitCodeMax + 1]bool
	for _, e := range cond {
		codes := e.ExitCodes.Value()
		fresh := false
		for code := spec.ExitCodeMin; code <= spec.ExitCodeMax; code++ {
			if codes.Match(code) && !covered[code] {
				covered[code], fresh = true, true
			}
		}
		if !fresh {
			c.Add(diag.Diagnostic{Code: diag.XFctlExitCodeUnreachable, Pos: x.f.EdgeXFctl(e.Item).ExitCode.KeyPos(),
				Message: fmt.Sprintf("edge %d of stage %q can never be taken: every exit code it lists (%s) is matched by an earlier edge", e.Index+1, s.Name, codes),
				Hint:    "edges are checked in order and the first match wins; remove this edge or move it before the edge that matches its codes"})
		}
	}
	var missing []int
	for code := spec.ExitCodeMin; code <= spec.ExitCodeMax; code++ {
		if !covered[code] {
			missing = append(missing, code)
		}
	}
	if len(missing) > 0 {
		c.Add(diag.Diagnostic{Code: diag.XFctlExitCodesIncomplete, Pos: s.To.KeyPos(),
			Message: fmt.Sprintf("%s %s of %s %s no edge of stage %q; a run that gets one fails", pick(len(missing), "exit code", "exit codes"), codeRanges(missing), src, pick(len(missing), "matches", "match"), s.Name),
			Hint:    "end the list with an edge that has exitCode: any, which matches every code the earlier edges do not"})
	}
}

// scriptSource names the script a stage routes on: `its script` or
// `gate "tests"`.
func (x xfctlBlueprint) scriptSource(s *spec.Stage) string {
	if x.g.IsScript(s) {
		return "its script"
	}
	if gs := x.g.ScriptGates(s); len(gs) > 0 {
		return fmt.Sprintf("gate %q", gs[0])
	}
	return "its script"
}

// pick returns one when n is 1, else many.
func pick(n int, one, many string) string {
	if n == 1 {
		return one
	}
	return many
}

// codeRanges writes sorted codes as ranges: 1, 3-5, 7-255.
func codeRanges(codes []int) string {
	var parts []string
	for i := 0; i < len(codes); {
		j := i
		for j+1 < len(codes) && codes[j+1] == codes[j]+1 {
			j++
		}
		if j == i {
			parts = append(parts, strconv.Itoa(codes[i]))
		} else {
			parts = append(parts, fmt.Sprintf("%d-%d", codes[i], codes[j]))
		}
		i = j + 1
	}
	return strings.Join(parts, ", ")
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
