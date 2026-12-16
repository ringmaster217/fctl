package spec

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"github.com/ringmaster217/fctl/internal/golden"
	"github.com/ringmaster217/fctl/pkg/diag"
)

func parseYAMLString(t *testing.T, src string) (*Document, bool, []diag.Diagnostic) {
	t.Helper()
	var c diag.Collector
	doc, ok := ParseYAML(Entry{Kind: KindFactory, Path: "factory.yaml"}, []byte(src), &c)
	return doc, ok, c.Sorted()
}

func parseMDString(t *testing.T, src string) (*Document, bool, []diag.Diagnostic) {
	t.Helper()
	var c diag.Collector
	doc, ok := ParseMarkdown(Entry{Kind: KindWorker, Name: "w", Path: "workers/w/worker.md"}, []byte(src), &c)
	return doc, ok, c.Sorted()
}

// wantDiag checks that ds is exactly one diagnostic with the given code, line
// and a message containing msg.
func wantDiag(t *testing.T, ds []diag.Diagnostic, code diag.Code, line int, msg string) {
	t.Helper()
	if len(ds) != 1 {
		t.Fatalf("want one %s diagnostic, got %d:\n%s", code, len(ds), renderDiags(t, ds))
	}
	d := ds[0]
	if d.Code != code || d.Line != line || !strings.Contains(d.Message, msg) {
		t.Errorf("got %s at line %d: %q\nwant %s at line %d containing %q", d.Code, d.Line, d.Message, code, line, msg)
	}
}

func TestParseYAMLRejections(t *testing.T) {
	tests := []struct {
		name string
		src  string
		code diag.Code
		line int
		msg  string
	}{
		{"scalar root", "just text\n", diag.ParseNotMapping, 1, "a single value"},
		{"list root", "- a\n- b\n", diag.ParseNotMapping, 1, "a list"},
		{"null root", "null\n", diag.ParseNotMapping, 1, "null"},
		{"tilde root", "~\n", diag.ParseNotMapping, 1, "null"},
		{"second document", "a: 1\n---\nb: 2\n", diag.ParseMultipleDocuments, 3, "more than one"},
		{"trailing separator", "a: 1\n---\n", diag.ParseMultipleDocuments, 3, "more than one"},
		{"syntax error", "a: 1\nb: [\n", diag.ParseYAMLSyntax, 2, "invalid YAML"},
		{"bad indent", "a:\n  b: 1\n c: 2\n", diag.ParseYAMLSyntax, 2, "invalid YAML"},
		{"duplicate root key", "a: 1\nb: 2\na: 3\n", diag.ParseDuplicateKey, 3, `key "a" already defined at line 1`},
		{"duplicate nested key", "x:\n  y: 1\n  y: 2\n", diag.ParseDuplicateKey, 3, `key "y" already defined at line 2`},
		{"duplicate key in list item", "x:\n  - k: 1\n    k: 2\n", diag.ParseDuplicateKey, 3, `key "k"`},
		{"duplicate quoted and plain", "a: 1\n\"a\": 2\n", diag.ParseDuplicateKey, 2, `key "a"`},
		{"anchor", "a: &x 1\n", diag.ParseUnsupportedYAML, 1, "anchors"},
		{"alias", "a: &x 1\nb: *x\n", diag.ParseUnsupportedYAML, 1, "anchors"},
		{"merge key", "a: {x: 1}\nb:\n  <<: {y: 2}\n", diag.ParseUnsupportedYAML, 3, "merge keys"},
		{"custom tag", "a: !custom 1\n", diag.ParseUnsupportedYAML, 1, "!custom"},
		{"binary tag", "a: !!binary aGk=\n", diag.ParseUnsupportedYAML, 1, "!!binary"},
		{"complex key", "? [a, b]\n: 1\n", diag.ParseUnsupportedYAML, 1, "plain strings"},
		{"infinity", "a: .inf\n", diag.ParseUnsupportedYAML, 1, "no JSON form"},
		{"nan", "a: .nan\n", diag.ParseUnsupportedYAML, 1, "no JSON form"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, ok, ds := parseYAMLString(t, tt.src)
			if ok {
				t.Error("want parse to fail")
			}
			if tt.name == "alias" {
				// The anchor is reported first; the alias line is a second problem.
				if len(ds) != 2 || ds[1].Line != 2 || !strings.Contains(ds[1].Message, "aliases") {
					t.Fatalf("want anchor and alias diagnostics, got:\n%s", renderDiags(t, ds))
				}
				ds = ds[:1]
			}
			wantDiag(t, ds, tt.code, tt.line, tt.msg)
		})
	}
}

