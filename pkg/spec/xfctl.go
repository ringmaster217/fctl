package spec

import (
	"encoding/json"
	"math/big"
	"slices"
	"strings"

	"github.com/ringmaster217/fctl/pkg/diag"
)

// XFctlKey is the extension key fctl reads its own settings from.
const XFctlKey = "x-fctl"

// ExtensionUse is one x-* key on a spec object, as the decoder found it.
// Only objects whose schema allows ^x- keys have extensions; keys of data
// maps (env, headers, mcpServers, stages, filter...) are never listed.
type ExtensionUse struct {
	File   string     // slash-separated, relative to the root
	Object string     // JSON pointer of the object holding the key; "" is the document root
	Key    string     // starts with "x-"
	KeyPos diag.Pos   // where the key was written; Pointer is the pointer of the value
	Value  Field[any] // the same Field as in the owning object's Ext
}

// DeliveryMode says how a task's result leaves the sandbox (plan.md "Task
// delivery"). This is the only list of modes in fctl: the x-fctl schema types
// a mode as a plain string, and pkg/validate checks it against this list.
type DeliveryMode string

// The delivery modes.
const (
	DeliveryReport   DeliveryMode = "report"    // a written answer in the run record; changes discarded
	DeliveryLocal    DeliveryMode = "local"     // commits exported to the host as a patch or bundle
	DeliveryDraftPR  DeliveryMode = "draft-pr"  // branch pushed, draft PR opened
	DeliveryPR       DeliveryMode = "pr"        // branch pushed, PR opened for review
	DeliveryUpdatePR DeliveryMode = "update-pr" // commits pushed to an existing PR (run flag only)
)

// DefaultDeliveryMode applies when no run flag, stage, worker or factory
// default sets a mode.
const DefaultDeliveryMode = DeliveryDraftPR

// MaxStageVisitsDefault and MaxStageVisitsMin are the default and the lower
// bound of x-fctl.maxStageVisits. There is no upper bound.
// TestXFctlSchemaConstants checks that x-fctl.schema.json says the same.
const (
	MaxStageVisitsDefault = 5
	MaxStageVisitsMin     = 1
)

var deliveryModes = []DeliveryMode{DeliveryReport, DeliveryLocal, DeliveryDraftPR, DeliveryPR, DeliveryUpdatePR}

// DeliveryModes returns every mode, in documentation order.
func DeliveryModes() []DeliveryMode { return slices.Clone(deliveryModes) }

// ConfigurableDeliveryModes returns the modes a factory, worker or stage may
// set: all but update-pr.
func ConfigurableDeliveryModes() []DeliveryMode {
	var out []DeliveryMode
	for _, m := range deliveryModes {
		if m.Configurable() {
			out = append(out, m)
		}
	}
	return out
}

// ParseDeliveryMode returns the mode named s. The match is exact and
// case-sensitive.
func ParseDeliveryMode(s string) (DeliveryMode, bool) {
	m := DeliveryMode(s)
	return m, slices.Contains(deliveryModes, m)
}

// Configurable reports whether m may be set in factory files. update-pr needs
// a target pull request, which only a run can name.
func (m DeliveryMode) Configurable() bool {
	return m != DeliveryUpdatePR && slices.Contains(deliveryModes, m)
}

// FactoryXFctl is x-fctl at the top of factory.yaml.
//
// The accessors read the decoded files as written. They do not resolve a
// task's mode (run flag, then stage, then worker, then factory default); M1
// does. On a factory that passes fctl validate every set value is valid.
// Otherwise an invalid value (unknown mode, update-pr, wrong type, a number
// below 1, null) reads as absent. They never panic.
type FactoryXFctl struct {
	Pos             diag.Pos            // the x-fctl value; zero when the key is absent
	DeliveryDefault Field[DeliveryMode] // x-fctl.delivery.default
	MaxStageVisits  Field[int]          // x-fctl.maxStageVisits
}

// Delivery returns the factory's default mode, or DefaultDeliveryMode.
func (x FactoryXFctl) Delivery() DeliveryMode { return x.DeliveryDefault.Or(DefaultDeliveryMode) }

// StageVisitLimit returns maxStageVisits, or MaxStageVisitsDefault.
func (x FactoryXFctl) StageVisitLimit() int { return x.MaxStageVisits.Or(MaxStageVisitsDefault) }

