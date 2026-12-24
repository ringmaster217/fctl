package schemas

import (
	"bytes"
	_ "embed" // for the x-fctl schema file
	"fmt"
	"slices"
	"sync"

	"github.com/santhosh-tekuri/jsonschema/v6"
)

//go:embed x-fctl/x-fctl.schema.json
var xfctlSource []byte

// xfctlBase is where the x-fctl schema is registered. It is separate from
// the spec versions' bases, and the file is compiled by its own compiler.
const (
	xfctlBase = baseURL + "x-fctl/"
	xfctlName = "x-fctl.schema.json"
)

// XFctlLevel names a place where fctl reads x-fctl. Each has its own $defs
// entry in x-fctl.schema.json.
type XFctlLevel string

// The places x-fctl is read.
const (
	XFctlFactory XFctlLevel = "factory" // top of factory.yaml
	XFctlWorker  XFctlLevel = "worker"  // top of a worker's frontmatter
	XFctlStage   XFctlLevel = "stage"   // any blueprint stage
	XFctlGate    XFctlLevel = "gate"    // any gate of a blueprint stage
	XFctlEdge    XFctlLevel = "edge"    // a conditional edge item of a stage's to
	XFctlTask    XFctlLevel = "task"    // top of a benchmark task file
)

var xfctlLevels = []XFctlLevel{XFctlFactory, XFctlWorker, XFctlStage, XFctlGate, XFctlEdge, XFctlTask}

// XFctlLevels returns every level.
func XFctlLevels() []XFctlLevel { return slices.Clone(xfctlLevels) }

// XFctlSet is the compiled x-fctl schema, one entry point per level.
type XFctlSet struct {
	locIndex
	byLevel map[XFctlLevel]*jsonschema.Schema
}

// Schema returns the schema for level l. It panics on an unknown level.
func (s *XFctlSet) Schema(l XFctlLevel) *jsonschema.Schema {
	sch, ok := s.byLevel[l]
	if !ok {
		panic(fmt.Sprintf("schemas: unknown x-fctl level %q", l))
	}
	return sch
}

var loadXFctl = sync.OnceValues(compileXFctl)

// LoadXFctl returns the compiled x-fctl schema. It is compiled once; later
// calls, from any goroutine, return the same *XFctlSet. An error means the
// embedded file is broken (an fctl bug).
func LoadXFctl() (*XFctlSet, error) { return loadXFctl() }

// XFctlSource returns a copy of the raw schema file, for tests that read its
// annotations (default, minimum, maximum).
func XFctlSource() []byte { return bytes.Clone(xfctlSource) }

func compileXFctl() (*XFctlSet, error) {
	doc, err := jsonschema.UnmarshalJSON(bytes.NewReader(xfctlSource))
	if err != nil {
		return nil, fmt.Errorf("parse x-fctl schema: %w", err)
	}
	c := jsonschema.NewCompiler()
	c.DefaultDraft(jsonschema.Draft2020)
	c.UseLoader(denyLoader{})
	url := xfctlBase + xfctlName
	if err := c.AddResource(url, doc); err != nil {
		return nil, fmt.Errorf("add x-fctl schema: %w", err)
	}
	set := &XFctlSet{
		locIndex: locIndex{base: xfctlBase, byLoc: map[string]*jsonschema.Schema{}},
		byLevel:  make(map[XFctlLevel]*jsonschema.Schema, len(xfctlLevels)),
	}
	for _, l := range xfctlLevels {
		sch, err := c.Compile(url + "#/$defs/" + string(l))
		if err != nil {
			return nil, fmt.Errorf("compile x-fctl $defs/%s: %w", l, err)
		}
		set.byLevel[l] = sch
	}
	for _, l := range xfctlLevels {
		set.index(set.byLevel[l])
	}
	return set, nil
}
