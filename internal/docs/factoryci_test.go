package docs

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"go.yaml.in/yaml/v3"
)

// workflowMarker comes before the sample workflow in docs/security.md.
const workflowMarker = "<!-- docs-test: workflow -->"

// sampleWorkflow returns the yaml block that follows workflowMarker.
func sampleWorkflow(t *testing.T) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(root, "docs", "security.md"))
	if err != nil {
		t.Fatal(err)
	}
	_, rest, ok := strings.Cut(string(b), workflowMarker)
	if !ok {
		t.Fatalf("docs/security.md lost %s", workflowMarker)
	}
	rest = strings.TrimLeft(rest, "\n")
	rest, ok = strings.CutPrefix(rest, "```yaml\n")
	if !ok {
		t.Fatalf("%s is not followed by a ```yaml block", workflowMarker)
	}
	block, _, ok := strings.Cut(rest, "\n```\n")
	if !ok {
		t.Fatal("unterminated workflow block")
	}
	return block + "\n"
}

type workflowStep struct {
	Uses string            `yaml:"uses"`
	Run  string            `yaml:"run"`
	Env  map[string]string `yaml:"env"`
}

type workflowFile struct {
	On          map[string]any    `yaml:"on"`
	Permissions map[string]string `yaml:"permissions"`
	Jobs        map[string]struct {
		RunsOn string         `yaml:"runs-on"`
		Steps  []workflowStep `yaml:"steps"`
	} `yaml:"jobs"`
}

// TestFactoryCIWorkflow keeps the sample workflow in docs/security.md honest:
// it runs on pull requests, can read the repository and nothing else, checks
// out the factory, installs a verified release, and only then runs
// fctl validate --strict.
func TestFactoryCIWorkflow(t *testing.T) {
	var w workflowFile
	if err := yaml.Unmarshal([]byte(sampleWorkflow(t)), &w); err != nil {
		t.Fatalf("the sample workflow is not valid YAML: %v", err)
	}
	if _, ok := w.On["pull_request"]; !ok {
		t.Error("the workflow does not run on pull_request, so it cannot be a required check")
	}
	if len(w.Permissions) != 1 || w.Permissions["contents"] != "read" {
		t.Errorf("permissions = %v, want only contents: read", w.Permissions)
	}
	job, ok := w.Jobs["validate"]
	if !ok || len(w.Jobs) != 1 {
		t.Fatalf("want one job named validate (the docs tell readers to require it), got %d jobs", len(w.Jobs))
	}
	checkout, install, validate := -1, -1, -1
	for i, s := range job.Steps {
		switch {
		case strings.HasPrefix(s.Uses, "actions/checkout@"):
			checkout = i
		case strings.Contains(s.Run, "gh release download"):
			install = i
			for _, want := range []string{"sha256sum --check", "gh attestation verify", "install -m 0755 fctl"} {
				if !strings.Contains(s.Run, want) {
					t.Errorf("the install step does not run %q", want)
				}
			}
			if s.Env["FCTL_VERSION"] == "" {
				t.Error("the install step does not pin FCTL_VERSION")
			}
		case strings.Contains(s.Run, "fctl validate"):
			validate = i
			if strings.TrimSpace(s.Run) != "fctl validate --strict" {
				t.Errorf("the validate step runs %q, want fctl validate --strict", strings.TrimSpace(s.Run))
			}
		}
	}
	if checkout < 0 || install < 0 || validate < 0 {
		t.Fatalf("steps missing (checkout %d, install %d, validate %d)", checkout, install, validate)
	}
	if checkout >= install || install >= validate {
		t.Errorf("steps out of order: checkout %d, install %d, validate %d", checkout, install, validate)
	}
}
