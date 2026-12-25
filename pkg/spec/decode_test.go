package spec

import (
	"math"
	"strings"
	"testing"

	"go.yaml.in/yaml/v3"

	"github.com/ringmaster217/fctl/pkg/diag"
)

// parsed parses text as the file for entry e.
func parsed(t *testing.T, e Entry, text string) *Document {
	t.Helper()
	var c diag.Collector
	var (
		doc *Document
		ok  bool
	)
	switch e.Kind {
	case KindWorker, KindAutomation, KindScorer:
		doc, ok = ParseMarkdown(e, []byte(text), &c)
	default:
		doc, ok = ParseYAML(e, []byte(text), &c)
	}
	if !ok {
		t.Fatalf("parse %s: %v", e.Path, c.Sorted())
	}
	return doc
}

func workerEntry(name string) Entry {
	return Entry{Kind: KindWorker, Name: name, Path: "workers/" + name + "/worker.md"}
}

func invOf(es ...Entry) *Inventory { return &Inventory{Root: "/r", Entries: es} }

func TestAssembleRejectsBadInput(t *testing.T) {
	w := workerEntry("a")
	wdoc := parsed(t, w, "---\n---\n")
	skill := Entry{Kind: KindSkill, Name: "s", Path: "skills/s/SKILL.md"}
	sdoc := parsed(t, Entry{Kind: KindRunner, Name: "s", Path: skill.Path}, "")
	sdoc.Kind = KindSkill
	badKind := *wdoc
	badKind.Kind = KindRunner

	tests := []struct {
		name string
		inv  *Inventory
		docs []*Document
		want string
	}{
		{"not in inventory", invOf(), []*Document{wdoc}, "not in the inventory"},
		{"wrong kind", invOf(w), []*Document{&badKind}, "inventory has it as"},
		{"twice", invOf(w), []*Document{wdoc, wdoc}, "twice"},
		{"no schema", invOf(skill), []*Document{sdoc}, "no schema"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := Assemble(tt.inv, tt.docs)
			if err == nil || !strings.Contains(err.Error(), tt.want) || !strings.Contains(err.Error(), "/") {
				t.Fatalf("err = %v, want mention of %q and a path", err, tt.want)
			}
		})
	}
}

func TestAssembleReportsDecoderBugs(t *testing.T) {
	// These documents are not schema-valid, which is how a decoder bug looks.
	r := Entry{Kind: KindRunner, Name: "x", Path: "runners/x.yaml"}
	rdoc := parsed(t, r, "bogus: 1\nplatform: {linux: {dockerImage: x}}\n")
	_, err := Assemble(invOf(r), []*Document{rdoc})
	if err == nil || !strings.Contains(err.Error(), "runners/x.yaml") || !strings.Contains(err.Error(), "/bogus") {
		t.Errorf("runner err = %v", err)
	}

	w := workerEntry("a")
	wdoc := parsed(t, w, "---\ndescription: [a]\n---\n")
	_, err = Assemble(invOf(w), []*Document{wdoc})
	if err == nil || !strings.Contains(err.Error(), "/description") {
		t.Errorf("worker err = %v", err)
	}
}

func scalar(t *testing.T, text string) *yaml.Node {
	t.Helper()
	var n yaml.Node
	if err := yaml.Unmarshal([]byte(text), &n); err != nil {
		t.Fatal(err)
	}
	return n.Content[0]
}

func TestDecodeNumbers(t *testing.T) {
	ints := map[string]int64{
		"4.0":                   4,
		"0x10":                  16,
		"1_000":                 1000,
		"99999999999999999999":  math.MaxInt64,
		"-99999999999999999999": math.MinInt64,
	}
	for text, want := range ints {
		d := &decoder{file: "f"}
		if got := decInt(d, scalar(t, text), "/x"); got != want || d.err != nil {
			t.Errorf("decInt(%s) = %d, %v; want %d", text, got, d.err, want)
		}
	}
	d := &decoder{file: "f"}
	decInt(d, scalar(t, "1.5"), "/x")
	if d.err == nil {
		t.Error("decInt(1.5) did not fail")
	}
	d = &decoder{file: "f"}
	if got := decFloat(d, scalar(t, "1e-400"), "/x"); got != 0 || d.err != nil {
		t.Errorf("decFloat(1e-400) = %v, %v", got, d.err)
	}
}

func TestNullSpellings(t *testing.T) {
	tests := []struct {
		text  string
		state FieldState
		value string
	}{
		{"runner: null", FieldNull, ""},
		{"runner: ~", FieldNull, ""},
		{"runner:", FieldNull, ""},
		{`runner: "null"`, FieldSet, "null"},
		{"description: 2024-01-01", FieldSet, "2024-01-01"},
	}
	for _, tt := range tests {
		w := workerEntry("a")
		doc := parsed(t, w, "---\n"+tt.text+"\n---\n")
		f, err := Assemble(invOf(w), []*Document{doc})
		if err != nil {
			t.Fatalf("%s: %v", tt.text, err)
		}
		got, _ := f.Worker("a")
		fld := got.Runner
		if strings.HasPrefix(tt.text, "description") {
			fld = got.Description
		}
		if fld.State() != tt.state || fld.Value() != tt.value {
			t.Errorf("%s: state %v value %q", tt.text, fld.State(), fld.Value())
		}
	}
}

func TestAssembleNothing(t *testing.T) {
	inv := invOf(
		Entry{Kind: KindFactory, Path: "factory.yaml"},
		workerEntry("a"),
		Entry{Kind: KindSkill, Name: "s", Path: "skills/s/SKILL.md"},
	)
	f, err := Assemble(inv, nil)
	if err != nil {
		t.Fatal(err)
	}
	if f.Manifest() != nil {
		t.Error("Manifest is not nil")
	}
	if _, ok := f.Blueprint(); ok {
		t.Error("Blueprint reported present")
	}
	if got := f.Missing(); len(got) != 2 || got[0].Path != "factory.yaml" || got[1].Path != workerEntry("a").Path {
		t.Errorf("Missing = %v", got)
	}
	if f.Complete(KindWorker) || !f.Complete(KindRunner) {
		t.Error("Complete is wrong")
	}
	if !f.Exists(KindWorker, "a") || f.Exists(KindWorker, "b") {
		t.Error("Exists is wrong")
	}
	if p := f.Pos("workers/a/worker.md", "/x"); p.File == "" || p.Line != 0 {
		t.Errorf("Pos of undecoded file = %v", p)
	}
}
