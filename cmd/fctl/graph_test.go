package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ringmaster217/fctl/internal/golden"
	"github.com/ringmaster217/fctl/pkg/blueprint"
	"github.com/ringmaster217/fctl/pkg/validate"
)

const (
	blueprintGoldens = "../../pkg/blueprint/testdata/graph"
	readmeTree       = "spec-examples/readme-blueprint"
	unknownTarget    = "invalid/blueprint.edge-target-unknown"
)

func gtree(p string) string { return filepath.Join(corpus, p) }

func TestGraphGolden(t *testing.T) {
	tests := []struct {
		name   string
		args   []string
		exit   int
		stdout string // golden file; "" means stdout must be empty
		stderr string // golden file; "" means stderr must be empty
	}{
		{"readme-blueprint", []string{"graph", "--factory", gtree(readmeTree)}, 0, "readme-blueprint.mmd", ""},
		{"readme-blueprint dot", []string{"graph", "--factory", gtree(readmeTree), "--format", "dot"}, 0, "readme-blueprint.dot", ""},
		{"readme-blueprint mermaid explicit", []string{"graph", "--factory", gtree(readmeTree), "--format", "mermaid"}, 0, "readme-blueprint.mmd", ""},
		{"readme-blueprint json", []string{"--output", "json", "graph", "--factory", gtree(readmeTree)}, 0, "readme-blueprint.json", ""},
		{"kitchen-sink (has warnings)", []string{"graph", "--factory", gtree("valid/kitchen-sink")}, 0, "kitchen-sink.mmd", ""},
		{"refused", []string{"graph", "--factory", gtree(unknownTarget)}, 1, "", "refused.stderr"},
		{"refused json", []string{"--output", "json", "graph", "--factory", gtree(unknownTarget)}, 1, "refused.json", ""},
		{"forced", []string{"graph", "--factory", gtree(unknownTarget), "--force"}, 0, "forced.mmd", "forced.stderr"},
		{"forced json", []string{"--output", "json", "graph", "--factory", gtree(unknownTarget), "--force"}, 0, "forced.json", ""},
		{"forced valid", []string{"graph", "--factory", gtree(readmeTree), "--force"}, 0, "readme-blueprint.mmd", ""},
		{"extends forced", []string{"graph", "--factory", gtree("invalid/policy.blueprint-extends-unsupported"), "--force"}, 1, "", "extends-forced.stderr"},
		{"not loaded forced", []string{"graph", "--factory", gtree("invalid/tree.factory-missing"), "--force"}, 1, "", "not-loaded-forced.stderr"},
		{"no blueprint", []string{"graph", "--factory", gtree("valid/explain")}, 1, "", "no-blueprint.stderr"},
		{"no blueprint, invalid", []string{"graph", "--factory", gtree("invalid/automation.no-blueprint")}, 1, "", "no-blueprint.stderr"},
		{"no blueprint json", []string{"--output", "json", "graph", "--factory", gtree("valid/explain")}, 1, "no-blueprint.json", ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			code, stdout, stderr := runValidate(t, tt.args...)
			if code != tt.exit {
				t.Errorf("exit code = %d, want %d", code, tt.exit)
			}
			check := func(stream, got, file string) {
				if file == "" {
					if got != "" {
						t.Errorf("%s = %q, want empty", stream, got)
					}
					return
				}
				golden.Assert(t, filepath.Join("testdata", "graph", file), []byte(got))
				if strings.HasSuffix(file, ".json") && !json.Valid([]byte(got)) {
					t.Errorf("%s is not JSON:\n%s", stream, got)
				}
			}
			check("stdout", stdout, tt.stdout)
			check("stderr", stderr, tt.stderr)
		})
	}
}