func TestParseYAMLEmptyIsEmptyMapping(t *testing.T) {
	for _, src := range []string{"", "\n", "# only a comment\n", "---\n", "   \n\n"} {
		doc, ok, ds := parseYAMLString(t, src)
		if !ok || len(ds) != 0 {
			t.Errorf("%q: ok=%v, diagnostics:\n%s", src, ok, renderDiags(t, ds))
			continue
		}
		if len(doc.Value) != 0 || doc.Root == nil {
			t.Errorf("%q: Value=%v Root=%v", src, doc.Value, doc.Root)
		}
	}
}

func TestParseYAMLNullVersusAbsent(t *testing.T) {
	src := "a: null\nb: ~\nc:\nd: \"\"\n"
	doc, ok, ds := parseYAMLString(t, src)
	if !ok {
		t.Fatalf("parse failed:\n%s", renderDiags(t, ds))
	}
	for _, k := range []string{"a", "b", "c"} {
		v, present := doc.Value[k]
		if !present || v != nil {
			t.Errorf("%s: present=%v value=%#v, want present and nil", k, present, v)
		}
	}
	if v, present := doc.Value["d"]; !present || v != "" {
		t.Errorf("d: present=%v value=%#v, want empty string", present, v)
	}
	if _, present := doc.Value["missing"]; present {
		t.Error("missing key is present")
	}
}

func TestParseYAMLScalarFidelity(t *testing.T) {
	src := `
version: 0.2.0
quotedVersion: "0.2.0"
quotedNumber: "0.2"
number: 0.2
whole: 5
neg: -3
hex: 0x1F
exp: 1e3
big: 123456789012345678901234567890
date: 2026-12-15
yesValue: yes
offValue: off
t: true
f: False
str: !!str 12
empty: ""
`
	doc, ok, ds := parseYAMLString(t, src)
	if !ok {
		t.Fatalf("parse failed:\n%s", renderDiags(t, ds))
	}
	want := map[string]any{
		"version":       "0.2.0",
		"quotedVersion": "0.2.0",
		"quotedNumber":  "0.2",
		"number":        json.Number("0.2"),
		"whole":         json.Number("5"),
		"neg":           json.Number("-3"),
		"hex":           json.Number("31"),
		"exp":           json.Number("1e3"),
		"big":           json.Number("123456789012345678901234567890"),
		"date":          "2026-12-15",
		"yesValue":      "yes",
		"offValue":      "off",
		"t":             true,
		"f":             false,
		"str":           "12",
		"empty":         "",
	}
	for k, w := range want {
		if g := doc.Value[k]; !reflect.DeepEqual(g, w) {
			t.Errorf("%s = %#v (%T), want %#v (%T)", k, g, g, w, w)
		}
	}
}

func TestParseYAMLNestedValues(t *testing.T) {
	src := "repositories:\n  - owner: acme\n    name: app\n  - owner: acme\n    name: web\nflow: {a: [1, 2], b: x}\n"
	doc, ok, ds := parseYAMLString(t, src)
	if !ok {
		t.Fatalf("parse failed:\n%s", renderDiags(t, ds))
	}
	want := map[string]any{
		"repositories": []any{
			map[string]any{"owner": "acme", "name": "app"},
			map[string]any{"owner": "acme", "name": "web"},
		},
		"flow": map[string]any{"a": []any{json.Number("1"), json.Number("2")}, "b": "x"},
	}
	if !reflect.DeepEqual(doc.Value, want) {
		t.Errorf("Value = %#v\nwant   %#v", doc.Value, want)
	}
}

