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

func TestBenchScorers(t *testing.T) {
	scorer := func(name, target string) string {
		return "---\nname: " + name + "\n" + target + "labels:\n  - value: good\n    score: 1\n  - value: poor\n    score: 0\npassingScore: 1\n---\nJudge it.\n"
	}
	edit := map[string]string{
		"benchmarks/whole/suite.yaml":                         "name: Whole\nscopeMode: task\ntasks: [fix-webhook-idempotency]\n",
		"benchmarks/whole/tasks/fix-webhook-idempotency.yaml": "title: Fix it\nprompt: Fix the webhook.\nsuccessCriteria: Duplicates record one entry.\n",
		"scorers/run/scorer.md":                               scorer("Run", "scopeMode: task\n"),
		"scorers/boss/scorer.md":                              scorer("Boss", "workers: [foreman]\n"),
		"scorers/impl/scorer.md":                              scorer("Impl", "workers: [implementer]\n"),
		"scorers/stage/scorer.md":                             scorer("Stage", "stages: [implement]\n"),
	}
	picked := func(f *spec.Factory, suite string) string {
		t.Helper()
		s, ok := f.Suite(suite)
		if !ok {
			t.Fatalf("no suite %s", suite)
		}
		only := BenchScorers(f, resolve.Resolve(f), s)
		var out []string
		for _, sc := range f.Scorers() {
			if only(sc) {
				out = append(out, sc.Slug)
			}
		}
		return strings.Join(out, ",")
	}

	f := loadFactory(t, docsBenchmarks(t, edit))
	if got := picked(f, "implementation-bench"); got != "impl,stage" {
		t.Errorf("stage suite: %s", got)
	}
	if got := picked(f, "whole"); got != "run" {
		t.Errorf("task suite with a blueprint: %s", got)
	}

	// Without a blueprint, a task trial is the foreman's run alone.
	files := docsBenchmarks(t, edit)
	m := files["factory.yaml"]
	files["factory.yaml"] = m[:strings.Index(m, "blueprint:")]
	delete(files, "benchmarks/implementation-bench/suite.yaml")
	delete(files, "benchmarks/implementation-bench/tasks/fix-webhook-idempotency.yaml")
	delete(files, "scorers/stage/scorer.md")
	f = loadFactory(t, files)
	if got := picked(f, "whole"); got != "boss,run" {
		t.Errorf("task suite without a blueprint: %s", got)
	}
}
