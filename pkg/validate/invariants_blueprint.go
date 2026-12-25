package validate

import (
	"fmt"

	"github.com/ringmaster217/fctl/pkg/blueprint"
	"github.com/ringmaster217/fctl/pkg/diag"
	"github.com/ringmaster217/fctl/pkg/spec"
)

// rootScope returns the inline root scope, or nil with no blueprint or with blueprint extends.
func (e *checkEnv) rootScope() *blueprint.Scope {
	if e.graph == nil {
		return nil
	}
	return e.graph.Root()
}

// scopeLabel names a scope in messages: "the root scope" or `scope "build"`.
func scopeLabel(sc *blueprint.Scope) string {
	if sc.IsRoot() {
		return "the root scope"
	}
	return fmt.Sprintf("scope %q", sc.Name())
}

// edgeOrigin names where an edge starts: `stage "triage"` or "the start of the root scope".
func edgeOrigin(e blueprint.Edge) string {
	if e.From == nil {
		return "the start of " + scopeLabel(e.Scope)
	}
	return fmt.Sprintf("stage %q", e.From.Name)
}

// scopeEdges returns sc's start edges, then each child's edges, in document order.
func scopeEdges(g *blueprint.Graph, sc *blueprint.Scope) []blueprint.Edge {
	out := sc.StartEdges()
	for _, s := range sc.Stages() {
		out = append(out, g.Edges(s)...)
	}
	return out
}

// stageNamesOf returns the names of stages, in order.
func stageNamesOf(stages []*spec.Stage) []string {
	out := make([]string, len(stages))
	for i, s := range stages {
		out[i] = s.Name
	}
	return out
}

// promptRef is a leaf stage whose prompt is a {file}.
type promptRef struct {
	stage *spec.Stage
	file  spec.Field[string]
}

// promptFiles returns each leaf whose prompt is {file}, in document order.
func promptFiles(g *blueprint.Graph) []promptRef {
	var out []promptRef
	for _, s := range g.Stages() {
		if s.Kind != spec.StageLeaf {
			continue
		}
		p, ok := s.Prompt.Get()
		if !ok || p.Kind != spec.PromptFile {
			continue
		}
		if _, ok := p.File.Get(); ok {
			out = append(out, promptRef{s, p.File})
		}
	}
	return out
}

// missingWorker reports whether name is a local worker name with no worker directory.
func (e *checkEnv) missingWorker(name string) bool {
	return !blueprint.IsSharedWorkerRef(name) && !e.f.Exists(spec.KindWorker, name)
}

// checkBlueprintRootForeman reports a root worker that exists but is not the foreman.
func checkBlueprintRootForeman(env *checkEnv, c *diag.Collector) {
	root := env.rootScope()
	if root == nil {
		return
	}
	name, ok := root.Worker().Get()
	if !ok {
		return
	}
	w, ok := env.f.Worker(name)
	if !ok || w.IsForeman() || (w.Extends.IsSet() && w.WorkerRole.IsAbsent()) {
		return
	}
	var foremen []string
	for _, x := range env.f.Workers() {
		if x.IsForeman() {
			foremen = append(foremen, x.Name)
		}
	}
	hint := "set blueprint worker to the worker with workerRole: foreman"
	if len(foremen) == 1 {
		hint = fmt.Sprintf("set blueprint worker to %q, the worker with workerRole: foreman", foremen[0])
	}
	c.Add(diag.Diagnostic{
		Code:    diag.BlueprintRootNotForeman,
		Pos:     root.Worker().Pos(),
		Message: fmt.Sprintf("the root scope's worker %q is not the foreman (its workerRole is %q)", name, w.Role()),
		Hint:    hint,
	})
}

