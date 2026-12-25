package validate

import (
	"fmt"
	"strings"
	"testing"

	"github.com/ringmaster217/fctl/pkg/diag"
	"github.com/ringmaster217/fctl/pkg/spec"
)

const goodFactory = "schemaVersion: \"0.2.0\"\nname: fixture\nrepositories:\n  - owner: acme\n    name: app\nworkerDefaults:\n  harness:\n    type: claude-code\n    model: claude-sonnet-4-5\n"

func factoryWith(version string) string {
	return strings.Replace(goodFactory, "schemaVersion: \"0.2.0\"\n", version, 1)
}

func TestSchemaSet(t *testing.T) {
	tests := []struct {
		name     string
		text     string
		wantCode diag.Code // empty: a set is returned
		line     int
		col      int
		contains string
	}{
		{"supported", goodFactory, "", 0, 0, ""},
		{"bare version is a string", factoryWith("schemaVersion: 0.2.0\n"), "", 0, 0, ""},
		{"absent", factoryWith(""), diag.SchemaVersionMissing, 1, 1, `fctl supports "0.2.0"`},
		{"other version", factoryWith("schemaVersion: \"0.3.0\"\n"), diag.SchemaVersionUnsupported, 1, 16, `schemaVersion "0.3.0" is not supported`},
		{"number", factoryWith("schemaVersion: 0.2\n"), diag.SchemaVersionUnsupported, 1, 16, "not the number 0.2"},
		{"boolean", factoryWith("schemaVersion: true\n"), diag.SchemaVersionUnsupported, 1, 16, "not the boolean true"},
		{"null", factoryWith("schemaVersion:\n"), diag.SchemaVersionUnsupported, 1, 15, "not null"},
		{"empty string", factoryWith("schemaVersion: \"\"\n"), diag.SchemaVersionUnsupported, 1, 16, `schemaVersion "" is not supported`},
		{"list", factoryWith("schemaVersion: [\"0.2.0\"]\n"), diag.SchemaVersionUnsupported, 1, 16, "not a list"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			doc := parseText(t, spec.KindFactory, "factory.yaml", tt.text)
			var c diag.Collector
			set, err := SchemaSet(doc, &c)
			if err != nil {
				t.Fatal(err)
			}
			ds := c.Sorted()
			if tt.wantCode == "" {
				if set == nil || len(ds) != 0 {
					t.Fatalf("set=%v diagnostics:\n%s", set, renderDiags(t, ds))
				}
				return
			}
			if set != nil || len(ds) != 1 {
				t.Fatalf("set=%v, want nil and one diagnostic, got:\n%s", set, renderDiags(t, ds))
			}
			d := ds[0]
			if d.Code != tt.wantCode || d.Line != tt.line || d.Column != tt.col || !strings.Contains(d.Message, tt.contains) {
				t.Errorf("got %s %d:%d %q, want %s %d:%d containing %q", d.Code, d.Line, d.Column, d.Message, tt.wantCode, tt.line, tt.col, tt.contains)
			}
			if d.Hint == "" {
				t.Error("no hint")
			}
		})
	}
}

func TestSchemasStopsOnBadVersion(t *testing.T) {
	f := parseText(t, spec.KindFactory, "factory.yaml", factoryWith("schemaVersion: \"9.9.9\"\n"))
	w := parseText(t, spec.KindWorker, "workers/a/worker.md", "---\nbogus: 1\n---\nx\n")
	var c diag.Collector
	passed, err := Schemas([]*spec.Document{f, w}, &c)
	if err != nil {
		t.Fatal(err)
	}
	ds := c.Sorted()
	if passed != nil || len(ds) != 1 || ds[0].Code != diag.SchemaVersionUnsupported {
		t.Fatalf("passed=%v diagnostics:\n%s", passed, renderDiags(t, ds))
	}
}

func TestSchemasWithoutFactory(t *testing.T) {
	w := parseText(t, spec.KindWorker, "workers/a/worker.md", "---\nbogus: 1\n---\nx\n")
	var c diag.Collector
	passed, err := Schemas([]*spec.Document{w}, &c)
	if err != nil || passed != nil || len(c.Sorted()) != 0 {
		t.Fatalf("passed=%v err=%v diagnostics:\n%s", passed, err, renderDiags(t, c.Sorted()))
	}
}

