package blueprint_test

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/ringmaster217/fctl/pkg/blueprint"
	"github.com/ringmaster217/fctl/pkg/diag"
	"github.com/ringmaster217/fctl/pkg/spec"
	"github.com/ringmaster217/fctl/pkg/validate"
)

// load runs discover, parse, schema validation and assembly, failing on any
// diagnostic.
func load(t *testing.T, dir string) *spec.Factory {
	t.Helper()
	var c diag.Collector
	inv, err := spec.Discover(dir, &c)
	if err != nil {
		t.Fatal(err)
	}
	docs, err := spec.ParseAll(inv, &c)
	if err != nil {
		t.Fatal(err)
	}
	passed, err := validate.Schemas(docs, &c)
	if err != nil {
		t.Fatal(err)
	}
	if ds := c.Sorted(); len(ds) > 0 {
		t.Fatalf("%s: unexpected diagnostics: %v", dir, ds)
	}
	f, err := spec.Assemble(inv, passed)
	if err != nil {
		t.Fatal(err)
	}
	return f
}

func graphOf(t *testing.T, dir string) *blueprint.Graph {
	t.Helper()
	bp, ok := load(t, dir).Blueprint()
	if !ok {
		t.Fatalf("%s has no blueprint", dir)
	}
	return blueprint.New(bp)
}

func names(g *blueprint.Graph) []string {
	var out []string
	for _, s := range g.Stages() {
		out = append(out, s.Name)
	}
	return out
}

func TestNewKitchenSink(t *testing.T) {
	g := graphOf(t, "../../testdata/factories/valid/kitchen-sink")
	if got, want := names(g), []string{"triage", "build", "plan", "code", "handoff"}; !slices.Equal(got, want) {
		t.Errorf("Stages = %v, want %v", got, want)
	}
	if s, ok := g.StageByName("code"); !ok || s.Kind != spec.StageLeaf {
		t.Errorf("StageByName(code) = %v, %v", s, ok)
	}
	if _, ok := g.StageByName("nope"); ok {
		t.Error("StageByName(nope) found a stage")
	}
	if g.HasImports() {
		t.Error("HasImports = true, want false")
	}
	scopeNames := func(scs []*blueprint.Scope) (out []string) {
		for _, sc := range scs {
			out = append(out, sc.Name())
		}
		return
	}
	if got, want := scopeNames(g.Scopes()), []string{"", "build"}; !slices.Equal(got, want) {
		t.Errorf("Scopes = %q, want %q", got, want)
	}
	root := g.Root()
	if root.Worker().Value() != "foreman" || !root.IsRoot() || root.Depth() != 0 {
		t.Errorf("root = %q depth %d", root.Worker().Value(), root.Depth())
	}
	stage := func(n string) *spec.Stage {
		s, ok := g.StageByName(n)
		if !ok {
			t.Fatalf("no stage %q", n)
		}
		return s
	}
	triage, build, plan, code, handoff := stage("triage"), stage("build"), stage("plan"), stage("code"), stage("handoff")
	if g.Parent(code).Name() != "build" || g.Parent(code).Depth() != 1 || g.Parent(triage) != root {
		t.Error("Parent wrong")
	}
	if in := g.NestedScope(build); in == nil || !slices.Equal(stageNames(in.Stages()), []string{"plan", "code"}) || g.NestedScope(triage) != nil {
		t.Errorf("NestedScope wrong: %v", g.NestedScope(build))
	}
	if w, ok := g.Worker(code); !ok || w != "builder" {
		t.Errorf("Worker(code) = %q, %t", w, ok)
	}
	for s, want := range map[*spec.Stage]bool{triage: true, build: false, plan: true, code: true, handoff: true} {
		if got := g.IsInline(s); got != want {
			t.Errorf("IsInline(%s) = %t, want %t", s.Name, got, want)
		}
	}
	es := g.Edges(triage)
	if len(es) != 2 || es[0].Index != 0 || es[1].Index != 1 || !es[0].Conditional || es[0].From != triage ||
		es[0].To != build || es[1].To != handoff || es[0].When.Value() == "" || !es[0].Resolved() {
		t.Errorf("Edges(triage) = %+v", es)
	}
	if ce := g.Edges(code); len(ce) != 1 || !ce[0].IsEnd() || ce[0].To != nil || !ce[0].Resolved() {
		t.Errorf("Edges(code) = %+v", ce)
	}
	if se := root.StartEdges(); len(se) != 1 || se[0].To != triage || se[0].From != nil {
		t.Errorf("StartEdges = %+v", se)
	}
	if got := g.Gates(plan).Keys(); !slices.Equal(got, []string{"plan_signoff"}) {
		t.Errorf("Gates(plan) = %v", got)
	}
	if !root.ReachesEnd() || !g.NestedScope(build).ReachesEnd() {
		t.Error("ReachesEnd = false")
	}
	if got := stageNames(root.Reachable()); !slices.Equal(got, []string{"triage", "build", "handoff"}) {
		t.Errorf("Reachable = %v", got)
	}
	if len(g.ContainmentViolations()) != 0 {
		t.Errorf("ContainmentViolations = %v", g.ContainmentViolations())
	}
}