// checkBlueprintWorkers reports root and stage workers that name no worker.
func checkBlueprintWorkers(env *checkEnv, c *diag.Collector) {
	if env.graph == nil {
		return
	}
	if root := env.rootScope(); root != nil {
		if name, ok := root.Worker().Get(); ok && env.missingWorker(name) {
			c.Add(diag.Diagnostic{
				Code:    diag.BlueprintWorkerNotFound,
				Pos:     root.Worker().Pos(),
				Message: fmt.Sprintf("the root scope's worker %q does not exist", name),
				Hint:    env.workerHint(name),
			})
		}
	}
	for _, s := range env.graph.Stages() {
		if s.Kind == spec.StageImport {
			continue
		}
		if name, ok := s.Worker.Get(); ok && env.missingWorker(name) {
			c.Add(diag.Diagnostic{
				Code:    diag.BlueprintWorkerNotFound,
				Pos:     s.Worker.Pos(),
				Message: fmt.Sprintf("stage %q is staffed by worker %q, which does not exist", s.Name, name),
				Hint:    env.workerHint(name),
			})
		}
	}
}

// checkStageNamesUnique reports a stage that reuses the name of an earlier stage in another scope.
func checkStageNamesUnique(env *checkEnv, c *diag.Collector) {
	if env.graph == nil {
		return
	}
	first := map[string]*spec.Stage{}
	for _, s := range env.graph.Stages() {
		f, dup := first[s.Name]
		if !dup {
			first[s.Name] = s
			continue
		}
		c.Add(diag.Diagnostic{
			Code:    diag.BlueprintStageNameDuplicate,
			Pos:     s.NamePos,
			Message: fmt.Sprintf("stage name %q is already used by the stage at line %d; stage names must be unique across the whole blueprint, including nested scopes", s.Name, f.NamePos.Line),
			Hint:    "rename one of the two stages, and update anything that names it",
		})
	}
}

// checkPromptPathAbsolute reports absolute prompt file paths.
func checkPromptPathAbsolute(env *checkEnv, c *diag.Collector) {
	if env.graph == nil {
		return
	}
	for _, ref := range promptFiles(env.graph) {
		p := ref.file.Value()
		if _, prob := blueprint.CleanPromptPath(p); prob != blueprint.PathAbsolute {
			continue
		}
		c.Add(diag.Diagnostic{
			Code:    diag.BlueprintPromptPathAbsolute,
			Pos:     ref.file.Pos(),
			Message: fmt.Sprintf("prompt file %q is an absolute path; prompt files are given relative to the factory root", p),
			Hint:    fmt.Sprintf("move the file into the factory and give its path from the root, such as \"stages/%s.md\"", ref.stage.Name),
		})
	}
}

// checkPromptPathEscapes reports prompt file paths that leave the factory root.
func checkPromptPathEscapes(env *checkEnv, c *diag.Collector) {
	if env.graph == nil {
		return
	}
	for _, ref := range promptFiles(env.graph) {
		p := ref.file.Value()
		if _, prob := blueprint.CleanPromptPath(p); prob != blueprint.PathEscapes {
			continue
		}
		c.Add(diag.Diagnostic{
			Code:    diag.BlueprintPromptPathEscapes,
			Pos:     ref.file.Pos(),
			Message: fmt.Sprintf("prompt file %q is outside the factory root", p),
			Hint:    fmt.Sprintf("move the file into the factory, conventionally as \"stages/%s.md\"; fctl reads nothing outside the root", ref.stage.Name),
		})
	}
}

// checkPromptFileExists reports prompt files that are not regular files inside the root.
func checkPromptFileExists(env *checkEnv, c *diag.Collector) {
	if env.graph == nil {
		return
	}
	var paths []string
	for _, e := range env.f.StagePrompts() {
		paths = append(paths, e.Path)
	}
	for _, ref := range promptFiles(env.graph) {
		p := ref.file.Value()
		clean, prob := blueprint.CleanPromptPath(p)
		if prob != blueprint.PathOK {
			continue
		}
		st := blueprint.StatPromptFile(env.f.Root(), clean)
		var msg, hint string
		switch st.State {
		case blueprint.FileRegular:
			continue
		case blueprint.FileMissing:
			msg = fmt.Sprintf("prompt file %q does not exist", p)
			hint = notFoundHint(clean, paths, fmt.Sprintf("create it; stage prompts conventionally live in stages/, such as \"stages/%s.md\"", ref.stage.Name))
		case blueprint.FileIsDir:
			msg = fmt.Sprintf("prompt file %q is a directory, not a file", p)
			hint = fmt.Sprintf("name a file, such as \"stages/%s.md\"", ref.stage.Name)
		case blueprint.FileSymlink:
			msg = fmt.Sprintf("prompt file %q is reached through the symlink %q, which fctl does not follow", p, st.Symlink)
			hint = "replace the symlink with the real file or directory"
		case blueprint.FileNotRegular:
			msg = fmt.Sprintf("prompt file %q is not a regular file", p)
			hint = "use a regular Markdown file"
		default:
			msg = fmt.Sprintf("prompt file %q cannot be read: %v", p, st.Err)
		}
		c.Add(diag.Diagnostic{Code: diag.BlueprintPromptFileMissing, Pos: ref.file.Pos(), Message: msg, Hint: hint})
	}
}