func TestParseYAMLPositions(t *testing.T) {
	src := `schemaVersion: "0.2.0"
name: demo
repositories:
  - owner: acme
    name: app
  - owner: acme
    name: web
workerDefaults:
  harness:
    model: m
"a/b~c": 1
`
	doc, ok, ds := parseYAMLString(t, src)
	if !ok {
		t.Fatalf("parse failed:\n%s", renderDiags(t, ds))
	}
	tests := []struct {
		ptr      string
		wantKey  bool
		wantLine int
		wantCol  int
	}{
		{"", false, 1, 1},
		{"/schemaVersion", false, 1, 16},
		{"/schemaVersion", true, 1, 1},
		{"/name", false, 2, 7},
		{"/repositories", false, 4, 3},
		{"/repositories", true, 3, 1},
		{"/repositories/0", false, 4, 5},
		{"/repositories/1/name", false, 7, 11},
		{"/repositories/1/name", true, 7, 5},
		{"/workerDefaults/harness/model", false, 10, 12},
		{"/a~1b~0c", false, 11, 10},
		{"/a~1b~0c", true, 11, 1},
		// A list item has no key, so KeyPos gives the value.
		{"/repositories/1", true, 6, 5},
		// Missing pointers fall back to the nearest ancestor that exists.
		{"/workerDefaults/harness/reasoningLevel", false, 10, 5},
		{"/workerDefaults/runner", true, 9, 3},
		{"/nope/deeper", false, 1, 1},
		{"/repositories/9/name", false, 4, 3},
	}
	for _, tt := range tests {
		get := doc.Pos
		if tt.wantKey {
			get = doc.KeyPos
		}
		got := get(tt.ptr)
		if got.File != "factory.yaml" || got.Pointer != tt.ptr || got.Line != tt.wantLine || got.Column != tt.wantCol {
			t.Errorf("key=%v %q = %+v, want line %d col %d", tt.wantKey, tt.ptr, got, tt.wantLine, tt.wantCol)
		}
	}
}

func TestParseMarkdownFenceErrors(t *testing.T) {
	tests := []struct {
		name string
		src  string
		code diag.Code
	}{
		{"empty file", "", diag.ParseFrontmatterMissing},
		{"no frontmatter", "You build things.\n", diag.ParseFrontmatterMissing},
		{"leading blank line", "\n---\nworkerRole: custom\n---\nbody\n", diag.ParseFrontmatterMissing},
		{"four dashes", "----\nworkerRole: custom\n----\nbody\n", diag.ParseFrontmatterMissing},
		{"leading space", " ---\nworkerRole: custom\n---\n", diag.ParseFrontmatterMissing},
		{"unclosed", "---\nworkerRole: custom\nYou build things.\n", diag.ParseFrontmatterUnclosed},
		{"only opening fence", "---\n", diag.ParseFrontmatterUnclosed},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, ok, ds := parseMDString(t, tt.src)
			if ok {
				t.Error("want parse to fail")
			}
			wantDiag(t, ds, tt.code, 1, "")
		})
	}
}

func TestParseMarkdownFrontmatterAndBody(t *testing.T) {
	tests := []struct {
		name     string
		src      string
		wantVal  map[string]any
		wantBody string
		bodyLine int
	}{
		{"typical", "---\nworkerRole: foreman\n---\nYou coordinate.\n", map[string]any{"workerRole": "foreman"}, "You coordinate.\n", 4},
		{"empty frontmatter", "---\n---\nBody\n", map[string]any{}, "Body\n", 3},
		{"comment-only frontmatter", "---\n# nothing\n---\nBody\n", map[string]any{}, "Body\n", 4},
		{"no body, trailing newline", "---\na: 1\n---\n", map[string]any{"a": json.Number("1")}, "", 4},
		{"no body, no newline", "---\na: 1\n---", map[string]any{"a": json.Number("1")}, "", 4},
		{"fence with trailing space", "---  \na: 1\n--- \nBody", map[string]any{"a": json.Number("1")}, "Body", 4},
		{"body keeps fences and blank lines", "---\na: 1\n---\n\n---\nnot yaml\n---\n", map[string]any{"a": json.Number("1")}, "\n---\nnot yaml\n---\n", 4},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			doc, ok, ds := parseMDString(t, tt.src)
			if !ok {
				t.Fatalf("parse failed:\n%s", renderDiags(t, ds))
			}
			if !reflect.DeepEqual(doc.Value, tt.wantVal) {
				t.Errorf("Value = %#v, want %#v", doc.Value, tt.wantVal)
			}
			if doc.Body != tt.wantBody || doc.BodyLine != tt.bodyLine {
				t.Errorf("Body = %q at line %d, want %q at line %d", doc.Body, doc.BodyLine, tt.wantBody, tt.bodyLine)
			}
		})
	}
}