func stageNames(ss []*spec.Stage) (out []string) {
	for _, s := range ss {
		out = append(out, s.Name)
	}
	return
}

func TestNewExtends(t *testing.T) {
	g := graphOf(t, "../spec/testdata/decode/blueprint-extends")
	if !g.HasImports() || len(g.Stages()) != 0 {
		t.Errorf("HasImports = %t, stages = %v", g.HasImports(), names(g))
	}
	if !g.IsExtends() || g.Root() != nil || len(g.Scopes()) != 0 {
		t.Errorf("IsExtends = %t, Root = %v, Scopes = %v", g.IsExtends(), g.Root(), g.Scopes())
	}
	if g.ContainmentViolations() != nil || g.Edges(nil) != nil || g.Parent(nil) != nil || g.IsInline(nil) {
		t.Error("accessors on a nil stage returned something")
	}
}

func TestNewImportedScope(t *testing.T) {
	g := graphOf(t, "../spec/testdata/decode/spec-only")
	if !g.HasImports() {
		t.Error("HasImports = false")
	}
	for _, n := range []string{"x-review", "engineering"} {
		if _, ok := g.StageByName(n); !ok {
			t.Errorf("stage %q not found in %v", n, names(g))
		}
	}
	eng, _ := g.StageByName("engineering")
	if w, ok := g.Worker(eng); ok || w != "" || g.IsInline(eng) || g.NestedScope(eng) != nil {
		t.Errorf("imported stage: Worker = %q, %t", w, ok)
	}
	if es := g.Edges(eng); len(es) != 1 || !es[0].IsEnd() {
		t.Errorf("Edges(engineering) = %+v", es)
	}
	xr, _ := g.StageByName("x-review")
	if es := g.Edges(xr); len(es) != 1 || es[0].To != eng {
		t.Errorf("Edges(x-review) = %+v", es)
	}
	if !g.Root().ReachesEnd() {
		t.Error("root ReachesEnd = false")
	}
}

// header is the factory.yaml keys that precede blueprint:.
const header = `schemaVersion: "0.2.0"
name: fixture
repositories:
  - owner: acme
    name: app
workerDefaults:
  harness:
    type: claude-code
    model: claude-sonnet-4-5
`