// DeliveryXFctl is x-fctl on a worker or a blueprint stage.
type DeliveryXFctl struct {
	Pos      diag.Pos            // the x-fctl value; zero when the key is absent
	Delivery Field[DeliveryMode] // x-fctl.delivery
}

// XFctl returns factory.yaml's x-fctl. It is the zero value when there is no
// manifest or no x-fctl.
func (f *Factory) XFctl() FactoryXFctl {
	if f.manifest == nil {
		return FactoryXFctl{}
	}
	b, ok := f.xfctlBlock(f.manifest.Path, f.manifest.Ext)
	if !ok {
		return FactoryXFctl{}
	}
	return FactoryXFctl{Pos: b.pos, DeliveryDefault: b.mode("delivery", "default"), MaxStageVisits: b.visits()}
}

// WorkerXFctl returns w's x-fctl. w must come from f.
func (f *Factory) WorkerXFctl(w *Worker) DeliveryXFctl {
	b, ok := f.xfctlBlock(w.Path, w.Ext)
	if !ok {
		return DeliveryXFctl{}
	}
	return DeliveryXFctl{Pos: b.pos, Delivery: b.mode("delivery")}
}

// StageXFctl returns s's x-fctl. s must be a stage of f's blueprint (stages
// live in factory.yaml).
func (f *Factory) StageXFctl(s *Stage) DeliveryXFctl {
	if f.manifest == nil {
		return DeliveryXFctl{}
	}
	b, ok := f.xfctlBlock(f.manifest.Path, s.Ext)
	if !ok {
		return DeliveryXFctl{}
	}
	return DeliveryXFctl{Pos: b.pos, Delivery: b.mode("delivery")}
}

// xfctlBlock is one x-fctl value and the document it sits in.
type xfctlBlock struct {
	doc *Document
	ptr string         // pointer of the x-fctl value
	pos diag.Pos       // position of the x-fctl value
	val map[string]any // the value; nil when it is not a mapping
}

func (f *Factory) xfctlBlock(file string, ext Extensions) (xfctlBlock, bool) {
	e, ok := ext.Lookup(XFctlKey)
	if !ok {
		return xfctlBlock{}, false
	}
	doc, ok := f.docs[file]
	if !ok {
		return xfctlBlock{}, false
	}
	m, _ := e.Value.AnyValue().(map[string]any)
	return xfctlBlock{doc: doc, ptr: e.Value.Pos().Pointer, pos: e.Value.Pos(), val: m}, true
}

// walk descends through nested mappings by key.
func walk(m map[string]any, path []string) (any, bool) {
	var v any = m
	for _, k := range path {
		mm, ok := v.(map[string]any)
		if !ok {
			return nil, false
		}
		if v, ok = mm[k]; !ok {
			return nil, false
		}
	}
	return v, true
}

// mode reads a delivery mode at path (plain keys, no escaping needed).
func (b xfctlBlock) mode(path ...string) Field[DeliveryMode] {
	v, ok := walk(b.val, path)
	s, isStr := v.(string)
	m, known := ParseDeliveryMode(s)
	if !ok || !isStr || !known || !m.Configurable() {
		return Field[DeliveryMode]{}
	}
	ptr := b.ptr + "/" + strings.Join(path, "/")
	return FieldOf(m, b.doc.KeyPos(ptr), b.doc.Pos(ptr))
}

// visits reads maxStageVisits: a whole number of at least MaxStageVisitsMin.
// JSON Schema accepts 5.0 as an integer, so the text goes through big.Rat.
func (b xfctlBlock) visits() Field[int] {
	v, ok := walk(b.val, []string{"maxStageVisits"})
	n, isNum := v.(json.Number)
	if !ok || !isNum {
		return Field[int]{}
	}
	r, ok := new(big.Rat).SetString(n.String())
	if !ok || !r.IsInt() || !r.Num().IsInt64() {
		return Field[int]{}
	}
	i := r.Num().Int64()
	if i < MaxStageVisitsMin || i > int64(^uint(0)>>1) {
		return Field[int]{}
	}
	ptr := b.ptr + "/maxStageVisits"
	return FieldOf(int(i), b.doc.KeyPos(ptr), b.doc.Pos(ptr))
}
