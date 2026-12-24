package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/ringmaster217/fctl/internal/golden"
)

const mixedTree = "testdata/trees/mixed"

func TestValidateGolden(t *testing.T) {
	c := func(p string) string { return filepath.Join(corpus, p) }
	tests := []struct {
		golden string
		tree   string
		flags  []string
		json   bool
		exit   int
	}{
		{"readme-blueprint.txt", c("spec-examples/readme-blueprint"), nil, false, 0},
		{"readme-blueprint.json", c("spec-examples/readme-blueprint"), nil, true, 0},
		{"kitchen-sink.txt", c("valid/kitchen-sink"), nil, false, 0},
		{"kitchen-sink.json", c("valid/kitchen-sink"), nil, true, 0},
		{"kitchen-sink-strict.txt", c("valid/kitchen-sink"), []string{"--strict"}, false, 1},
		{"kitchen-sink-strict.json", c("valid/kitchen-sink"), []string{"--strict"}, true, 1},
		{"schema-unknown-key.txt", c("invalid/schema.unknown-key"), nil, false, 1},
		{"schema-unknown-key.json", c("invalid/schema.unknown-key"), nil, true, 1},
		{"repo-ambiguous.txt", c("invalid/repo.ambiguous"), nil, false, 1},
		{"factory-missing.txt", c("invalid/tree.factory-missing"), nil, false, 1},
		{"mixed.txt", mixedTree, nil, false, 1},
		{"mixed.json", mixedTree, nil, true, 1},
		{"explain-readme-blueprint.txt", c("spec-examples/readme-blueprint"), []string{"--explain"}, false, 0},
		{"explain-readme-blueprint.json", c("spec-examples/readme-blueprint"), []string{"--explain"}, true, 0},
		{"explain-docs-blueprints.txt", c("spec-examples/docs-blueprints"), []string{"--explain"}, false, 0},
		{"explain-kitchen-sink.txt", c("valid/kitchen-sink"), []string{"--explain"}, false, 0},
		{"explain-kitchen-sink.json", c("valid/kitchen-sink"), []string{"--explain"}, true, 0},
		{"explain-parallel.txt", c("valid/parallel"), []string{"--explain"}, false, 0},
		{"explain-scripts.txt", c("valid/scripts"), []string{"--explain"}, false, 0},
		{"explain-scripts.json", c("valid/scripts"), []string{"--explain"}, true, 0},
		{"explain-x-fctl.txt", c("valid/x-fctl"), []string{"--explain"}, false, 0},
		{"explain-explain.txt", c("valid/explain"), []string{"--explain"}, false, 0},
		{"explain-network.txt", c("valid/network"), []string{"--explain"}, false, 0},
		{"explain-network.json", c("valid/network"), []string{"--explain"}, true, 0},
		{"explain-explain.json", c("valid/explain"), []string{"--explain"}, true, 0},
		{"explain-invalid.txt", c("invalid/schema.unknown-key"), []string{"--explain"}, false, 1},
		{"explain-invalid.json", c("invalid/schema.unknown-key"), []string{"--explain"}, true, 1},
		{"explain-strict.txt", c("valid/kitchen-sink"), []string{"--strict", "--explain"}, false, 1},
		{"explain-strict.json", c("valid/kitchen-sink"), []string{"--strict", "--explain"}, true, 1},
	}
	for _, tt := range tests {
		t.Run(tt.golden, func(t *testing.T) {
			var args []string
			if tt.json {
				args = append(args, "--output", "json")
			}
			args = append(args, "validate", "--factory", tt.tree)
			args = append(args, tt.flags...)
			code, stdout, stderr := runValidate(t, args...)
			if code != tt.exit {
				t.Errorf("exit code = %d, want %d", code, tt.exit)
			}
			if stderr != "" {
				t.Errorf("stderr = %q, want empty", stderr)
			}
			if tt.json && !json.Valid([]byte(stdout)) {
				t.Errorf("stdout is not JSON:\n%s", stdout)
			}
			golden.Assert(t, filepath.Join("testdata", "validate", tt.golden), []byte(stdout))
		})
	}
}