func writeFiles(t *testing.T, files map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	for p, c := range files {
		fp := filepath.Join(dir, filepath.FromSlash(p))
		if err := os.MkdirAll(filepath.Dir(fp), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(fp, []byte(c), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

// graphFromYAML builds the graph of a "blueprint:" block written under the
// standard header, with foreman, builder and reviewer workers.
func graphFromYAML(t *testing.T, blueprintYAML string) *blueprint.Graph {
	t.Helper()
	dir := writeFiles(t, map[string]string{
		"factory.yaml":               header + blueprintYAML,
		"workers/foreman/worker.md":  "---\nworkerRole: foreman\n---\nGo.\n",
		"workers/builder/worker.md":  "---\nworkerRole: implement\n---\nGo.\n",
		"workers/reviewer/worker.md": "---\nworkerRole: review\n---\nGo.\n",
	})
	return graphOf(t, dir)
}

func TestNewDuplicateNames(t *testing.T) {
	g := graphFromYAML(t, `blueprint:
  worker: foreman
  start:
    to: one
  stages:
    one:
      worker: foreman
      start:
        to: step
      stages:
        step:
          worker: foreman
          prompt: First.
          to: end
      to: two
    two:
      worker: foreman
      start:
        to: step
      stages:
        step:
          worker: foreman
          prompt: Second.
          to: end
      to: end
`)
	if got, want := names(g), []string{"one", "step", "two", "step"}; !slices.Equal(got, want) {
		t.Errorf("Stages = %v, want %v", got, want)
	}
	s, ok := g.StageByName("step")
	if !ok || s.Prompt.Value().Text.Value() != "First." {
		t.Errorf("StageByName(step) = %+v, %v; want the first", s, ok)
	}
}

func TestReadmeBlueprint(t *testing.T) {
	g := graphOf(t, "../../testdata/factories/spec-examples/readme-blueprint")
	if len(g.Scopes()) != 1 {
		t.Fatalf("scopes = %d", len(g.Scopes()))
	}
	get := func(n string) *spec.Stage { s, _ := g.StageByName(n); return s }
	var targets []string
	for _, e := range g.Edges(get("triage")) {
		targets = append(targets, e.Target.Value())
		if e.When.Value() == "" {
			t.Errorf("edge to %s has no when", e.Target.Value())
		}
	}
	if !slices.Equal(targets, []string{"spec", "implement", "handoff"}) {
		t.Errorf("triage targets = %v", targets)
	}
	self := false
	for _, e := range g.Edges(get("spec")) {
		self = self || e.To == get("spec")
	}
	if !self {
		t.Error("spec has no self edge")
	}
	if got := g.Gates(get("spec")).Keys(); !slices.Equal(got, []string{"schema_signoff"}) {
		t.Errorf("gates = %v", got)
	}
	if g.IsInline(get("triage")) || !g.IsInline(get("handoff")) || !g.Root().ReachesEnd() {
		t.Error("inline or reachability wrong")
	}
}

func TestEdgeResolution(t *testing.T) {
	g := graphFromYAML(t, `blueprint:
  worker: foreman
  start:
    to: end
  stages:
    a:
      worker: foreman
      prompt: A.
      to: later
    later:
      worker: foreman
      prompt: B.
      to: nope
    b:
      worker: builder
      start:
        to: inner
      stages:
        inner:
          worker: builder
          prompt: C.
          to: later
      to: end
`)
	get := func(n string) *spec.Stage { s, _ := g.StageByName(n); return s }
	if e := g.Edges(get("a"))[0]; e.To != get("later") || !e.Resolved() {
		t.Errorf("forward reference: %+v", e)
	}
	if e := g.Edges(get("later"))[0]; e.To != nil || e.Resolved() {
		t.Errorf("unknown name: %+v", e)
	}
	if e := g.Edges(get("inner"))[0]; e.To != nil || e.Resolved() {
		t.Errorf("cross-scope name: %+v", e)
	}
	if se := g.Root().StartEdges(); len(se) != 1 || !se[0].IsEnd() || !se[0].Resolved() {
		t.Errorf("start to end: %+v", se)
	}
	if g.Root().ReachesEnd() {
		t.Error("a start edge to end counted for ReachesEnd")
	}
}

func TestReachability(t *testing.T) {
	leaf := func(name, to string) string {
		return "    " + name + ":\n      worker: foreman\n      prompt: X.\n      to: " + to + "\n"
	}
	tests := []struct {
		name      string
		body      string
		root      bool
		reachable []string
		nested    *bool
	}{
		{"loop with no exit", "  start:\n    to: a\n  stages:\n" + leaf("a", "b") + leaf("b", "a"), false, []string{"a", "b"}, nil},
		{"exit through a conditional edge", "  start:\n    to: a\n  stages:\n    a:\n      worker: foreman\n      prompt: X.\n      to:\n        - stage: a\n          when: again\n        - stage: end\n          when: done\n", true, []string{"a"}, nil},
		{"exit only from a disconnected stage", "  start:\n    to: a\n  stages:\n" + leaf("a", "a") + leaf("z", "end"), false, []string{"a"}, nil},
		{"chain through a nested scope", "  start:\n    to: n\n  stages:\n    n:\n      worker: builder\n      start:\n        to: i\n      stages:\n" + indent(leaf("i", "end")) + "      to: end\n", true, []string{"n"}, ptr(true)},
		{"nested scope reaches end but the parent loops", "  start:\n    to: n\n  stages:\n    n:\n      worker: builder\n      start:\n        to: i\n      stages:\n" + indent(leaf("i", "end")) + "      to: n\n", false, []string{"n"}, ptr(true)},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			g := graphFromYAML(t, "blueprint:\n  worker: foreman\n"+tt.body)
			if got := g.Root().ReachesEnd(); got != tt.root {
				t.Errorf("root ReachesEnd = %t, want %t", got, tt.root)
			}
			if got := stageNames(g.Root().Reachable()); !slices.Equal(got, tt.reachable) {
				t.Errorf("Reachable = %v, want %v", got, tt.reachable)
			}
			if tt.nested != nil {
				if got := g.Scopes()[1].ReachesEnd(); got != *tt.nested {
					t.Errorf("nested ReachesEnd = %t", got)
				}
			}
		})
	}
}

func ptr[T any](v T) *T { return &v }

func indent(s string) string {
	var out strings.Builder
	for _, l := range strings.SplitAfter(s, "\n") {
		if l != "" {
			out.WriteString("    " + l)
		}
	}
	return out.String()
}

func TestNewNoPanic(t *testing.T) {
	for _, root := range []string{"../../testdata/factories/valid", "../../testdata/factories/spec-examples", "../spec/testdata/decode"} {
		ents, err := os.ReadDir(root)
		if err != nil {
			t.Fatal(err)
		}
		for _, e := range ents {
			if !e.IsDir() {
				continue
			}
			dir := filepath.Join(root, e.Name())
			f := load(t, dir)
			bp, ok := f.Blueprint()
			if !ok {
				continue
			}
			g := blueprint.New(bp)
			_ = g.ContainmentViolations()
			for _, sc := range g.Scopes() {
				_, _, _, _ = sc.ScopeStage(), sc.Parent(), sc.Start(), sc.StartEdges()
				_, _, _ = sc.Reachable(), sc.ReachesEnd(), sc.Path()
			}
			for _, s := range g.Stages() {
				_, _ = g.Worker(s)
				_, _, _, _ = g.IsInline(s), g.Edges(s), g.Gates(s), g.NestedScope(s)
				_ = g.Parent(s)
			}
		}
	}
}

func TestParallelAndScripts(t *testing.T) {
	g := graphOf(t, "../../testdata/factories/valid/x-fctl")
	stage := func(name string) *spec.Stage {
		s, ok := g.StageByName(name)
		if !ok {
			t.Fatalf("no stage %s", name)
		}
		return s
	}
	triage, lint, build, implement, review := stage("triage"), stage("lint"), stage("build"), stage("implement"), stage("review")

	if !g.NestedScope(build).IsParallel() || g.Root().IsParallel() {
		t.Error("IsParallel wrong")
	}
	// implement's worker is build's worker, but parallel jobs are never inline.
	if g.IsInline(implement) || g.IsInline(review) || !g.IsInline(triage) {
		t.Error("IsInline wrong for parallel children")
	}
	if sc, ok := g.Script(lint); !ok || sc.Kind != spec.ScriptFile || sc.File.Value() != "scripts/lint.sh" {
		t.Errorf("Script(lint) = %+v, %v", sc, ok)
	}
	if g.IsScript(triage) || g.IsScript(build) || !g.IsScript(lint) {
		t.Error("IsScript wrong")
	}
	if got := g.ScriptGates(triage); !slices.Equal(got, []string{"smoke"}) {
		t.Errorf("ScriptGates(triage) = %v", got)
	}
	if got := g.ScriptGates(build); got != nil {
		t.Errorf("ScriptGates(build) = %v (approve has an empty x-fctl)", got)
	}
	if !g.RoutesOnExitCode(triage) || !g.RoutesOnExitCode(lint) || g.RoutesOnExitCode(build) {
		t.Error("RoutesOnExitCode wrong")
	}
	if !g.IsReadOnly(review) || g.IsReadOnly(implement) {
		t.Error("IsReadOnly wrong")
	}
	for s, want := range map[*spec.Stage]bool{triage: true, lint: false, build: true, implement: true, review: false} {
		if g.Writes(s) != want {
			t.Errorf("Writes(%s) = %v, want %v", s.Name, !want, want)
		}
	}
	var codes []string
	for _, e := range g.Edges(triage) {
		codes = append(codes, e.ExitCodes.Value().String())
		if e.Item.Stage.Value() != e.Target.Value() {
			t.Errorf("Item = %+v, Target = %v", e.Item, e.Target.Value())
		}
	}
	if !slices.Equal(codes, []string{"0", "2, 3", "any"}) {
		t.Errorf("exit codes = %v", codes)
	}
	for _, e := range g.Edges(build) {
		if e.ExitCodes.IsSet() || e.Item.Pos.Line != 0 {
			t.Errorf("single edge has %+v", e)
		}
	}
}

func TestWritesNested(t *testing.T) {
	g := graphFromYAML(t, `blueprint:
  worker: foreman
  start:
    to: outer
  stages:
    outer:
      worker: builder
      x-fctl: {parallel: true}
      start:
        to: quiet
      stages:
        quiet:
          worker: reviewer
          x-fctl: {readOnly: true}
          start:
            to: look
          stages:
            look:
              worker: builder
              prompt: Look.
              to: end
          to: noisy
        noisy:
          worker: reviewer
          x-fctl: {parallel: true}
          start:
            to: probe
          stages:
            probe:
              worker: reviewer
              prompt: Probe.
              to: patch
            patch:
              worker: builder
              prompt: Patch.
              to: end
          to: checks
        checks:
          worker: reviewer
          start:
            to: run
          stages:
            run:
              worker: builder
              prompt: Run the checks.
              x-fctl: {script: make check}
              to: end
          to: end
      to: end
`)
	want := map[string]bool{"outer": true, "quiet": false, "look": false, "noisy": true, "probe": true, "patch": true, "checks": false, "run": false}
	for name, w := range want {
		s, _ := g.StageByName(name)
		if g.Writes(s) != w {
			t.Errorf("Writes(%s) = %v, want %v", name, !w, w)
		}
	}
	look, _ := g.StageByName("look")
	if !g.IsReadOnly(look) {
		t.Error("readOnly is not inherited")
	}
	noisy, _ := g.StageByName("noisy")
	probe, _ := g.StageByName("probe")
	if !g.NestedScope(noisy).IsParallel() || g.IsInline(probe) {
		t.Error("nested parallel scope wrong")
	}
	run, _ := g.StageByName("run")
	// look and run are builder stages in reviewer scopes: child runs.
	if g.IsInline(look) || g.IsInline(run) {
		t.Error("IsInline wrong inside nested scopes")
	}
}

func TestScriptOnScopeIsNotScriptStage(t *testing.T) {
	g := graphFromYAML(t, `blueprint:
  worker: foreman
  start:
    to: outer
  stages:
    outer:
      worker: builder
      x-fctl: {script: make check, parallel: false}
      start:
        to: inner
      stages:
        inner:
          worker: builder
          prompt: Work.
          x-fctl: {parallel: true}
          to: end
      to: end
`)
	outer, _ := g.StageByName("outer")
	inner, _ := g.StageByName("inner")
	if g.IsScript(outer) || g.NestedScope(outer).IsParallel() || !g.Writes(outer) {
		t.Error("script or parallel on a scope misread")
	}
	if !g.IsInline(inner) || g.NestedScope(inner) != nil {
		t.Error("parallel on a leaf must change nothing in the graph")
	}
}
