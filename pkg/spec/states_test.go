package spec_test

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/ringmaster217/fctl/pkg/diag"
	"github.com/ringmaster217/fctl/pkg/spec"
)

const header = "schemaVersion: \"0.2.0\"\nname: s\nrepositories: [{owner: acme, name: app}]\n"

// loadFiles writes files to a temp dir and runs the pipeline on it, failing
// on any diagnostic so every row is schema-valid input.
func loadFiles(t *testing.T, files map[string]string) *spec.Factory {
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
	f, _ := load(t, dir)
	return f
}

type getter func(f *spec.Factory) spec.AnyField

func inWorkerDefaults(sel func(spec.WorkerDefaults) spec.AnyField) getter {
	return func(f *spec.Factory) spec.AnyField { return sel(f.Manifest().WorkerDefaults.Value()) }
}

func inScorerDefaults(sel func(spec.ScorerDefaults) spec.AnyField) getter {
	return func(f *spec.Factory) spec.AnyField { return sel(f.Manifest().ScorerDefaults.Value()) }
}

func inManifest(sel func(*spec.Manifest) spec.AnyField) getter {
	return func(f *spec.Factory) spec.AnyField { return sel(f.Manifest()) }
}

func inWorker(sel func(*spec.Worker) spec.AnyField) getter {
	return func(f *spec.Factory) spec.AnyField {
		w, _ := f.Worker("w")
		return sel(w)
	}
}

func inAutomation(sel func(*spec.Automation) spec.AnyField) getter {
	return func(f *spec.Factory) spec.AnyField {
		a, _ := f.Automation("a")
		return sel(a)
	}
}

func inScorer(sel func(*spec.Scorer) spec.AnyField) getter {
	return func(f *spec.Factory) spec.AnyField {
		s, _ := f.Scorer("s")
		return sel(s)
	}
}

func inOverride(sel func(spec.WorkerOverride) spec.AnyField) getter {
	return func(f *spec.Factory) spec.AnyField {
		s, _ := f.Suite("s")
		return sel(s.Configurations.Value()[0].Workers.Value()[0])
	}
}

// harnessOf selects from a harness field.
func harnessOf(h spec.Field[spec.Harness], sel func(spec.Harness) spec.AnyField) spec.AnyField {
	return sel(h.Value())
}

// level says how a row's inner text becomes a whole file.
type level struct {
	file string
	wrap func(inner string) string
	line int // line of the row's key in the file
}

var (
	// workerDefaults and factory-level keys sit on line 4 of factory.yaml.
	lvlWorkerDefaults = level{"factory.yaml", func(in string) string {
		return header + "workerDefaults: {" + in + "}\n"
	}, 4}
	lvlScorerDefaults = level{"factory.yaml", func(in string) string {
		return header + "scorerDefaults: {" + in + "}\nworkerDefaults: {model: m}\n"
	}, 4}
	lvlManifest = level{"factory.yaml", func(in string) string {
		return header + in + "\nworkerDefaults: {model: m}\n"
	}, 4}
	lvlWorker = level{"workers/w/worker.md", func(in string) string {
		return "---\n" + in + "\n---\nBody.\n"
	}, 2}
	lvlAutomation = level{"automations/a/automation.md", func(in string) string {
		return "---\n" + in + "\ntriggers: [{provider: p, event: e}]\n---\nBody.\n"
	}, 2}
	lvlScorer = level{"scorers/s/scorer.md", func(in string) string {
		return "---\n" + in + "\nname: n\nworkers: [w]\nlabels: [{value: a, score: 1}, {value: b, score: 0}]\npassingScore: 0.5\n---\nRubric.\n"
	}, 2}
	lvlOverride = level{"benchmarks/s/suite.yaml", func(in string) string {
		return "name: n\nworker: w\nconfigurations:\n  - name: c\n    workers: [{worker: w, " + in + "}]\n"
	}, 5}
)

// row is one state of one field: inner is the text inside the level's
// container, and want is checked against a set value (a string by equality,
// an int by length, nil not at all).
type row struct {
	label string
	inner string
	state spec.FieldState
	want  any
}

const (
	absent = spec.FieldAbsent
	null   = spec.FieldNull
	set    = spec.FieldSet
)

