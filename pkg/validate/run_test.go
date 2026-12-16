package validate

import (
	"path/filepath"
	"slices"
	"testing"

	fixtures "github.com/ringmaster217/fctl/internal/corpus"
	"github.com/ringmaster217/fctl/pkg/diag"
)

func TestSummaryString(t *testing.T) {
	for _, tt := range []struct {
		s    Summary
		want string
	}{
		{Summary{0, 0, 0}, "0 errors, 0 warnings in 0 files"},
		{Summary{1, 1, 1}, "1 error, 1 warning in 1 file"},
		{Summary{3, 2, 14}, "3 errors, 2 warnings in 14 files"},
		{Summary{1, 0, 2}, "1 error, 0 warnings in 2 files"},
		{Summary{0, 1, 0}, "0 errors, 1 warning in 0 files"},
	} {
		if got := tt.s.String(); got != tt.want {
			t.Errorf("%+v = %q, want %q", tt.s, got, tt.want)
		}
	}
}

func TestSummaryPasses(t *testing.T) {
	for _, tt := range []struct {
		s              Summary
		relaxed, tight bool
	}{
		{Summary{0, 0, 3}, true, true},
		{Summary{0, 2, 3}, true, false},
		{Summary{1, 0, 3}, false, false},
	} {
		if got := tt.s.Passes(false); got != tt.relaxed {
			t.Errorf("%+v Passes(false) = %v", tt.s, got)
		}
		if got := tt.s.Passes(true); got != tt.tight {
			t.Errorf("%+v Passes(true) = %v", tt.s, got)
		}
	}
}

func TestRunFiles(t *testing.T) {
	for dir, want := range map[string]int{
		"valid/kitchen-sink":                 11,
		"spec-examples/readme-blueprint":     3,
		"invalid/parse.frontmatter-unclosed": 3,
	} {
		r, err := Run(filepath.Join(corpus, dir))
		if err != nil {
			t.Fatal(err)
		}
		if r.Summary.Files != want {
			t.Errorf("%s: Files = %d, want %d", dir, r.Summary.Files, want)
		}
	}
}

func TestRunNoCascade(t *testing.T) {
	const (
		badBuilder = "---\nworkerRole: implement\nrunner: 5\n---\nYou build.\n"
		automation = "---\nworker: builder\nenabled: false\ntriggers:\n  - provider: github\n    event: issue_opened\n---\nGo.\n"
	)
	staffed := baseFactory + `blueprint:
  worker: foreman
  start:
    to: build
  stages:
    build:
      worker: builder
      prompt: Build it.
      to: end
`
	tests := []struct {
		name  string
		files map[string]string
		want  []diag.Code
	}{
		{"stage worker fails schema", tree(map[string]string{"factory.yaml": staffed, "workers/builder/worker.md": badBuilder}), []diag.Code{"schema.wrong-type"}},
		{"automation worker fails schema", tree(map[string]string{"workers/builder/worker.md": badBuilder, "automations/go/automation.md": automation}), []diag.Code{"schema.wrong-type"}},
		{"spawnableBy worker fails schema", tree(map[string]string{
			"workers/builder/worker.md": badBuilder,
			"workers/tester/worker.md":  "---\nworkerRole: verify\nspawnableBy: [builder]\n---\nYou test.\n",
		}), []diag.Code{"schema.wrong-type"}},
		{"foreman fails schema", tree(map[string]string{"workers/foreman/worker.md": "---\nworkerRole: foreman\nrunner: 5\n---\nYou coordinate.\n"}), []diag.Code{"schema.wrong-type"}},
		{"worker fails parse", tree(map[string]string{
			"workers/builder/worker.md":    "---\nworkerRole: implement\nYou build.\n",
			"automations/go/automation.md": automation,
		}), []diag.Code{"parse.frontmatter-unclosed"}},
		{"manifest fails schema", tree(map[string]string{
			"factory.yaml":              "schemaVersion: \"0.2.0\"\nname: 5\nrepositories:\n  - owner: acme\n    name: app\nworkerDefaults:\n  harness:\n    type: claude-code\n    model: claude-sonnet-4-5\n",
			"workers/builder/worker.md": "---\nworkerRole: implement\nrunner: ghost\n---\nYou build.\n",
		}), []diag.Code{"schema.wrong-type", "runner.not-found"}},
		{"definition missing still reports references (accepted, T13)", tree(map[string]string{
			"workers/builder/skills/x/SKILL.md": "A skill.\n",
			"automations/go/automation.md":      automation,
		}), []diag.Code{"tree.definition-missing", "automation.worker-not-found"}},
		{"unsupported version", tree(map[string]string{
			"factory.yaml":              "schemaVersion: \"0.3.0\"\nname: x\n",
			"workers/builder/worker.md": badBuilder,
		}), []diag.Code{"schema.version-unsupported"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r, err := Run(writeTree(t, tt.files))
			if err != nil {
				t.Fatal(err)
			}
			got := fixtures.Codes(r.Diagnostics)
			slices.Sort(got)
			want := slices.Clone(tt.want)
			slices.Sort(want)
			if !slices.Equal(got, want) {
				t.Errorf("codes = %v, want %v\n%s", got, want, renderDiags(t, r.Diagnostics))
			}
		})
	}
}

func TestRunMissingRoot(t *testing.T) {
	r, err := Run(filepath.Join(t.TempDir(), "nope"))
	if err == nil || r != nil {
		t.Fatalf("Run = %v, %v; want nil, error", r, err)
	}
}
