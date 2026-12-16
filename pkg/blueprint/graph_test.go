package blueprint_test

import (
	"os"
	"path/filepath"
	"slices"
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
		t.Error("HasImports = true")
	}
}

func TestNewExtends(t *testing.T) {
	g := graphOf(t, "../spec/testdata/decode/blueprint-extends")
	if !g.HasImports() || len(g.Stages()) != 0 {
		t.Errorf("HasImports = %t, stages = %v", g.HasImports(), names(g))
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
}

func TestNewDuplicateNames(t *testing.T) {
	dir := t.TempDir()
	files := map[string]string{
		"factory.yaml": `schemaVersion: "0.2.0"
name: dup
repositories: [{owner: acme, name: app}]
workerDefaults:
  harness: {type: claude-code, model: m}
blueprint:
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
`,
		"workers/foreman/worker.md": "---\nworkerRole: foreman\n---\nGo.\n",
	}
	for p, c := range files {
		fp := filepath.Join(dir, filepath.FromSlash(p))
		if err := os.MkdirAll(filepath.Dir(fp), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(fp, []byte(c), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	g := graphOf(t, dir)
	if got, want := names(g), []string{"one", "step", "two", "step"}; !slices.Equal(got, want) {
		t.Errorf("Stages = %v, want %v", got, want)
	}
	s, ok := g.StageByName("step")
	if !ok || s.Prompt.Value().Text.Value() != "First." {
		t.Errorf("StageByName(step) = %+v, %v; want the first", s, ok)
	}
}