func TestFieldStatesPerLevel(t *testing.T) {
	base := func() map[string]string {
		return map[string]string{
			"factory.yaml":              header + "workerDefaults: {model: m}\n",
			"workers/foreman/worker.md": "---\nworkerRole: foreman\n---\nRoute.\n",
		}
	}
	type group struct {
		name string
		lvl  level
		get  getter
		ptr  string
		rows []row
	}
	// Frequent rows, as functions of the key.
	scalar := func(key string) []row {
		return []row{
			{"absent", "x-acme: 1", absent, nil},
			{"null", key + ": null", null, nil},
			{"value", key + ": v", set, "v"},
		}
	}
	listRows := func(key, val string) []row {
		return []row{
			{"absent", "x-acme: 1", absent, nil},
			{"empty", key + ": []", set, 0},
			{"value", key + ": [" + val + "]", set, 1},
		}
	}
	mapRows := func(key, val string) []row {
		return []row{
			{"absent", "x-acme: 1", absent, nil},
			{"empty", key + ": {}", set, 0},
			{"value", key + ": {" + val + "}", set, 1},
		}
	}
	policyRows := []row{
		{"absent", "x-acme: 1", absent, nil},
		{"null", "networkPolicy: null", null, nil},
		{"empty", "networkPolicy: {}", set, nil},
		{"value", "networkPolicy: {allowedHosts: [h]}", set, nil},
	}
	const server = "s: {url: \"https://x.example\"}"
	const repo = "{owner: o, name: n}"
	const hook = "{format: cursor, path: /p}"

	// Rows for a worker or automation harness, written with a prefix that
	// holds the keys the schema needs next to it.
	harnessRows := func(rs ...row) []row {
		out := make([]row, len(rs))
		for i, r := range rs {
			r.inner = "harness: {" + r.inner + "}"
			out[i] = r
		}
		return out
	}
	hType := harnessRows(
		row{"absent", "model: m", absent, nil},
		row{"null", "type: null, model: m", null, nil},
		row{"value", "type: t", set, "t"})
	hModel := harnessRows(
		row{"absent", "type: t", absent, nil},
		row{"null", "type: t, model: null", null, nil},
		row{"empty string", "type: t, model: \"\"", set, ""},
		row{"value", "type: t, model: m", set, "m"})
	hReasoning := harnessRows(
		row{"absent", "type: t", absent, nil},
		row{"null", "type: t, reasoningLevel: null", null, nil},
		row{"empty string", "type: t, reasoningLevel: \"\"", set, ""},
		row{"value", "type: t, reasoningLevel: high", set, "high"})
	hAuth := harnessRows(
		row{"absent", "type: t", absent, nil},
		row{"null", "type: t, auth: null", null, nil},
		row{"value", "type: t, auth: {source: environment}", set, nil})
	hWhole := []row{
		{"absent", "x-acme: 1", absent, nil},
		{"value", "harness: {type: t}", set, nil},
	}

	wk := func(sel func(*spec.Worker) spec.AnyField) getter { return inWorker(sel) }
	au := func(sel func(*spec.Automation) spec.AnyField) getter { return inAutomation(sel) }
	groups := []group{
		{"workerDefaults.model", lvlWorkerDefaults, inWorkerDefaults(func(w spec.WorkerDefaults) spec.AnyField { return w.Model }), "/workerDefaults/model",
			[]row{{"absent", "harness: {type: t, model: m}", absent, nil}, {"value", "model: v", set, "v"}}},
		{"workerDefaults.harness", lvlWorkerDefaults, inWorkerDefaults(func(w spec.WorkerDefaults) spec.AnyField { return w.Harness }), "/workerDefaults/harness",
			[]row{{"absent", "model: m", absent, nil}, {"value", "harness: {type: t, model: m}", set, nil}}},
		{"workerDefaults.harness.reasoningLevel", lvlWorkerDefaults, inWorkerDefaults(func(w spec.WorkerDefaults) spec.AnyField {
			return harnessOf(w.Harness, func(h spec.Harness) spec.AnyField { return h.ReasoningLevel })
		}), "/workerDefaults/harness/reasoningLevel", []row{
			{"absent", "harness: {type: t, model: m}", absent, nil},
			{"null", "harness: {type: t, model: m, reasoningLevel: null}", null, nil},
			{"value", "harness: {type: t, model: m, reasoningLevel: high}", set, "high"}}},
		{"workerDefaults.harness.auth", lvlWorkerDefaults, inWorkerDefaults(func(w spec.WorkerDefaults) spec.AnyField {
			return harnessOf(w.Harness, func(h spec.Harness) spec.AnyField { return h.Auth })
		}), "/workerDefaults/harness/auth", []row{
			{"absent", "harness: {type: t, model: m}", absent, nil},
			{"null", "harness: {type: t, model: m, auth: null}", null, nil},
			{"value", "harness: {type: t, model: m, auth: {source: environment}}", set, nil}}},
		{"workerDefaults.runner", lvlWorkerDefaults, inWorkerDefaults(func(w spec.WorkerDefaults) spec.AnyField { return w.Runner }), "/workerDefaults/runner", []row{
			{"absent", "model: m", absent, nil}, {"null", "model: m, runner: null", null, nil}, {"value", "model: m, runner: v", set, "v"}}},
		{"workerDefaults.secrets", lvlWorkerDefaults, inWorkerDefaults(func(w spec.WorkerDefaults) spec.AnyField { return w.Secrets }), "/workerDefaults/secrets", []row{
			{"absent", "model: m", absent, nil}, {"empty", "model: m, secrets: []", set, 0}, {"value", "model: m, secrets: [S]", set, 1}}},
		{"workerDefaults.mcpServers", lvlWorkerDefaults, inWorkerDefaults(func(w spec.WorkerDefaults) spec.AnyField { return w.MCPServers }), "/workerDefaults/mcpServers", []row{
			{"absent", "model: m", absent, nil}, {"empty", "model: m, mcpServers: {}", set, 0}, {"value", "model: m, mcpServers: {" + server + "}", set, 1}}},
		{"workerDefaults.hooks", lvlWorkerDefaults, inWorkerDefaults(func(w spec.WorkerDefaults) spec.AnyField { return w.Hooks }), "/workerDefaults/hooks", []row{
			{"absent", "model: m", absent, nil}, {"empty", "model: m, hooks: []", set, 0}, {"value", "model: m, hooks: [" + hook + "]", set, 1}}},

		{"factory.networkPolicy", lvlManifest, inManifest(func(m *spec.Manifest) spec.AnyField { return m.NetworkPolicy }), "/networkPolicy", policyRows},
		{"factory.secrets", lvlManifest, inManifest(func(m *spec.Manifest) spec.AnyField { return m.Secrets }), "/secrets", listRows("secrets", "S")},
		{"factory.mcpServers", lvlManifest, inManifest(func(m *spec.Manifest) spec.AnyField { return m.MCPServers }), "/mcpServers", mapRows("mcpServers", server)},
		{"factory.hooks", lvlManifest, inManifest(func(m *spec.Manifest) spec.AnyField { return m.Hooks }), "/hooks", listRows("hooks", hook)},

		{"worker.model", lvlWorker, wk(func(w *spec.Worker) spec.AnyField { return w.Model }), "/model", scalar("model")},
		{"worker.harness", lvlWorker, wk(func(w *spec.Worker) spec.AnyField { return w.Harness }), "/harness", hWhole},
		{"worker.harness.type", lvlWorker, wk(func(w *spec.Worker) spec.AnyField {
			return harnessOf(w.Harness, func(h spec.Harness) spec.AnyField { return h.Type })
		}), "/harness/type", hType},
		{"worker.harness.model", lvlWorker, wk(func(w *spec.Worker) spec.AnyField {
			return harnessOf(w.Harness, func(h spec.Harness) spec.AnyField { return h.Model })
		}), "/harness/model", hModel},
		{"worker.harness.reasoningLevel", lvlWorker, wk(func(w *spec.Worker) spec.AnyField {
			return harnessOf(w.Harness, func(h spec.Harness) spec.AnyField { return h.ReasoningLevel })
		}), "/harness/reasoningLevel", hReasoning},
		{"worker.harness.auth", lvlWorker, wk(func(w *spec.Worker) spec.AnyField {
			return harnessOf(w.Harness, func(h spec.Harness) spec.AnyField { return h.Auth })
		}), "/harness/auth", hAuth},
		{"worker.runner", lvlWorker, wk(func(w *spec.Worker) spec.AnyField { return w.Runner }), "/runner", scalar("runner")},
		{"worker.networkPolicy", lvlWorker, wk(func(w *spec.Worker) spec.AnyField { return w.NetworkPolicy }), "/networkPolicy", policyRows},
		{"worker.secrets", lvlWorker, wk(func(w *spec.Worker) spec.AnyField { return w.Secrets }), "/secrets", listRows("secrets", "S")},
		{"worker.mcpServers", lvlWorker, wk(func(w *spec.Worker) spec.AnyField { return w.MCPServers }), "/mcpServers", mapRows("mcpServers", server)},
		{"worker.requiredRepos", lvlWorker, wk(func(w *spec.Worker) spec.AnyField { return w.RequiredRepos }), "/requiredRepos", listRows("requiredRepos", repo)},
		{"worker.hooks", lvlWorker, wk(func(w *spec.Worker) spec.AnyField { return w.Hooks }), "/hooks", listRows("hooks", hook)},
		{"worker.spawnableBy", lvlWorker, wk(func(w *spec.Worker) spec.AnyField { return w.SpawnableBy }), "/spawnableBy", listRows("spawnableBy", "foreman")},

		{"automation.model", lvlAutomation, au(func(a *spec.Automation) spec.AnyField { return a.Model }), "/model", scalar("model")},
		{"automation.harness", lvlAutomation, au(func(a *spec.Automation) spec.AnyField { return a.Harness }), "/harness", hWhole},
		{"automation.harness.type", lvlAutomation, au(func(a *spec.Automation) spec.AnyField {
			return harnessOf(a.Harness, func(h spec.Harness) spec.AnyField { return h.Type })
		}), "/harness/type", hType},
		{"automation.harness.reasoningLevel", lvlAutomation, au(func(a *spec.Automation) spec.AnyField {
			return harnessOf(a.Harness, func(h spec.Harness) spec.AnyField { return h.ReasoningLevel })
		}), "/harness/reasoningLevel", hReasoning},
		{"automation.harness.auth", lvlAutomation, au(func(a *spec.Automation) spec.AnyField {
			return harnessOf(a.Harness, func(h spec.Harness) spec.AnyField { return h.Auth })
		}), "/harness/auth", hAuth},
		{"automation.runner", lvlAutomation, au(func(a *spec.Automation) spec.AnyField { return a.Runner }), "/runner", scalar("runner")},
		{"automation.secrets", lvlAutomation, au(func(a *spec.Automation) spec.AnyField { return a.Secrets }), "/secrets", listRows("secrets", "S")},
		{"automation.mcpServers", lvlAutomation, au(func(a *spec.Automation) spec.AnyField { return a.MCPServers }), "/mcpServers", mapRows("mcpServers", server)},
		{"automation.requiredRepos", lvlAutomation, au(func(a *spec.Automation) spec.AnyField { return a.RequiredRepos }), "/requiredRepos", listRows("requiredRepos", repo)},

		{"scorerDefaults.model", lvlScorerDefaults, inScorerDefaults(func(s spec.ScorerDefaults) spec.AnyField { return s.Model }), "/scorerDefaults/model", []row{
			{"absent", "runner: r", absent, nil}, {"value", "model: v", set, "v"}}},
		{"scorerDefaults.runner", lvlScorerDefaults, inScorerDefaults(func(s spec.ScorerDefaults) spec.AnyField { return s.Runner }), "/scorerDefaults/runner", []row{
			{"absent", "model: m", absent, nil}, {"null", "runner: null", null, nil}, {"value", "runner: v", set, "v"}}},
		{"scorerDefaults.secrets", lvlScorerDefaults, inScorerDefaults(func(s spec.ScorerDefaults) spec.AnyField { return s.Secrets }), "/scorerDefaults/secrets", []row{
			{"absent", "model: m", absent, nil}, {"empty", "secrets: []", set, 0}, {"value", "secrets: [S]", set, 1}}},
		{"scorerDefaults.mcpServers", lvlScorerDefaults, inScorerDefaults(func(s spec.ScorerDefaults) spec.AnyField { return s.MCPServers }), "/scorerDefaults/mcpServers", []row{
			{"absent", "model: m", absent, nil}, {"empty", "mcpServers: {}", set, 0}, {"value", "mcpServers: {" + server + "}", set, 1}}},

		{"scorer.model", lvlScorer, inScorer(func(s *spec.Scorer) spec.AnyField { return s.Model }), "/model", []row{
			{"absent", "x-acme: 1", absent, nil}, {"value", "model: v", set, "v"}}},
		{"scorer.runner", lvlScorer, inScorer(func(s *spec.Scorer) spec.AnyField { return s.Runner }), "/runner", scalar("runner")},
		{"scorer.secrets", lvlScorer, inScorer(func(s *spec.Scorer) spec.AnyField { return s.Secrets }), "/secrets", listRows("secrets", "S")},
		{"scorer.mcpServers", lvlScorer, inScorer(func(s *spec.Scorer) spec.AnyField { return s.MCPServers }), "/mcpServers", mapRows("mcpServers", server)},

		{"configuration.model", lvlOverride, inOverride(func(w spec.WorkerOverride) spec.AnyField { return w.Model }), "/configurations/0/workers/0/model", []row{
			{"absent", "harness: {type: t, model: m}", absent, nil}, {"value", "model: v", set, "v"}}},
		{"configuration.harness", lvlOverride, inOverride(func(w spec.WorkerOverride) spec.AnyField { return w.Harness }), "/configurations/0/workers/0/harness", []row{
			{"absent", "model: m", absent, nil}, {"value", "harness: {type: t, model: m}", set, nil}}},
		{"configuration.harness.auth", lvlOverride, inOverride(func(w spec.WorkerOverride) spec.AnyField {
			return harnessOf(w.Harness, func(h spec.Harness) spec.AnyField { return h.Auth })
		}), "/configurations/0/workers/0/harness/auth", []row{
			{"absent", "harness: {type: t, model: m}", absent, nil},
			{"null", "harness: {type: t, model: m, auth: null}", null, nil},
			{"value", "harness: {type: t, model: m, auth: {source: environment}}", set, nil}}},
	}

	for _, g := range groups {
		for _, r := range g.rows {
			t.Run(g.name+"/"+r.label, func(t *testing.T) {
				files := base()
				files[g.lvl.file] = g.lvl.wrap(r.inner)
				f := loadFiles(t, files)
				got := g.get(f)
				if got.State() != r.state {
					t.Fatalf("state = %v, want %v", got.State(), r.state)
				}
				if r.state == absent {
					if got.Pos() != (diag.Pos{}) || got.KeyPos() != (diag.Pos{}) {
						t.Errorf("absent field has positions %+v %+v", got.Pos(), got.KeyPos())
					}
					return
				}
				for _, p := range []diag.Pos{got.Pos(), got.KeyPos()} {
					if p.File != g.lvl.file || p.Pointer != g.ptr || p.Line != g.lvl.line {
						t.Errorf("position = %+v, want %s %s line %d", p, g.lvl.file, g.ptr, g.lvl.line)
					}
				}
				switch w := r.want.(type) {
				case string:
					if got.AnyValue() != w {
						t.Errorf("value = %v, want %q", got.AnyValue(), w)
					}
				case int:
					if n := reflect.ValueOf(got.AnyValue()).Len(); n != w {
						t.Errorf("len = %d, want %d", n, w)
					}
				}
			})
		}
	}
}

// TestFieldStatesAreDistinct spells out the point of Field: the three states
// of one key never collapse into each other.
func TestFieldStatesAreDistinct(t *testing.T) {
	seen := map[spec.FieldState][]string{}
	for _, in := range []string{"x-acme: 1", "runner: null", "runner: v"} {
		f := loadFiles(t, map[string]string{
			"factory.yaml":        header + "workerDefaults: {model: m}\n",
			"workers/w/worker.md": "---\n" + in + "\n---\n",
		})
		w, _ := f.Worker("w")
		seen[w.Runner.State()] = append(seen[w.Runner.State()], in)
	}
	for _, s := range []spec.FieldState{absent, null, set} {
		if len(seen[s]) != 1 {
			t.Errorf("state %v seen for %s", s, strings.Join(seen[s], "; "))
		}
	}
}