// checkForemanNotNested reports the root worker driving a nested scope or running a stage inside one.
func checkForemanNotNested(env *checkEnv, c *diag.Collector) {
	root := env.rootScope()
	if root == nil {
		return
	}
	rootW, ok := root.Worker().Get()
	if !ok {
		return
	}
	g := env.graph
	for _, s := range g.Stages() {
		w, ok := g.Worker(s)
		if !ok || w != rootW {
			continue
		}
		parent := g.Parent(s)
		var msg, hint string
		switch {
		case s.Kind == spec.StageScope:
			msg = fmt.Sprintf("worker %q drives the root scope, so it cannot also drive nested scope %q", w, s.Name)
			hint = fmt.Sprintf("staff scope %q with another worker", s.Name)
		case !parent.IsRoot():
			msg = fmt.Sprintf("worker %q drives the root scope, so it cannot run stage %q inside nested scope %q", w, s.Name, parent.Name())
			hint = fmt.Sprintf("staff stage %q with another worker, or move it to the root scope", s.Name)
		default:
			continue
		}
		c.Add(diag.Diagnostic{Code: diag.BlueprintForemanNested, Pos: s.Worker.Pos(), Message: msg, Hint: hint})
	}
}

// checkContainmentAcyclic reports a nested scope staffed by the worker of an enclosing scope.
func checkContainmentAcyclic(env *checkEnv, c *diag.Collector) {
	if env.graph == nil {
		return
	}
	for _, v := range env.graph.ContainmentViolations() {
		c.Add(diag.Diagnostic{
			Code: diag.BlueprintContainmentCycle,
			Pos:  v.Stage.Worker.Pos(),
			Message: fmt.Sprintf("nested scope %q is staffed by %q, which already drives the enclosing scope %q",
				v.Stage.Name, v.Worker, v.Ancestor.Path()),
			Hint: fmt.Sprintf("a worker cannot directly or indirectly contain a scope it staffs; staff scope %q with another worker", v.Stage.Name),
		})
	}
}

// checkStartNotEnd reports a scope whose start targets end.
func checkStartNotEnd(env *checkEnv, c *diag.Collector) {
	if env.graph == nil {
		return
	}
	for _, sc := range env.graph.Scopes() {
		for _, e := range sc.StartEdges() {
			if !e.IsEnd() {
				continue
			}
			c.Add(diag.Diagnostic{
				Code:    diag.BlueprintStartToEnd,
				Pos:     e.Target.Pos(),
				Message: fmt.Sprintf("the start of %s cannot target end; start must lead to a stage in the same scope", scopeLabel(sc)),
				Hint:    fmt.Sprintf("name a stage of %s here; only stage edges may target end", scopeLabel(sc)),
			})
		}
	}
}