// TestValidateMixedCodes pins the exact diagnostics of the mixed tree, so a
// cascade regression fails readably even when goldens are regenerated.
func TestValidateMixedCodes(t *testing.T) {
	code, stdout, _ := runValidate(t, "--output", "json", "validate", "--factory", mixedTree)
	if code != 1 {
		t.Fatalf("code = %d", code)
	}
	var got struct {
		Summary     jsonSummary `json:"summary"`
		Diagnostics []struct {
			Code string `json:"code"`
		} `json:"diagnostics"`
	}
	if err := json.Unmarshal([]byte(stdout), &got); err != nil {
		t.Fatal(err)
	}
	var codes []string
	for _, d := range got.Diagnostics {
		codes = append(codes, d.Code)
	}
	slices.Sort(codes)
	want := []string{"parse.frontmatter-unclosed", "policy.automation-will-not-fire", "policy.runner-os-unsupported", "runner.not-found", "schema.unknown-key", "xfctl.delivery-update-pr"}
	if !slices.Equal(codes, want) {
		t.Errorf("codes = %v, want %v", codes, want)
	}
	if got.Summary.Errors != 5 || got.Summary.Warnings != 1 || got.Summary.Files != 8 {
		t.Errorf("summary = %+v", got.Summary)
	}
}

func readJSON(t *testing.T, path string) any {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var v any
	if err := json.Unmarshal(b, &v); err != nil {
		t.Fatal(err)
	}
	return v
}

// TestExplainJSONMatchesResolveGolden checks that the explain object is the
// resolve package's JSON, unchanged, plus the egress, blueprint, judges and
// benchmarks sections.
func TestExplainJSONMatchesResolveGolden(t *testing.T) {
	for _, name := range []string{"readme-blueprint", "kitchen-sink"} {
		cli := readJSON(t, filepath.Join("testdata", "validate", "explain-"+name+".json")).(map[string]any)
		want := readJSON(t, filepath.Join("..", "..", "pkg", "resolve", "testdata", name+".json"))
		explain, _ := cli["explain"].(map[string]any)
		if _, ok := explain["blueprint"]; !ok {
			t.Errorf("%s: explain has no blueprint section", name)
		}
		if _, ok := explain["egress"]; !ok {
			t.Errorf("%s: explain has no egress section", name)
		}
		delete(explain, "egress")
		delete(explain, "blueprint")
		delete(explain, "benchmarks")
		delete(explain, "judges")
		if !reflect.DeepEqual(explain, want) {
			t.Errorf("%s: explain differs from pkg/resolve/testdata/%s.json", name, name)
		}
	}
}

func TestValidateStrict(t *testing.T) {
	dir := filepath.Join(corpus, "invalid", "automation.schedule-name-duplicate")
	for _, strict := range []bool{false, true} {
		args := []string{"validate", "--factory", dir}
		want := 0
		if strict {
			args = append(args, "--strict")
			want = 1
		}
		code, stdout, stderr := runValidate(t, args...)
		if code != want || stderr != "" || !strings.Contains(stdout, "warning[automation.schedule-name-duplicate]") {
			t.Errorf("strict=%v: code=%d stderr=%q stdout=%q", strict, code, stderr, stdout)
		}
		if strict && !strings.Contains(stdout, "(--strict: warnings fail validation)") {
			t.Errorf("stdout lacks the strict note: %q", stdout)
		}
	}
}

func TestValidateFlagsAreLocal(t *testing.T) {
	for _, f := range []string{"--explain", "--strict"} {
		if code, _, _ := runValidate(t, f); code != 2 {
			t.Errorf("fctl %s: code = %d, want 2", f, code)
		}
	}
}

func TestValidateMissingDirectoryJSON(t *testing.T) {
	code, stdout, stderr := runValidate(t, "--output", "json", "validate", "--factory", filepath.Join(t.TempDir(), "nope"))
	if code != 2 || stdout != "" || stderr == "" {
		t.Errorf("code=%d stdout=%q stderr=%q", code, stdout, stderr)
	}
}
