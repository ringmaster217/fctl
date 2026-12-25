package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/ringmaster217/fctl/pkg/validate"
)

func TestDocs(t *testing.T) {
	code, list, errOut := runIn(t, "", "docs")
	if code != 0 || errOut != "" {
		t.Fatalf("docs: %d %q", code, errOut)
	}
	topics, err := docTopics()
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"authoring", "init", "blueprints", "x-fctl"} {
		if !strings.Contains(list, "\n"+want+" ") && !strings.HasPrefix(list, want+" ") {
			t.Errorf("the list lacks %q:\n%s", want, list)
		}
	}
	for _, topic := range topics {
		code, out, errOut := runIn(t, "", "docs", topic.Name)
		if code != 0 || errOut != "" || out != read(t, "../../docs/"+topic.Name+".md") {
			t.Errorf("docs %s: code=%d stderr=%q", topic.Name, code, errOut)
		}
	}
	for _, name := range []string{"nope", "releasing", "../go.mod"} {
		if code, out, _ := runIn(t, "", "docs", name); code != 2 || out != "" {
			t.Errorf("docs %s: code=%d stdout=%q, want a usage error", name, code, out)
		}
	}
}

func TestSchema(t *testing.T) {
	for _, name := range schemaNames() {
		code, out, errOut := runIn(t, "", "schema", name)
		if code != 0 || errOut != "" || !json.Valid([]byte(out)) {
			t.Errorf("schema %s: code=%d stderr=%q", name, code, errOut)
		}
	}
	if code, out, _ := runIn(t, "", "schema", "nope"); code != 2 || out != "" {
		t.Errorf("schema nope: code=%d stdout=%q, want a usage error", code, out)
	}
}

// TestAuthoringExample writes the files of docs/authoring.md and validates
// them, so the page a coding agent copies from cannot drift from the schemas.
func TestAuthoringExample(t *testing.T) {
	blocks := regexp.MustCompile("(?s)<!-- file: (\\S+) -->\n```\\w+\n(.*?\n)```\n").
		FindAllStringSubmatch(read(t, "../../docs/authoring.md"), -1)
	dir := t.TempDir()
	for _, b := range blocks {
		p := filepath.Join(dir, filepath.FromSlash(b[1]))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(b[2]), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	r, err := validate.Run(dir)
	if err != nil {
		t.Fatal(err)
	}
	// Every block is a resource or a prompt file the inventory counts.
	if len(r.Diagnostics) != 0 || len(blocks) != 12 {
		t.Errorf("%d blocks, summary %+v, diagnostics %v", len(blocks), r.Summary, r.Diagnostics)
	}
}
