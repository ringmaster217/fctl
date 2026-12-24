package score

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ringmaster217/fctl/internal/golden"
	"github.com/ringmaster217/fctl/pkg/diag"
	"github.com/ringmaster217/fctl/pkg/resolve"
	"github.com/ringmaster217/fctl/pkg/spec"
)

// docsBenchmarks is the spec's docs-benchmarks example as files, so tests
// can change one of them.
func docsBenchmarks(t *testing.T, edit map[string]string) map[string]string {
	t.Helper()
	root := filepath.Join("..", "..", "testdata", "factories", "spec-examples", "docs-benchmarks")
	files := map[string]string{}
	err := filepath.WalkDir(root, func(p string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() || d.Name() == "README.md" {
			return err
		}
		b, err := os.ReadFile(p)
		rel, _ := filepath.Rel(root, p)
		files[filepath.ToSlash(rel)] = string(b)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	for p, c := range edit {
		if c == "" {
			delete(files, p)
		} else {
			files[p] = c
		}
	}
	return files
}

func TestCorrectnessRubricGolden(t *testing.T) {
	f := loadFactory(t, docsBenchmarks(t, nil))
	tasks := f.Tasks("implementation-bench")
	if len(tasks) != 1 {
		t.Fatalf("tasks %d", len(tasks))
	}
	r := CorrectnessRubric(tasks[0])
	if r.Name != "correctness" || r.Slug != "correctness" || r.PassingScore != 1 || strings.Join(r.Values(), ",") != "pass,partial,fail" {
		t.Errorf("rubric %+v", r)
	}
	for label, want := range map[string]struct {
		score  float64
		passed bool
	}{"pass": {1, true}, "partial": {0.5, false}, "fail": {0, false}} {
		if s, p, ok := r.Decide(label); !ok || s != want.score || p != want.passed {
			t.Errorf("%s: %g %v %v", label, s, p, ok)
		}
	}
	for _, want := range []string{"> Retried `payment_intent.succeeded` deliveries", "> Deduplicates concurrent webhook deliveries", "run the repository's tests", "not evidence", "Answer pass when every criterion holds, partial when some hold"} {
		if !strings.Contains(r.Body, want) {
			t.Errorf("rubric lacks %q", want)
		}
	}
	golden.Assert(t, filepath.Join("testdata", "prompts", "correctness-system.md"), []byte(SystemPrompt(r)))
	golden.Assert(t, filepath.Join("testdata", "prompts", "correctness-sandbox.md"), []byte(SandboxPrompt(r, "<dossier>\n")))
}

func TestCorrectnessModelAndRunner(t *testing.T) {
	const runner = "description: test\nplatform:\n  os: linux\n  linux:\n    dockerImage: runner:test\n"
	suite := func(target, extra string) string {
		return "name: Implementation Bench\n" + target + extra + "configurations:\n  - name: opus-claude-code\n    workers:\n      - worker: implementer\n        model: claude-opus-4-6\ntasks:\n  - fix-webhook-idempotency\n"
	}
	withManifest := func(old, repl string) string {
		b, err := os.ReadFile(filepath.Join("..", "..", "testdata", "factories", "spec-examples", "docs-benchmarks", "factory.yaml"))
		if err != nil {
			t.Fatal(err)
		}
		return strings.Replace(string(b), old, repl, 1)
	}
	const suitePath = "benchmarks/implementation-bench/suite.yaml"
	for _, tc := range []struct {
		name                     string
		edit                     map[string]string
		worker                   string
		model, modelSource       string
		runnerName, runnerSource string
	}{
		{name: "defaults: foreman model, stage worker without a runner", worker: "implementer",
			model: "claude-sonnet-4-5", modelSource: SourceForeman, runnerSource: SourceTargetWorker},
		{name: "stage worker's runner", worker: "implementer",
			edit: map[string]string{
				"runners/big.yaml":              runner,
				"workers/implementer/worker.md": "---\nworkerRole: implement\nrunner: big\n---\nYou implement scoped changes.\n",
			},
			model: "claude-sonnet-4-5", modelSource: SourceForeman, runnerName: "big", runnerSource: SourceTargetWorker},
		{name: "workerDefaults runner through the worker", worker: "implementer",
			edit: map[string]string{
				"runners/linux.yaml": runner,
				"factory.yaml":       withManifest("    model: claude-sonnet-4-5\n", "    model: claude-sonnet-4-5\n  runner: linux\n"),
			},
			model: "claude-sonnet-4-5", modelSource: SourceForeman, runnerName: "linux", runnerSource: SourceTargetWorker},
		{name: "worker suite", worker: "implementer",
			edit: map[string]string{
				"runners/big.yaml":              runner,
				"workers/implementer/worker.md": "---\nworkerRole: implement\nrunner: big\n---\nYou implement scoped changes.\n",
				suitePath:                       suite("worker: implementer\n", ""),
			},
			model: "claude-sonnet-4-5", modelSource: SourceForeman, runnerName: "big", runnerSource: SourceTargetWorker},
		{name: "scopeMode task uses the foreman", worker: "foreman",
			edit: map[string]string{
				"runners/small.yaml":        runner,
				"workers/foreman/worker.md": "---\nworkerRole: foreman\nmodel: claude-opus-4-6\nrunner: small\n---\nYou coordinate the work.\n",
				suitePath:                   suite("scopeMode: task\n", ""),
			},
			model: "claude-opus-4-6", modelSource: SourceForeman, runnerName: "small", runnerSource: SourceTargetWorker},
		{name: "scorerDefaults", worker: "implementer",
			edit: map[string]string{
				"runners/judge.yaml":            runner,
				"runners/big.yaml":              runner,
				"workers/implementer/worker.md": "---\nworkerRole: implement\nrunner: big\n---\nYou implement scoped changes.\n",
				"factory.yaml":                  withManifest("workerDefaults:", "scorerDefaults:\n  model: claude-opus-4-6\n  runner: judge\nworkerDefaults:"),
			},
			model: "claude-opus-4-6", modelSource: string(resolve.LevelScorerDefaults), runnerName: "judge", runnerSource: string(resolve.LevelScorerDefaults)},
		{name: "correctnessScorer beats scorerDefaults", worker: "implementer",
			edit: map[string]string{
				"runners/judge.yaml": runner,
				"runners/light.yaml": runner,
				"factory.yaml":       withManifest("workerDefaults:", "scorerDefaults:\n  model: claude-opus-4-6\n  runner: judge\nworkerDefaults:"),
				suitePath:            suite("stage: implement\n", "correctnessScorer:\n  model: claude-haiku-4-5\n  runner: light\n"),
			},
			model: "claude-haiku-4-5", modelSource: SourceCorrectnessScorer, runnerName: "light", runnerSource: SourceCorrectnessScorer},
		{name: "correctnessScorer model only", worker: "implementer",
			edit: map[string]string{
				"runners/big.yaml":              runner,
				"workers/implementer/worker.md": "---\nworkerRole: implement\nrunner: big\n---\nYou implement scoped changes.\n",
				suitePath:                       suite("stage: implement\n", "correctnessScorer:\n  model: claude-haiku-4-5\n"),
			},
			model: "claude-haiku-4-5", modelSource: SourceCorrectnessScorer, runnerName: "big", runnerSource: SourceTargetWorker},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := loadFactory(t, docsBenchmarks(t, tc.edit))
			res := resolve.Resolve(f)
			s, ok := f.Suite("implementation-bench")
			if !ok {
				t.Fatal("no suite")
			}
			if w, _ := SuiteWorker(f, res, s); w != tc.worker {
				t.Errorf("worker %q, want %q", w, tc.worker)
			}
			if m, src := CorrectnessModel(f, res, s); m != tc.model || src != tc.modelSource {
				t.Errorf("model %q from %q, want %q from %q", m, src, tc.model, tc.modelSource)
			}
			if r, src := CorrectnessRunner(f, res, s); r != tc.runnerName || src != tc.runnerSource {
				t.Errorf("runner %q from %q, want %q from %q", r, src, tc.runnerName, tc.runnerSource)
			}
			// A configuration changes models, not runners.
			cres, err := resolve.ApplyConfiguration(res, s, "opus-claude-code")
			if err != nil {
				t.Fatal(err)
			}
			if r, _ := CorrectnessRunner(f, cres, s); r != tc.runnerName {
				t.Errorf("configuration runner %q", r)
			}
		})
	}
}

func TestSuiteWorkerUnknown(t *testing.T) {
	f := loadFactory(t, docsBenchmarks(t, nil))
	res := resolve.Resolve(f)
	s := &spec.BenchmarkSuite{Stage: spec.FieldOf("nope", diag.Pos{}, diag.Pos{})}
	if w, ok := SuiteWorker(f, res, s); ok || w != "" {
		t.Errorf("unknown stage: %q %v", w, ok)
	}
}
