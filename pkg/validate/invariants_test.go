package validate

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	fixtures "github.com/ringmaster217/fctl/internal/corpus"
	"github.com/ringmaster217/fctl/pkg/diag"
	"github.com/ringmaster217/fctl/pkg/spec"
)

const baseFactory = `schemaVersion: "0.2.0"
name: fixture
repositories:
  - owner: acme
    name: app
workerDefaults:
  harness:
    type: claude-code
    model: claude-sonnet-4-5
`

const blueprintYAML = `blueprint:
  worker: foreman
  start:
    to: triage
  stages:
    triage:
      worker: foreman
      prompt: Triage the issue.
      to: end
`

const (
	foremanMD = "---\nworkerRole: foreman\n---\nYou coordinate the work.\n"
	builderMD = "---\nworkerRole: implement\n---\nYou build.\n"
)

// tree returns the base tree (factory.yaml + foreman) with overlay applied; an
// overlay value of "-" deletes that file.
func tree(overlay map[string]string) map[string]string {
	files := map[string]string{"factory.yaml": baseFactory, "workers/foreman/worker.md": foremanMD}
	for p, c := range overlay {
		if c == "-" {
			delete(files, p)
		} else {
			files[p] = c
		}
	}
	return files
}

// withBlueprint returns the base factory.yaml plus the blueprint.
func withBlueprint() string { return baseFactory + blueprintYAML }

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

// pipelineWith runs discover, parse, schema validation and Assemble on dir,
// then each check in order, and returns every diagnostic sorted.
func pipelineWith(t *testing.T, dir string, checks ...func(*spec.Factory, *diag.Collector)) []diag.Diagnostic {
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
	passed, err := Schemas(docs, &c)
	if err != nil {
		t.Fatal(err)
	}
	f, err := spec.Assemble(inv, passed)
	if err != nil {
		t.Fatal(err)
	}
	for _, check := range checks {
		check(f, &c)
	}
	return c.Sorted()
}

// pipelineInvariants runs every stage through Invariants on dir.
func pipelineInvariants(t *testing.T, dir string) []diag.Diagnostic {
	t.Helper()
	return pipelineWith(t, dir, Invariants)
}

// pipelineChecks is the full pipeline, exactly what fctl validate runs.
func pipelineChecks(t *testing.T, dir string) []diag.Diagnostic {
	t.Helper()
	r, err := Run(dir)
	if err != nil {
		t.Fatal(err)
	}
	return r.Diagnostics
}

// xfctlCheck adapts XFctl, which can fail internally, to pipelineWith.
func xfctlCheck(t *testing.T) func(*spec.Factory, *diag.Collector) {
	return func(f *spec.Factory, c *diag.Collector) {
		if err := XFctl(f, c); err != nil {
			t.Fatal(err)
		}
	}
}

// runInvariants writes files under a temp dir and runs the whole pipeline.
func runInvariants(t *testing.T, files map[string]string) []diag.Diagnostic {
	t.Helper()
	return pipelineInvariants(t, writeTree(t, files))
}

// brief renders each diagnostic as "code file:line".
func brief(ds []diag.Diagnostic) []string {
	out := make([]string, len(ds))
	for i, d := range ds {
		out[i] = fmt.Sprintf("%s %s:%d", d.Code, d.File, d.Line)
	}
	return out
}

type invCase struct {
	name  string
	files map[string]string
	want  []string
	// contains are substrings that must appear in the message or hint of some diagnostic.
	contains []string
}

func runInvCases(t *testing.T, cases []invCase) {
	t.Helper()
	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			ds := runInvariants(t, tt.files)
			got := brief(ds)
			if got == nil {
				got = []string{}
			}
			if !slices.Equal(got, tt.want) {
				t.Fatalf("diagnostics\n got: %q\nwant: %q\n%s", got, tt.want, renderDiags(t, ds))
			}
			for _, sub := range tt.contains {
				found := false
				for _, d := range ds {
					if strings.Contains(d.Message, sub) || strings.Contains(d.Hint, sub) {
						found = true
					}
				}
				if !found {
					t.Errorf("no diagnostic contains %q\n%s", sub, renderDiags(t, ds))
				}
			}
		})
	}
}

var invariantDomains = []string{"repo", "worker", "runner", "automation", "webhook", "scorer", "benchmark", "blueprint"}

func TestInvariantRegistry(t *testing.T) {
	seen := map[diag.Code]bool{}
	for _, ck := range invariants {
		if _, ok := diag.Lookup(ck.code); !ok {
			t.Errorf("invariant code %q is not registered", ck.code)
		}
		if seen[ck.code] {
			t.Errorf("code %q is emitted by two invariants", ck.code)
		}
		seen[ck.code] = true
	}
	for _, info := range diag.Codes() {
		domain, _, _ := strings.Cut(string(info.Code), ".")
		if slices.Contains(invariantDomains, domain) && !seen[info.Code] {
			t.Errorf("code %q is registered but no invariant emits it", info.Code)
		}
	}
	if len(invariants) != 43 {
		t.Errorf("len(invariants) = %d, want 43", len(invariants))
	}
}

func isInvariantCode(name string) bool {
	return slices.ContainsFunc(invariants, func(ck invariant) bool { return string(ck.code) == name })
}

func TestInvariantsValidCorpus(t *testing.T) {
	for _, group := range []string{"valid", "spec-examples"} {
		if _, err := os.Stat(filepath.Join(corpus, group)); err != nil {
			continue
		}
		for _, name := range subdirs(t, filepath.Join(corpus, group)) {
			t.Run(group+"/"+name, func(t *testing.T) {
				if ds := pipelineInvariants(t, filepath.Join(corpus, group, name)); len(ds) != 0 {
					t.Errorf("valid tree has diagnostics:\n%s", renderDiags(t, ds))
				}
			})
		}
	}
}

func TestInvariantsInvalidCorpus(t *testing.T) {
	n := 0
	for _, name := range subdirs(t, corpus+"/invalid") {
		t.Run(name, func(t *testing.T) {
			dir := filepath.Join(corpus, "invalid", name)
			ds := pipelineChecks(t, dir)
			extras, err := fixtures.ExtraCodes(dir)
			if err != nil {
				t.Fatal(err)
			}
			if !isInvariantCode(name) {
				for _, d := range ds {
					if isInvariantCode(string(d.Code)) && !slices.Contains(extras, d.Code) {
						t.Errorf("fixture for %s gained invariant diagnostic %s", name, d.Code)
					}
				}
				return
			}
			n++
			for _, p := range fixtures.Check(diag.Code(name), extras, fixtures.Codes(ds)) {
				t.Error(p)
			}
			goldenAssert(t, filepath.Join(dir, "expected.txt"), renderDiags(t, ds))
		})
	}
	if n != len(invariants) {
		t.Errorf("%d invariant fixtures, want %d", n, len(invariants))
	}
}

func TestIsHeaderToken(t *testing.T) {
	for s, want := range map[string]bool{
		"X-GitHub-Delivery": true, "Idempotency-Key": true, "a.b_c~d": true,
		"": false, " X-Id": false, "X:Id": false, "X Id": false, "é": false,
	} {
		if got := isHeaderToken(s); got != want {
			t.Errorf("isHeaderToken(%q) = %t, want %t", s, got, want)
		}
	}
}
