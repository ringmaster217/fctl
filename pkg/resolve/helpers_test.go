package resolve_test

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ringmaster217/fctl/pkg/diag"
	"github.com/ringmaster217/fctl/pkg/resolve"
	"github.com/ringmaster217/fctl/pkg/spec"
	"github.com/ringmaster217/fctl/pkg/validate"
)

const corpus = "../../testdata/factories"

const baseFactory = `schemaVersion: "0.2.0"
name: resolve-test
repositories:
  - owner: acme
    name: app
  - owner: docs-team
    name: docs
    deferred: true
  - owner: tools
    name: cli
    deferred: true
networkPolicy:
  allowedHosts: [factory.example.com]
workerDefaults:
  harness:
    type: claude-code
    model: base-model
    reasoningLevel: medium
    auth:
      source: environment
  runner: linux
  secrets: [BASE_SECRET]
  mcpServers:
    base:
      url: https://base.example.com
scorerDefaults:
  model: judge-model
  runner: judge-box
  secrets: [JUDGE_SECRET]
  mcpServers:
    judge:
      url: https://judge.example.com
`

const runnerYAML = "platform:\n  linux:\n    dockerImage: alpine:3\n"

func baseFiles() map[string]string {
	return map[string]string{
		"factory.yaml":              baseFactory,
		"workers/foreman/worker.md": "---\nworkerRole: foreman\n---\nYou coordinate.\n",
		"workers/builder/worker.md": builder(""),
		"runners/linux.yaml":        runnerYAML,
		"runners/big.yaml":          runnerYAML,
		"runners/judge-box.yaml":    runnerYAML,
	}
}

// tree returns baseFiles with overrides applied; an override of "" deletes the file.
func tree(overrides map[string]string) map[string]string {
	files := baseFiles()
	for p, c := range overrides {
		if c == "" {
			delete(files, p)
		} else {
			files[p] = c
		}
	}
	return files
}

func builder(extra string) string {
	return "---\nworkerRole: implement\n" + extra + "---\nYou build.\n"
}

func nightly(extra string) string {
	return "---\nworker: builder\n" + extra + "triggers:\n  - provider: github\n    event: issue_opened\n---\nRun it.\n"
}

func quality(extra string) string {
	return "---\nname: Quality\nworkers: [builder]\nlabels:\n  - value: pass\n    score: 1\n  - value: fail\n    score: 0\npassingScore: 0.5\n" + extra + "---\nGrade the run.\n"
}

func skill(name string) string {
	return "---\nname: " + name + "\ndescription: A skill.\n---\nDo it.\n"
}

// swap replaces old with new once and fails when old is absent.
func swap(t *testing.T, text, from, to string) string {
	t.Helper()
	if !strings.Contains(text, from) {
		t.Fatalf("swap: %q not found in\n%s", from, text)
	}
	return strings.Replace(text, from, to, 1)
}

// lineOf returns the 1-based number of the line equal to line (trailing spaces
// trimmed). With after == "" exactly one line must match; otherwise the first
// match after the first line equal to after.
func lineOf(t *testing.T, text, line, after string) int {
	t.Helper()
	lines := strings.Split(text, "\n")
	start := 0
	if after != "" {
		start = -1
		for i, l := range lines {
			if strings.TrimRight(l, " ") == after {
				start = i + 1
				break
			}
		}
		if start < 0 {
			t.Fatalf("lineOf: anchor %q not found", after)
		}
	}
	var hits []int
	for i := start; i < len(lines); i++ {
		if strings.TrimRight(lines[i], " ") == line {
			hits = append(hits, i+1)
		}
	}
	if len(hits) == 0 || (after == "" && len(hits) != 1) {
		t.Fatalf("lineOf: %q matches lines %v in\n%s", line, hits, text)
	}
	return hits[0]
}

func writeTree(t *testing.T, files map[string]string) string {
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

func render(t *testing.T, ds []diag.Diagnostic) string {
	t.Helper()
	var b bytes.Buffer
	if err := diag.WriteText(&b, ds); err != nil {
		t.Fatal(err)
	}
	return b.String()
}

// assemble runs Discover, ParseAll, Schemas and Assemble, and returns the
// factory and every diagnostic. A nil factory means Discover failed.
func assemble(t *testing.T, dir string) (*spec.Factory, []diag.Diagnostic) {
	t.Helper()
	var c diag.Collector
	inv, err := spec.Discover(dir, &c)
	if err != nil {
		return nil, c.Sorted()
	}
	docs, err := spec.ParseAll(inv, &c)
	if err != nil {
		t.Fatal(err)
	}
	passed, err := validate.Schemas(docs, &c)
	if err != nil {
		t.Fatal(err)
	}
	f, err := spec.Assemble(inv, passed)
	if err != nil {
		t.Fatal(err)
	}
	return f, c.Sorted()
}

// load assembles dir and runs Invariants (not Policy); any error diagnostic
// fails the test.
func load(t *testing.T, dir string) *spec.Factory {
	t.Helper()
	f, ds := assemble(t, dir)
	if f == nil {
		t.Fatalf("discover failed:\n%s", render(t, ds))
	}
	var c diag.Collector
	validate.Invariants(f, &c)
	ds = append(ds, c.Sorted()...)
	for _, d := range ds {
		if d.Severity == diag.Error {
			t.Fatalf("tree is not valid:\n%s", render(t, ds))
		}
	}
	return f
}

func subdirs(t *testing.T, dir string) []string {
	t.Helper()
	ents, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, e := range ents {
		if e.IsDir() {
			out = append(out, e.Name())
		}
	}
	return out
}

func skillSrc(level resolve.Level, path string) resolve.Source {
	return resolve.Source{Level: level, Pos: diag.Pos{File: path}}
}
