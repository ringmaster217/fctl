package diag

import (
	"bytes"
	"testing"

	"github.com/ringmaster217/fctl/internal/golden"
)

// renderFixture covers every location form, both severities, a hint and
// multi-line messages and hints.
func renderFixture() []Diagnostic {
	var c Collector
	c.Add(Diagnostic{Code: testErrA, Pos: Pos{File: "workers/build/worker.md", Line: 3, Column: 5, Pointer: "/runner"},
		Message: `runner "gpu" does not exist`, Hint: "declared runners: linux"})
	c.Add(Diagnostic{Code: testWarnA, Pos: Pos{File: "factory.yaml", Line: 12},
		Message: "automations do not fire in fctl v1"})
	c.Add(Diagnostic{Code: testErrB, Pos: Pos{File: "factory.yaml", Pointer: "/blueprint/stages/triage"},
		Message: "stage is unreachable"})
	c.Add(Diagnostic{Code: testErrA, Pos: Pos{File: "runners"},
		Message: "directory is empty"})
	c.Add(Diagnostic{Code: testErrB, Message: "the factory has no foreman"})
	c.Add(Diagnostic{Code: testErrA, Pos: Pos{File: "workers/x/worker.md", Line: 1, Column: 1},
		Message: "expected one of:\n- model\n- harness",
		Hint:    "set either model or harness,\nnot both"})
	return c.Sorted()
}

func TestWriteTextGolden(t *testing.T) {
	var b bytes.Buffer
	if err := WriteText(&b, renderFixture()); err != nil {
		t.Fatal(err)
	}
	golden.Assert(t, "testdata/text.golden", b.Bytes())
}

func TestWriteJSONGolden(t *testing.T) {
	var b bytes.Buffer
	if err := WriteJSON(&b, renderFixture()); err != nil {
		t.Fatal(err)
	}
	golden.Assert(t, "testdata/json.golden", b.Bytes())
}

func TestWriteEmpty(t *testing.T) {
	for _, ds := range [][]Diagnostic{nil, {}} {
		var text, js bytes.Buffer
		if err := WriteText(&text, ds); err != nil || text.Len() != 0 {
			t.Errorf("WriteText(%v) = %q, %v; want nothing", ds, text.String(), err)
		}
		if err := WriteJSON(&js, ds); err != nil {
			t.Fatal(err)
		}
		if want := "{\n  \"diagnostics\": []\n}\n"; js.String() != want {
			t.Errorf("WriteJSON(%v) = %q, want %q", ds, js.String(), want)
		}
	}
}

func TestWriteJSONRejectsInvalidSeverity(t *testing.T) {
	var b bytes.Buffer
	if err := WriteJSON(&b, []Diagnostic{{Code: testErrA, Message: "m"}}); err == nil {
		t.Error("expected an error for a diagnostic with no severity")
	}
}
