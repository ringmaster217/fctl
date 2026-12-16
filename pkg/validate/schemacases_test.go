package validate

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ringmaster217/fctl/pkg/diag"
	"github.com/ringmaster217/fctl/pkg/spec"
	"github.com/ringmaster217/fctl/pkg/spec/schemas"
)

// TestSchemaCases checks the message for each fault in
// testdata/schema/<kind>/<case>.<ext>: one document, valid except for the
// fault its name gives, next to a golden file with the diagnostics.
func TestSchemaCases(t *testing.T) {
	set := mustSet(t)
	for _, k := range schemas.Kinds() {
		dir := filepath.Join("testdata", "schema", string(k))
		ents, err := os.ReadDir(dir)
		if err != nil {
			t.Fatalf("kind %s needs at least one case: %v", k, err)
		}
		wantExt := ".yaml"
		switch k {
		case schemas.KindWorker, schemas.KindAutomation, schemas.KindScorer:
			wantExt = ".md"
		}
		n := 0
		for _, e := range ents {
			name := e.Name()
			if strings.HasSuffix(name, ".golden") {
				continue
			}
			n++
			t.Run(string(k)+"/"+name, func(t *testing.T) {
				if filepath.Ext(name) != wantExt {
					t.Fatalf("%s must have extension %s", name, wantExt)
				}
				data, err := os.ReadFile(filepath.Join(dir, name))
				if err != nil {
					t.Fatal(err)
				}
				doc := parseText(t, spec.ResourceKind(k), string(k)+"/"+name, string(data))
				var c diag.Collector
				ok, err := CheckDocument(set, doc, &c)
				if err != nil {
					t.Fatal(err)
				}
				ds := c.Sorted()
				if ok || len(ds) == 0 {
					t.Fatalf("want a failing document, got ok=%v with %d diagnostics", ok, len(ds))
				}
				for _, d := range ds {
					if !strings.HasPrefix(string(d.Code), "schema.") {
						t.Errorf("unexpected code %s", d.Code)
					}
				}
				goldenAssert(t, filepath.Join(dir, strings.TrimSuffix(name, wantExt)+".golden"), renderDiags(t, ds))
			})
		}
		if n == 0 {
			t.Errorf("kind %s has no cases", k)
		}
	}
}

func TestSchemasValidCorpus(t *testing.T) {
	for _, name := range subdirs(t, filepath.Join(corpus, "valid")) {
		t.Run(name, func(t *testing.T) {
			docs, passed, ds := loadTree(t, filepath.Join(corpus, "valid", name))
			if len(ds) != 0 {
				t.Errorf("want no diagnostics, got:\n%s", renderDiags(t, ds))
			}
			if len(passed) != len(docs) {
				t.Errorf("passed %d of %d documents", len(passed), len(docs))
			}
		})
	}
}

func TestSchemasInvalidCorpus(t *testing.T) {
	schemaDirs := 0
	for _, name := range subdirs(t, filepath.Join(corpus, "invalid")) {
		dir := filepath.Join(corpus, "invalid", name)
		if !strings.HasPrefix(name, "schema.") {
			t.Run(name, func(t *testing.T) {
				_, _, ds := loadTree(t, dir)
				for _, d := range ds {
					if strings.HasPrefix(string(d.Code), "schema.") {
						t.Errorf("fixture should be schema-valid, got %s: %s", d.Code, d.Message)
					}
				}
			})
			continue
		}
		schemaDirs++
		t.Run(name, func(t *testing.T) {
			_, _, ds := loadTree(t, dir)
			if len(ds) == 0 {
				t.Fatal("want diagnostics, got none")
			}
			for _, d := range ds {
				if string(d.Code) != name {
					t.Errorf("unexpected code %s: %s", d.Code, d.Message)
				}
			}
			goldenAssert(t, filepath.Join(dir, "expected.txt"), renderDiags(t, ds))
		})
	}
	if schemaDirs != 7 {
		t.Errorf("found %d invalid/schema.* fixtures, want 7", schemaDirs)
	}
}