func TestParseMarkdownPositionsPointIntoFile(t *testing.T) {
	src := "---\nworkerRole: custom\nharness:\n  model: m\n---\nBody\n"
	doc, ok, ds := parseMDString(t, src)
	if !ok {
		t.Fatalf("parse failed:\n%s", renderDiags(t, ds))
	}
	if got := doc.Pos("/workerRole"); got.Line != 2 || got.Column != 13 {
		t.Errorf("/workerRole = %+v, want line 2 col 13", got)
	}
	if got := doc.KeyPos("/harness/model"); got.Line != 4 || got.Column != 3 {
		t.Errorf("key /harness/model = %+v, want line 4 col 3", got)
	}
	if got := doc.Root.Content[0]; got.Value != "workerRole" || got.Line != 2 {
		t.Errorf("first key node = %q at line %d, want workerRole at line 2", got.Value, got.Line)
	}
}

func TestParseMarkdownErrorLinesIncludeOffset(t *testing.T) {
	tests := []struct {
		name string
		src  string
		code diag.Code
		line int
	}{
		{"duplicate key", "---\na: 1\nb: 2\na: 3\n---\n", diag.ParseDuplicateKey, 4},
		{"syntax error", "---\na: 1\nb: [\n---\nBody\n", diag.ParseYAMLSyntax, 3},
		{"list root", "---\n- a\n---\n", diag.ParseNotMapping, 2},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, ok, ds := parseMDString(t, tt.src)
			if ok {
				t.Error("want parse to fail")
			}
			wantDiag(t, ds, tt.code, tt.line, "")
		})
	}
}

func TestParseLineEndingsAreEquivalent(t *testing.T) {
	lf := "---\nworkerRole: custom\nharness:\n  model: m\n---\nline one\nline two\n"
	variants := map[string]string{
		"crlf": strings.ReplaceAll(lf, "\n", "\r\n"),
		"cr":   strings.ReplaceAll(lf, "\n", "\r"),
		"bom":  "\uFEFF" + lf,
	}
	base, ok, ds := parseMDString(t, lf)
	if !ok {
		t.Fatalf("parse failed:\n%s", renderDiags(t, ds))
	}
	for name, src := range variants {
		t.Run(name, func(t *testing.T) {
			doc, ok, ds := parseMDString(t, src)
			if !ok {
				t.Fatalf("parse failed:\n%s", renderDiags(t, ds))
			}
			if !reflect.DeepEqual(doc.Value, base.Value) || doc.Body != base.Body || doc.BodyLine != base.BodyLine {
				t.Errorf("differs from LF parse: value=%v body=%q line=%d", doc.Value, doc.Body, doc.BodyLine)
			}
			for _, ptr := range []string{"", "/workerRole", "/harness", "/harness/model"} {
				if got, want := doc.Pos(ptr), base.Pos(ptr); got != want {
					t.Errorf("Pos(%q) = %+v, want %+v", ptr, got, want)
				}
			}
		})
	}
}

func TestParseYAMLCRLF(t *testing.T) {
	doc, ok, ds := parseYAMLString(t, "a: 1\r\nb:\r\n  c: 2\r\n")
	if !ok {
		t.Fatalf("parse failed:\n%s", renderDiags(t, ds))
	}
	if got := doc.Pos("/b/c"); got.Line != 3 || got.Column != 6 {
		t.Errorf("/b/c = %+v, want line 3 col 6", got)
	}
}

func TestParseReportsEveryProblem(t *testing.T) {
	_, ok, ds := parseYAMLString(t, "a: &x 1\nb: !custom 2\nc: 1\nc: 2\n")
	if ok {
		t.Error("want parse to fail")
	}
	if len(ds) != 3 {
		t.Fatalf("want 3 diagnostics, got:\n%s", renderDiags(t, ds))
	}
}