// TestGraphMatchesRenderGolden proves the command adds nothing to the renderer.
func TestGraphMatchesRenderGolden(t *testing.T) {
	groups, err := os.ReadDir(blueprintGoldens)
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	for _, g := range groups {
		files, err := os.ReadDir(filepath.Join(blueprintGoldens, g.Name()))
		if err != nil {
			t.Fatal(err)
		}
		for _, f := range files {
			ext := filepath.Ext(f.Name())
			format := map[string]string{".mmd": "mermaid", ".dot": "dot"}[ext]
			if format == "" {
				t.Fatalf("unexpected file %s", f.Name())
			}
			tree := strings.TrimSuffix(f.Name(), ext)
			t.Run(g.Name()+"/"+f.Name(), func(t *testing.T) {
				want, err := os.ReadFile(filepath.Join(blueprintGoldens, g.Name(), f.Name()))
				if err != nil {
					t.Fatal(err)
				}
				args := []string{"graph", "--factory", gtree(g.Name() + "/" + tree), "--format", format}
				if g.Name() == "invalid" {
					args = append(args, "--force")
				}
				code, stdout, _ := runValidate(t, args...)
				if code != 0 {
					t.Errorf("exit code = %d", code)
				}
				if stdout != string(want) {
					t.Errorf("stdout differs from %s\n--- want ---\n%s--- got ---\n%s", f.Name(), want, stdout)
				}
			})
			n++
		}
	}
	if n == 0 {
		t.Fatal("no goldens found")
	}
}

// TestGraphDocExamples keeps docs/graph.md in step with the README goldens.
func TestGraphDocExamples(t *testing.T) {
	doc, err := os.ReadFile("../../docs/graph.md")
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range []string{"readme-blueprint.mmd", "readme-blueprint.dot"} {
		want, err := os.ReadFile(filepath.Join("testdata", "graph", f))
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(doc), string(want)) {
			t.Errorf("docs/graph.md does not contain %s verbatim", f)
		}
	}
}

func TestGraphBadFormat(t *testing.T) {
	code, stdout, stderr := runValidate(t, "graph", "--format", "svg", "--factory", gtree(readmeTree))
	if code != 2 || stdout != "" || !strings.Contains(stderr, `invalid --format "svg": must be "mermaid" or "dot"`) {
		t.Errorf("code=%d stdout=%q stderr=%q", code, stdout, stderr)
	}
}

func TestGraphFlagsAreLocal(t *testing.T) {
	for _, flag := range []string{"--format", "--force"} {
		args := []string{flag}
		if flag == "--format" {
			args = append(args, "dot")
		}
		if code, _, _ := runValidate(t, args...); code != 2 {
			t.Errorf("fctl %s: exit code = %d, want 2", flag, code)
		}
	}
}

func TestGraphMissingDirectory(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "nope")
	for _, args := range [][]string{
		{"graph", "--factory", missing},
		{"--output", "json", "graph", "--factory", missing},
	} {
		code, stdout, stderr := runValidate(t, args...)
		if code != 2 || stdout != "" || stderr == "" {
			t.Errorf("%v: code=%d stdout=%q stderr=%q", args, code, stdout, stderr)
		}
	}
}

func TestDrawGraph(t *testing.T) {
	tests := []struct {
		name       string
		tree       string
		force      bool
		wantDrawn  bool
		wantReason string // substring
		wantReport bool
	}{
		{"valid", readmeTree, false, true, "", false},
		{"valid with --force", readmeTree, true, true, "", false},
		{"no blueprint", "valid/explain", false, false, "has no blueprint", false},
		{"no blueprint, invalid", "invalid/automation.no-blueprint", false, false, "has no blueprint", false},
		{"no blueprint, forced", "valid/explain", true, false, "has no blueprint", false},
		{"invalid", unknownTarget, false, false, "the factory has errors", true},
		{"invalid, forced", unknownTarget, true, true, "", false},
		{"not loaded", "invalid/tree.factory-missing", false, false, "the factory has errors", true},
		{"not loaded, forced", "invalid/tree.factory-missing", true, false, "missing or failed validation", true},
		{"extends", "invalid/policy.blueprint-extends-unsupported", false, false, "the factory has errors", true},
		{"extends, forced", "invalid/policy.blueprint-extends-unsupported", true, false, "no inline graph", true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r, err := validate.Run(gtree(tt.tree))
			if err != nil {
				t.Fatal(err)
			}
			o, err := drawGraph(r, blueprint.Mermaid, tt.force)
			if err != nil {
				t.Fatal(err)
			}
			if drawn := o.diagram != ""; drawn != tt.wantDrawn {
				t.Errorf("drawn = %v, want %v", drawn, tt.wantDrawn)
			}
			if !strings.Contains(o.reason, tt.wantReason) || (tt.wantDrawn && o.reason != "") || (!tt.wantDrawn && o.reason == "") {
				t.Errorf("reason = %q, want it to contain %q", o.reason, tt.wantReason)
			}
			if o.showReport != tt.wantReport {
				t.Errorf("showReport = %v, want %v", o.showReport, tt.wantReport)
			}
		})
	}
}
