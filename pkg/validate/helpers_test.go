package validate

import (
	"bytes"
	"os"
	"testing"

	"github.com/ringmaster217/fctl/internal/golden"
	"github.com/ringmaster217/fctl/pkg/diag"
	"github.com/ringmaster217/fctl/pkg/spec"
	"github.com/ringmaster217/fctl/pkg/spec/schemas"
)

const corpus = "../../testdata/factories"

func renderDiags(t *testing.T, ds []diag.Diagnostic) []byte {
	t.Helper()
	var b bytes.Buffer
	if err := diag.WriteText(&b, ds); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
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

func mustSet(t *testing.T) *schemas.Set {
	t.Helper()
	set, err := schemas.Load("0.2.0")
	if err != nil {
		t.Fatal(err)
	}
	return set
}

// parseText parses text as a document of kind k at path, failing the test on
// any parse diagnostic.
func parseText(t *testing.T, k spec.ResourceKind, path, text string) *spec.Document {
	t.Helper()
	var c diag.Collector
	e := spec.Entry{Kind: k, Path: path}
	var (
		doc *spec.Document
		ok  bool
	)
	switch k {
	case spec.KindWorker, spec.KindAutomation, spec.KindScorer:
		doc, ok = spec.ParseMarkdown(e, []byte(text), &c)
	default:
		doc, ok = spec.ParseYAML(e, []byte(text), &c)
	}
	if !ok || len(c.Sorted()) != 0 {
		t.Fatalf("parse %s: ok=%v\n%s", path, ok, renderDiags(t, c.Sorted()))
	}
	return doc
}

// loadTree runs discover, parse and schema validation on a fixture tree.
func loadTree(t *testing.T, dir string) (docs, passed []*spec.Document, ds []diag.Diagnostic) {
	t.Helper()
	var c diag.Collector
	inv, err := spec.Discover(dir, &c)
	if err != nil {
		t.Fatal(err)
	}
	docs, err = spec.ParseAll(inv, &c)
	if err != nil {
		t.Fatal(err)
	}
	passed, err = Schemas(docs, &c)
	if err != nil {
		t.Fatal(err)
	}
	return docs, passed, c.Sorted()
}

func goldenAssert(t *testing.T, path string, got []byte) {
	t.Helper()
	golden.Assert(t, path, got)
}