// checkEdgeTargetsSiblings reports an edge that targets a stage in another scope.
func checkEdgeTargetsSiblings(env *checkEnv, c *diag.Collector) {
	g := env.graph
	if g == nil {
		return
	}
	for _, sc := range g.Scopes() {
		for _, e := range scopeEdges(g, sc) {
			if e.Resolved() {
				continue
			}
			name := e.Target.Value()
			t, ok := g.StageByName(name)
			if !ok {
				continue
			}
			suffix := ""
			if e.From != nil {
				suffix = " or end"
			}
			c.Add(diag.Diagnostic{
				Code: diag.BlueprintEdgeNotSibling,
				Pos:  e.Target.Pos(),
				Message: fmt.Sprintf("%s targets stage %q, which is in %s, not in %s; edges can only target stages in the same scope%s",
					edgeOrigin(e), name, scopeLabel(g.Parent(t)), scopeLabel(e.Scope), suffix),
				Hint: crossScopeHint(g, e, t),
			})
		}
	}
}

func crossScopeHint(g *blueprint.Graph, e blueprint.Edge, t *spec.Stage) string {
	ts := g.Parent(t)
	// The target is inside a nested scope that is a sibling of the edge.
	for x := ts; x != nil; x = x.Parent() {
		if x.Parent() == e.Scope {
			return fmt.Sprintf("target %q instead, the nested scope that holds %q", x.Name(), t.Name)
		}
	}
	// The target is in a scope around this one: finish this scope instead.
	if e.From != nil {
		for x := e.Scope.Parent(); x != nil; x = x.Parent() {
			if x == ts {
				return fmt.Sprintf("target end to finish %s; %s then follows the \"to\" of stage %q",
					scopeLabel(e.Scope), scopeLabel(e.Scope.Parent()), e.Scope.Name())
			}
		}
	}
	return fmt.Sprintf("edges cannot cross scope boundaries; name a stage of %s", scopeLabel(e.Scope))
}

// checkEdgeTargetsExist reports an edge that targets a name no stage has.
func checkEdgeTargetsExist(env *checkEnv, c *diag.Collector) {
	g := env.graph
	if g == nil {
		return
	}
	for _, sc := range g.Scopes() {
		for _, e := range scopeEdges(g, sc) {
			if e.Resolved() {
				continue
			}
			name := e.Target.Value()
			if _, ok := g.StageByName(name); ok {
				continue
			}
			c.Add(diag.Diagnostic{
				Code:    diag.BlueprintEdgeTargetUnknown,
				Pos:     e.Target.Pos(),
				Message: fmt.Sprintf("%s targets %q, which is not a stage in %s", edgeOrigin(e), name, scopeLabel(sc)),
				Hint:    env.unknownTargetHint(e, name),
			})
		}
	}
}

func (e *checkEnv) unknownTargetHint(ed blueprint.Edge, name string) string {
	stages := stageNamesOf(ed.Scope.Stages())
	cands := stages
	if ed.From != nil {
		cands = append(append([]string{}, stages...), blueprint.End)
	}
	if h := didYouMean(suggest(name, cands)); h != "" {
		return h
	}
	switch {
	case name == "start":
		return fmt.Sprintf("start is not a stage and cannot be targeted; name a stage of %s", scopeLabel(ed.Scope))
	case name == "foreman" || e.f.Exists(spec.KindWorker, name):
		return fmt.Sprintf("%q is a worker; edges name stages", name)
	}
	hint := fmt.Sprintf("stages in %s: %s", scopeLabel(ed.Scope), andList(quoteAll(stages)))
	if ed.From != nil {
		hint += "; or target end to finish it"
	}
	return hint
}

// checkEndReachable reports a scope with no path from start to end.
func checkEndReachable(env *checkEnv, c *diag.Collector) {
	g := env.graph
	if g == nil {
		return
	}
	for _, sc := range g.Scopes() {
		invalid := false
		for _, e := range scopeEdges(g, sc) {
			if !e.Resolved() || (e.From == nil && e.IsEnd()) {
				invalid = true
			}
		}
		if invalid || sc.ReachesEnd() {
			continue
		}
		c.Add(diag.Diagnostic{
			Code:    diag.BlueprintEndUnreachable,
			Pos:     sc.Start().KeyPos(),
			Message: fmt.Sprintf("no path leads from the start of %s to end", scopeLabel(sc)),
			Hint:    fmt.Sprintf("stages reachable from start: %s; give one of them a \"to\" that targets end", andList(quoteAll(stageNamesOf(sc.Reachable())))),
		})
	}
}
