package spec_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/ringmaster217/fctl/pkg/diag"
	"github.com/ringmaster217/fctl/pkg/spec"
	"github.com/ringmaster217/fctl/pkg/validate"
)

const (
	validDir   = "../../testdata/factories/valid"
	specExDir  = "../../testdata/factories/spec-examples"
	invalidDir = "../../testdata/factories/invalid"
	decodeDir  = "testdata/decode"
)

// pipeline runs discover, parse and schema validation on dir, returning the
// diagnostics instead of failing on them.
func pipeline(t *testing.T, dir string) (*spec.Inventory, []*spec.Document, []*spec.Document, []diag.Diagnostic) {
	t.Helper()
	var c diag.Collector
	inv, err := spec.Discover(dir, &c)
	if err != nil {
		t.Fatal(err)
	}
	docs, err := spec.ParseAll(inv, &c)
	if err != nil {
		t.Fatal(err)
	}
	passed, err := validate.Schemas(docs, &c)
	if err != nil {
		t.Fatal(err)
	}
	return inv, docs, passed, c.Sorted()
}

// load runs the pipeline on a tree that must be schema-valid and assembles it.
func load(t *testing.T, dir string) (*spec.Factory, []*spec.Document) {
	t.Helper()
	inv, docs, passed, ds := pipeline(t, dir)
	if len(ds) > 0 || len(passed) != len(docs) {
		t.Fatalf("%s is not schema-valid: %v", dir, ds)
	}
	f, err := spec.Assemble(inv, passed)
	if err != nil {
		t.Fatal(err)
	}
	return f, docs
}

func corpusDirs(t *testing.T) []string {
	t.Helper()
	var dirs []string
	for _, root := range []string{validDir, specExDir, decodeDir} {
		ents, err := os.ReadDir(root)
		if err != nil {
			t.Fatal(err)
		}
		for _, e := range ents {
			if e.IsDir() {
				dirs = append(dirs, filepath.Join(root, e.Name()))
			}
		}
	}
	return dirs
}

// resources maps every decoded file path to its resource.
func resources(f *spec.Factory) map[string]reflect.Value {
	out := map[string]reflect.Value{}
	if m := f.Manifest(); m != nil {
		out[m.Path] = reflect.ValueOf(m)
	}
	for _, w := range f.Workers() {
		out[w.Path] = reflect.ValueOf(w)
	}
	for _, a := range f.Automations() {
		out[a.Path] = reflect.ValueOf(a)
	}
	for _, r := range f.Runners() {
		out[r.Path] = reflect.ValueOf(r)
	}
	for _, w := range f.Webhooks() {
		out[w.Path] = reflect.ValueOf(w)
	}
	for _, s := range f.Scorers() {
		out[s.Path] = reflect.ValueOf(s)
	}
	for _, s := range f.Suites() {
		out[s.Path] = reflect.ValueOf(s)
		for _, task := range f.Tasks(s.Slug) {
			out[task.Path] = reflect.ValueOf(task)
		}
	}
	return out
}

func pretty(v any) string {
	b, _ := json.MarshalIndent(v, "", "  ")
	return string(b)
}

func TestAssembleRoundTrip(t *testing.T) {
	for _, dir := range corpusDirs(t) {
		t.Run(filepath.Base(dir), func(t *testing.T) {
			f, docs := load(t, dir)
			res := resources(f)
			if len(res) != len(docs) {
				t.Fatalf("decoded %d resources from %d documents", len(res), len(docs))
			}
			enc := &encoder{}
			for _, doc := range docs {
				v, ok := res[doc.Path]
				if !ok {
					t.Errorf("%s was not decoded", doc.Path)
					continue
				}
				got, _ := enc.encode(v, "", false)
				if !reflect.DeepEqual(normalize(got), normalize(doc.Value)) {
					t.Errorf("%s does not round-trip\ngot:\n%s\nwant:\n%s", doc.Path, pretty(got), pretty(doc.Value))
				}
			}
		})
	}
}

func TestAssemblePositions(t *testing.T) {
	for _, dir := range corpusDirs(t) {
		t.Run(filepath.Base(dir), func(t *testing.T) {
			f, docs := load(t, dir)
			res := resources(f)
			for _, doc := range docs {
				enc := &encoder{
					onField: func(fl spec.AnyField, ptr string, viaKey bool) {
						if want := doc.Pos(ptr); fl.Pos() != want {
							t.Errorf("%s %s: Pos = %+v, want %+v", doc.Path, ptr, fl.Pos(), want)
						}
						want := fl.Pos()
						if viaKey {
							want = doc.KeyPos(ptr)
						}
						if fl.KeyPos() != want {
							t.Errorf("%s %s: KeyPos = %+v, want %+v", doc.Path, ptr, fl.KeyPos(), want)
						}
					},
					onPos: func(p diag.Pos, ptr string) {
						if want := doc.Pos(ptr); p != want {
							t.Errorf("%s %s: object Pos = %+v, want %+v", doc.Path, ptr, p, want)
						}
					},
					onKey: func(p diag.Pos, ptr string) {
						if want := doc.KeyPos(ptr); p != want {
							t.Errorf("%s %s: entry KeyPos = %+v, want %+v", doc.Path, ptr, p, want)
						}
					},
				}
				enc.encode(res[doc.Path], "", false)
			}
		})
	}
}

