package schemas

import (
	"embed"
	"errors"
	"fmt"
	"io/fs"
	"sort"
	"strings"
	"sync"

	"github.com/santhosh-tekuri/jsonschema/v6"
)

//go:embed 0.2.0/*.schema.json
var files embed.FS

// baseURL is the synthetic location every schema file is registered under.
// The upstream schemas declare no $id and refer to each other with relative
// refs such as common.schema.json#/$defs/..., so they must share one base.
const baseURL = "https://fctl.local/schemas/"

// Kind names a resource type that has a schema of its own.
type Kind string

// The resource kinds that documents are validated against. The upstream
// common.schema.json holds shared definitions only and is not a Kind.
const (
	KindFactory        Kind = "factory"
	KindWorker         Kind = "worker"
	KindAutomation     Kind = "automation"
	KindRunner         Kind = "runner"
	KindWebhook        Kind = "webhook"
	KindScorer         Kind = "scorer"
	KindBenchmarkSuite Kind = "benchmark-suite"
	KindBenchmarkTask  Kind = "benchmark-task"
)

var kinds = []Kind{
	KindFactory, KindWorker, KindAutomation, KindRunner,
	KindWebhook, KindScorer, KindBenchmarkSuite, KindBenchmarkTask,
}

// Kinds returns every resource kind that has a schema.
func Kinds() []Kind { return append([]Kind(nil), kinds...) }

// ErrUnsupportedVersion is wrapped by the error Load returns for a spec
// version that is not embedded.
var ErrUnsupportedVersion = errors.New("unsupported schemaVersion")

// Set is the compiled schemas for one spec version.
type Set struct {
	locIndex
	version string
	byKind  map[Kind]*jsonschema.Schema
}

// Version returns the spec version this set was compiled from.
func (s *Set) Version() string { return s.version }

// Schema returns the compiled schema for k. It panics if k is not one of
// Kinds, since that is a programming error rather than a data error.
func (s *Set) Schema(k Kind) *jsonschema.Schema {
	sch, ok := s.byKind[k]
	if !ok {
		panic(fmt.Sprintf("schemas: unknown kind %q", k))
	}
	return sch
}

// Versions returns the embedded spec versions in ascending order.
func Versions() []string {
	entries, err := fs.ReadDir(files, ".")
	if err != nil {
		panic(err) // the embed directive guarantees the root exists
	}
	var vs []string
	for _, e := range entries {
		if e.IsDir() {
			vs = append(vs, e.Name())
		}
	}
	sort.Strings(vs)
	return vs
}

type loaded struct {
	set *Set
	err error
}

var (
	cacheMu sync.Mutex
	cache   = map[string]func() loaded{}
)

// Source returns the raw schema file of a spec version. name is a Kind, or
// "common" for the shared definitions.
func Source(version, name string) ([]byte, error) {
	return files.ReadFile(version + "/" + name + ".schema.json")
}

// Load returns the compiled schemas for a spec version. Each version is
// compiled once; later calls, from any goroutine, return the same *Set.
func Load(version string) (*Set, error) {
	cacheMu.Lock()
	load, ok := cache[version]
	if !ok {
		if !hasVersion(version) {
			cacheMu.Unlock()
			return nil, fmt.Errorf("%w %q (supported: %s)", ErrUnsupportedVersion, version, strings.Join(Versions(), ", "))
		}
		load = sync.OnceValue(func() loaded {
			set, err := compile(version)
			return loaded{set, err}
		})
		cache[version] = load
	}
	cacheMu.Unlock()
	r := load()
	return r.set, r.err
}

func hasVersion(v string) bool {
	for _, have := range Versions() {
		if have == v {
			return true
		}
	}
	return false
}

// denyLoader makes any ref that is not an added resource fail, instead of
// letting the compiler read the local disk or the network.
type denyLoader struct{}

func (denyLoader) Load(url string) (any, error) {
	return nil, fmt.Errorf("schema reference %s is not a vendored schema", url)
}

func compile(version string) (*Set, error) {
	c, err := newCompiler(version)
	if err != nil {
		return nil, err
	}
	set := &Set{
		version:  version,
		locIndex: locIndex{base: baseURL + version + "/", byLoc: map[string]*jsonschema.Schema{}},
		byKind:   make(map[Kind]*jsonschema.Schema, len(kinds)),
	}
	for _, k := range kinds {
		sch, err := c.Compile(schemaURL(version, string(k)))
		if err != nil {
			return nil, fmt.Errorf("compile %s schema %s: %w", k, version, err)
		}
		set.byKind[k] = sch
	}
	for _, k := range kinds {
		set.index(set.byKind[k])
	}
	return set, nil
}

// newCompiler returns a compiler with every file of the version registered.
func newCompiler(version string) (*jsonschema.Compiler, error) {
	c := jsonschema.NewCompiler()
	c.DefaultDraft(jsonschema.Draft2020)
	c.UseLoader(denyLoader{})
	entries, err := fs.ReadDir(files, version)
	if err != nil {
		return nil, err
	}
	for _, e := range entries {
		name := e.Name()
		if !strings.HasSuffix(name, ".schema.json") {
			continue
		}
		f, err := files.Open(version + "/" + name)
		if err != nil {
			return nil, err
		}
		doc, err := jsonschema.UnmarshalJSON(f)
		_ = f.Close()
		if err != nil {
			return nil, fmt.Errorf("parse %s/%s: %w", version, name, err)
		}
		if err := c.AddResource(baseURL+version+"/"+name, doc); err != nil {
			return nil, fmt.Errorf("add %s/%s: %w", version, name, err)
		}
	}
	return c, nil
}

func schemaURL(version, name string) string {
	return baseURL + version + "/" + name + ".schema.json"
}