func TestSchemasReturnsPassedInOrder(t *testing.T) {
	f := parseText(t, spec.KindFactory, "factory.yaml", goodFactory)
	bad := parseText(t, spec.KindWorker, "workers/a/worker.md", "---\nbogus: 1\n---\nx\n")
	r := parseText(t, spec.KindRunner, "runners/linux.yaml", "platform:\n  linux:\n    dockerImage: ubuntu:24.04\n")
	var c diag.Collector
	passed, err := Schemas([]*spec.Document{f, bad, r}, &c)
	if err != nil {
		t.Fatal(err)
	}
	if len(passed) != 2 || passed[0] != f || passed[1] != r {
		t.Fatalf("passed = %v, want factory then runner", passed)
	}
	if ds := c.Sorted(); len(ds) != 1 || ds[0].Code != diag.SchemaUnknownKey {
		t.Fatalf("diagnostics:\n%s", renderDiags(t, ds))
	}
}

func TestCheckDocumentNoSchema(t *testing.T) {
	doc := &spec.Document{Entry: spec.Entry{Kind: spec.KindSkill, Path: "skills/a/SKILL.md"}}
	var c diag.Collector
	if _, err := CheckDocument(mustSet(t), doc, &c); err == nil {
		t.Fatal("want an error for a kind without a schema")
	}
}

// TestCheckDocumentDeterministic guards against the library's random map order
// leaking into the output.
func TestCheckDocumentDeterministic(t *testing.T) {
	text := "---\n"
	for _, k := range []string{"alpha", "beta", "gamma", "delta", "epsilon"} {
		text += k + ": 1\n"
	}
	text += "runner: 5\nsecrets: nope\nspawnableBy: [a, a]\n---\nbody\n"
	set := mustSet(t)
	var first string
	for i := range 50 {
		doc := parseText(t, spec.KindWorker, "workers/a/worker.md", text)
		var c diag.Collector
		if ok, err := CheckDocument(set, doc, &c); ok || err != nil {
			t.Fatalf("ok=%v err=%v", ok, err)
		}
		got := string(renderDiags(t, c.Sorted()))
		if i == 0 {
			first = got
			if n := strings.Count(got, "error["); n != 8 {
				t.Fatalf("want 8 diagnostics, got %d:\n%s", n, got)
			}
			continue
		}
		if got != first {
			t.Fatalf("run %d differs:\n%s\n--- first ---\n%s", i, got, first)
		}
	}
}

// TestMessages pins wording for the cases the golden files do not reach.
func TestMessages(t *testing.T) {
	tests := []struct {
		name string
		kind spec.ResourceKind
		text string
		want []string // substrings of "code: message" lines, in order
	}{
		{
			"two missing keys and a typo", spec.KindFactory, "schemaVersion: \"0.2.0\"\nname: x\nrepositores: []\n",
			[]string{`missing required key "workerDefaults"`, `unknown key "repositores"`},
		},
		{
			"typo covers the missing key", spec.KindFactory, "schemaVersion: \"0.2.0\"\nname: x\nrepositories: []\nworkerDefault: {}\n",
			[]string{`unknown key "workerDefault"`},
		},
		{
			"odd key in path", spec.KindFactory, goodFactory + "mcpServers:\n  my server:\n    args: [x]\n",
			[]string{`mcpServers["my server"] needs exactly one of "command" or "url"`, `key "args" is not allowed in mcpServers["my server"]`},
		},
		{
			"x- keys are fine", spec.KindRunner, "x-note: hi\nplatform:\n  linux:\n    dockerImage: a\n", nil,
		},
	}
	set := mustSet(t)
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			doc := parseText(t, tt.kind, "doc", tt.text)
			var c diag.Collector
			ok, err := CheckDocument(set, doc, &c)
			if err != nil {
				t.Fatal(err)
			}
			var lines []string
			for _, d := range c.Sorted() {
				lines = append(lines, fmt.Sprintf("%s: %s", d.Code, d.Message))
			}
			if ok != (tt.want == nil) {
				t.Fatalf("ok=%v, diagnostics: %v", ok, lines)
			}
			if len(lines) != len(tt.want) {
				t.Fatalf("got %d diagnostics %v, want %d", len(lines), lines, len(tt.want))
			}
			for i, w := range tt.want {
				if !strings.Contains(lines[i], w) {
					t.Errorf("diagnostic %d = %q, want it to contain %q", i, lines[i], w)
				}
			}
		})
	}
}