func TestAssembleInvalidCorpus(t *testing.T) {
	ents, err := os.ReadDir(invalidDir)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range ents {
		if !e.IsDir() {
			continue
		}
		t.Run(e.Name(), func(t *testing.T) {
			inv, _, passed, _ := pipeline(t, filepath.Join(invalidDir, e.Name()))
			f, err := spec.Assemble(inv, passed)
			if err != nil {
				t.Fatalf("Assemble: %v", err)
			}
			decoded := map[string]bool{}
			for _, d := range passed {
				decoded[d.Path] = true
			}
			var want, got []string
			for _, en := range inv.Entries {
				if _, ok := en.Kind.SchemaKind(); ok && !decoded[en.Path] {
					want = append(want, en.Path)
				}
			}
			for _, en := range f.Missing() {
				got = append(got, en.Path)
			}
			if !slices.Equal(got, want) {
				t.Errorf("Missing = %v, want %v", got, want)
			}
		})
	}
}

// collectKeys adds every map key under v to keys.
func collectKeys(v any, keys map[string]bool) {
	switch x := v.(type) {
	case map[string]any:
		for k, val := range x {
			keys[k] = true
			collectKeys(val, keys)
		}
	case []any:
		for _, val := range x {
			collectKeys(val, keys)
		}
	}
}

// collectProperties adds the name of every schema property under v.
func collectProperties(v any, names map[string]bool) {
	switch x := v.(type) {
	case map[string]any:
		for k, val := range x {
			if m, ok := val.(map[string]any); ok && k == "properties" {
				for name := range m {
					names[name] = true
				}
			}
			collectProperties(val, names)
		}
	case []any:
		for _, val := range x {
			collectProperties(val, names)
		}
	}
}

// TestDecodeFixturesCoverSchemaProperties keeps the decoder's key strings
// honest: every property the schemas define must be written by some fixture,
// and the round trip shows each one decoded.
func TestDecodeFixturesCoverSchemaProperties(t *testing.T) {
	files, err := filepath.Glob("schemas/0.2.0/*.schema.json")
	if err != nil || len(files) == 0 {
		t.Fatalf("no schemas found: %v", err)
	}
	props := map[string]bool{}
	for _, file := range files {
		data, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		var raw any
		if err := json.Unmarshal(data, &raw); err != nil {
			t.Fatal(err)
		}
		collectProperties(raw, props)
	}
	used := map[string]bool{}
	for _, dir := range corpusDirs(t) {
		_, docs := load(t, dir)
		for _, doc := range docs {
			collectKeys(doc.Value, used)
		}
	}
	var missing []string
	for name := range props {
		if !used[name] {
			missing = append(missing, name)
		}
	}
	slices.Sort(missing)
	if len(missing) > 0 {
		t.Errorf("no fixture writes these schema properties: %s", strings.Join(missing, ", "))
	}
}

func TestExtensionKeysComplete(t *testing.T) {
	for _, dir := range corpusDirs(t) {
		t.Run(filepath.Base(dir), func(t *testing.T) {
			f, _ := load(t, dir)
			want := map[string]bool{}
			for path, v := range resources(f) {
				enc := &encoder{onExt: func(obj string, ext spec.Extensions) {
					for _, e := range ext {
						want[path+" "+e.KeyPos.Pointer] = true
						if e.KeyPos.Pointer != obj+"/"+escape(e.Key) {
							t.Errorf("%s: %s is not under %q", path, e.KeyPos.Pointer, obj)
						}
					}
				}}
				enc.encode(v, "", false)
			}
			got := map[string]bool{}
			uses := f.ExtensionKeys()
			for i, u := range uses {
				got[u.File+" "+u.KeyPos.Pointer] = true
				i2 := strings.LastIndex(u.KeyPos.Pointer, "/")
				if u.Object != u.KeyPos.Pointer[:i2] {
					t.Errorf("%s: Object %q is not the parent of %q", u.File, u.Object, u.KeyPos.Pointer)
				}
				if i > 0 {
					p := uses[i-1]
					if p.File > u.File || (p.File == u.File && (p.KeyPos.Line > u.KeyPos.Line ||
						(p.KeyPos.Line == u.KeyPos.Line && p.KeyPos.Column > u.KeyPos.Column))) {
						t.Errorf("ExtensionKeys not sorted at %d", i)
					}
				}
			}
			if len(got) != len(uses) || !reflect.DeepEqual(got, want) {
				t.Errorf("ExtensionKeys = %v, want %v", got, want)
			}
		})
	}
}

func TestFactoryDocument(t *testing.T) {
	f, _ := load(t, filepath.Join(validDir, "x-fctl"))
	if d, ok := f.Document("factory.yaml"); !ok || d.Path != "factory.yaml" {
		t.Errorf("Document(factory.yaml) = %v, %v", d, ok)
	}
	if _, ok := f.Document("nope.yaml"); ok {
		t.Error("Document(nope.yaml) reported true")
	}
}