func TestParseAllCorpus(t *testing.T) {
	var c diag.Collector
	inv, err := Discover(corpus+"/valid/tree-all-kinds", &c)
	if err != nil {
		t.Fatal(err)
	}
	docs, err := ParseAll(inv, &c)
	if err != nil {
		t.Fatal(err)
	}
	if ds := c.Sorted(); len(ds) != 0 {
		t.Fatalf("want no diagnostics, got:\n%s", renderDiags(t, ds))
	}
	// Everything with a schema: factory, 2 workers, automation, runner,
	// webhook, scorer, suite and 2 tasks.
	if len(docs) != 10 {
		t.Errorf("parsed %d documents, want 10", len(docs))
	}
	for _, d := range docs {
		switch d.Kind {
		case KindWorker, KindAutomation, KindScorer:
			if d.BodyLine == 0 || d.Body == "" {
				t.Errorf("%s: missing body", d.Path)
			}
		default:
			if d.BodyLine != 0 {
				t.Errorf("%s: YAML file has a body", d.Path)
			}
		}
	}
}

func TestParseAllSkipsFailedFiles(t *testing.T) {
	root := t.TempDir()
	write(t, root, map[string]string{
		"factory.yaml":                "name: x\n",
		"runners/ok.yaml":             "platform: {}\n",
		"runners/bad.yaml":            "- not a mapping\n",
		"workers/foreman/worker.md":   "no frontmatter\n",
		"webhooks/dup.yaml":           "a: 1\na: 2\n",
		"skills/lint/SKILL.md":        "Not parsed: skills have no schema.\n",
		"stages/triage.md":            "Not parsed either.\n",
		"workers/helper/worker.md":    "---\nworkerRole: custom\n---\nHi\n",
		"automations/night/README.md": "ignored\n",
	})
	var c diag.Collector
	inv, err := Discover(root, &c)
	if err != nil {
		t.Fatal(err)
	}
	docs, err := ParseAll(inv, &c)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, d := range docs {
		got = append(got, d.Path)
	}
	want := []string{"factory.yaml", "runners/ok.yaml", "workers/helper/worker.md"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("parsed %v, want %v", got, want)
	}
	codes := map[diag.Code]int{}
	for _, d := range c.Sorted() {
		codes[d.Code]++
	}
	for _, code := range []diag.Code{diag.ParseNotMapping, diag.ParseFrontmatterMissing, diag.ParseDuplicateKey} {
		if codes[code] != 1 {
			t.Errorf("%s reported %d times, want 1", code, codes[code])
		}
	}
}

func TestParseValidCorpus(t *testing.T) {
	for _, name := range subdirs(t, corpus+"/valid") {
		t.Run(name, func(t *testing.T) {
			var c diag.Collector
			inv, err := Discover(corpus+"/valid/"+name, &c)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := ParseAll(inv, &c); err != nil {
				t.Fatal(err)
			}
			if ds := c.Sorted(); len(ds) != 0 {
				t.Errorf("want no diagnostics, got:\n%s", renderDiags(t, ds))
			}
		})
	}
}

func TestParseInvalidCorpus(t *testing.T) {
	n := 0
	for _, name := range subdirs(t, corpus+"/invalid") {
		if !strings.HasPrefix(name, "parse.") {
			continue
		}
		n++
		t.Run(name, func(t *testing.T) {
			dir := corpus + "/invalid/" + name
			var c diag.Collector
			inv, err := Discover(dir, &c)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := ParseAll(inv, &c); err != nil {
				t.Fatal(err)
			}
			ds := c.Sorted()
			if len(ds) == 0 {
				t.Fatal("want diagnostics, got none")
			}
			for _, d := range ds {
				if string(d.Code) != name {
					t.Errorf("unexpected code %s: %s", d.Code, d.Message)
				}
			}
			golden.Assert(t, dir+"/expected.txt", renderDiags(t, ds))
		})
	}
	if n != 7 {
		t.Errorf("found %d parse.* fixtures, want 7", n)
	}
}
