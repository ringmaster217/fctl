package spec

import (
	"encoding/json"
	"math/big"
	"slices"
	"strconv"
	"strings"
	"time"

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

// ScriptTimeoutDefault is how long a script may run when x-fctl.timeout is
// not set. ExitCodeMin and ExitCodeMax bound exitCode values, and ExitCodeAny
// is the exitCode string that matches every code. TestXFctlSchemaConstants
// checks that x-fctl.schema.json says the same.
const (
	ScriptTimeoutDefault = 30 * time.Minute
	ExitCodeMin          = 0
	ExitCodeMax          = 255
	ExitCodeAny          = "any"
)

// BacklogLabelDefault is the label that marks a ready issue when
// x-fctl.backlog.label is not set.
const BacklogLabelDefault = "fctl"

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
	BacklogLabel    Field[string]       // x-fctl.backlog.label
}

// Delivery returns the factory's default mode, or DefaultDeliveryMode.
func (x FactoryXFctl) Delivery() DeliveryMode { return x.DeliveryDefault.Or(DefaultDeliveryMode) }

// Label returns the backlog's label, or BacklogLabelDefault.
func (x FactoryXFctl) Label() string { return x.BacklogLabel.Or(BacklogLabelDefault) }

// StageVisitLimit returns maxStageVisits, or MaxStageVisitsDefault.
func (x FactoryXFctl) StageVisitLimit() int { return x.MaxStageVisits.Or(MaxStageVisitsDefault) }

// DeliveryXFctl is x-fctl on a worker.
type DeliveryXFctl struct {
	Pos      diag.Pos            // the x-fctl value; zero when the key is absent
	Delivery Field[DeliveryMode] // x-fctl.delivery
}

// StageXFctl is x-fctl on a blueprint stage. The accessors do not check how
// the settings fit the graph (parallel on a leaf, script on a scope); that is
// pkg/validate's job.
type StageXFctl struct {
	Pos      diag.Pos             // the x-fctl value; zero when the key is absent
	Delivery Field[DeliveryMode]  // x-fctl.delivery
	Parallel Field[bool]          // x-fctl.parallel
	ReadOnly Field[bool]          // x-fctl.readOnly
	Script   Script               // x-fctl.script; Kind 0 when not set
	Timeout  Field[time.Duration] // x-fctl.timeout
}

// IsParallel reports whether parallel is true.
func (x StageXFctl) IsParallel() bool { return x.Parallel.Value() }

// IsReadOnly reports whether readOnly is true.
func (x StageXFctl) IsReadOnly() bool { return x.ReadOnly.Value() }

// ScriptTimeout returns timeout, or ScriptTimeoutDefault.
func (x StageXFctl) ScriptTimeout() time.Duration { return x.Timeout.Or(ScriptTimeoutDefault) }

// GateXFctl is x-fctl on a gate of a blueprint stage.
type GateXFctl struct {
	Pos     diag.Pos             // the x-fctl value; zero when the key is absent
	Script  Script               // x-fctl.script; Kind 0 when not set
	Timeout Field[time.Duration] // x-fctl.timeout
}

// ScriptTimeout returns timeout, or ScriptTimeoutDefault.
func (x GateXFctl) ScriptTimeout() time.Duration { return x.Timeout.Or(ScriptTimeoutDefault) }

// EdgeXFctl is x-fctl on a conditional edge of a blueprint stage.
type EdgeXFctl struct {
	Pos      diag.Pos         // the x-fctl value; zero when the key is absent
	ExitCode Field[ExitCodes] // x-fctl.exitCode
}

// ScriptKind says how a script was written.
type ScriptKind uint8

const (
	// ScriptInline is a shell command, run with sh -c.
	ScriptInline ScriptKind = iota + 1
	// ScriptFile is {file: path}, relative to the factory root, run directly.
	ScriptFile
)

// Script is an x-fctl script on a stage or a gate.
type Script struct {
	KeyPos  diag.Pos      // the script key; zero when not set or read without a document
	Pos     diag.Pos      // the script value; zero when not set or read without a document
	Kind    ScriptKind    // 0 when not set
	Command Field[string] // ScriptInline only; KeyPos is the script key
	File    Field[string] // ScriptFile only
}

// IsSet reports whether a script is set.
func (s Script) IsSet() bool { return s.Kind != 0 }

// ExitCodes is an exitCode value: every code, or a list of codes.
type ExitCodes struct {
	Any   bool  // exitCode: any
	Codes []int // the codes, in written order; nil when Any
}

// Match reports whether code is one of e's codes.
func (e ExitCodes) Match(code int) bool { return e.Any || slices.Contains(e.Codes, code) }

// String writes e as fctl's messages and diagrams show it: any, 0, or 1, 2.
func (e ExitCodes) String() string {
	if e.Any {
		return ExitCodeAny
	}
	parts := make([]string, len(e.Codes))
	for i, c := range e.Codes {
		parts[i] = strconv.Itoa(c)
	}
	return strings.Join(parts, ", ")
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
	return FactoryXFctl{Pos: b.pos, DeliveryDefault: b.mode("delivery", "default"), MaxStageVisits: b.visits(), BacklogLabel: b.backlogLabel()}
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
func (f *Factory) StageXFctl(s *Stage) StageXFctl {
	b, ok := f.manifestBlock(s.Ext)
	if !ok {
		return StageXFctl{}
	}
	return b.stage()
}

// GateXFctl returns g's x-fctl. g must be a gate of f's blueprint.
func (f *Factory) GateXFctl(g Gate) GateXFctl {
	b, ok := f.manifestBlock(g.Ext)
	if !ok {
		return GateXFctl{}
	}
	return b.gate()
}

// EdgeXFctl returns e's x-fctl. e must be a conditional edge of f's blueprint.
func (f *Factory) EdgeXFctl(e Edge) EdgeXFctl {
	b, ok := f.manifestBlock(e.Ext)
	if !ok {
		return EdgeXFctl{}
	}
	return b.edge()
}

// TaskXFctl is x-fctl at the top of a benchmark task file.
type TaskXFctl struct {
	Pos diag.Pos
	// GateAnswers answers the blueprint's gates by name for the task's
	// trials, in document order.
	GateAnswers []GateAnswer
}

// GateAnswer is one gateAnswers entry.
type GateAnswer struct {
	Gate   string
	Answer string
	KeyPos diag.Pos // the gate name's position
}

// Answers returns the gate answers as a map.
func (x TaskXFctl) Answers() map[string]string {
	if len(x.GateAnswers) == 0 {
		return nil
	}
	out := make(map[string]string, len(x.GateAnswers))
	for _, a := range x.GateAnswers {
		out[a.Gate] = a.Answer
	}
	return out
}

// TaskXFctl returns a benchmark task's x-fctl. t must come from f. Only
// string answers are returned; validation reports the rest.
func (f *Factory) TaskXFctl(t *BenchmarkTask) TaskXFctl {
	b, ok := f.xfctlBlock(t.Path, t.Ext)
	if !ok {
		return TaskXFctl{}
	}
	out := TaskXFctl{Pos: b.pos}
	m, _ := b.val["gateAnswers"].(map[string]any)
	var keys []string
	for k := range m {
		keys = append(keys, k)
	}
	// Document order: by key position.
	slices.SortFunc(keys, func(a, c string) int {
		pa, pc := b.doc.KeyPos(b.ptr+"/gateAnswers/"+escapePointer(a)), b.doc.KeyPos(b.ptr+"/gateAnswers/"+escapePointer(c))
		if pa.Line != pc.Line {
			return pa.Line - pc.Line
		}
		return strings.Compare(a, c)
	})
	for _, k := range keys {
		v, ok := m[k].(string)
		if !ok {
			continue
		}
		out.GateAnswers = append(out.GateAnswers, GateAnswer{Gate: k, Answer: v, KeyPos: b.doc.KeyPos(b.ptr + "/gateAnswers/" + escapePointer(k))})
	}
	return out
}

// AllTasks returns every decoded benchmark task, in path order.
func (f *Factory) AllTasks() []*BenchmarkTask { return slices.Clone(f.tasks) }

// StageXFctlOf reads a stage's x-fctl from its extensions alone, for
// pkg/blueprint, which has no Factory. Values are read exactly as by
// Factory.StageXFctl; only Pos (the x-fctl value) is positioned, every
// other position is zero. GateXFctlOf and EdgeXFctlOf do the same.
func StageXFctlOf(ext Extensions) StageXFctl {
	b, ok := extBlock(nil, ext)
	if !ok {
		return StageXFctl{}
	}
	return b.stage()
}

// GateXFctlOf reads a gate's x-fctl without positions; see StageXFctlOf.
func GateXFctlOf(ext Extensions) GateXFctl {
	b, ok := extBlock(nil, ext)
	if !ok {
		return GateXFctl{}
	}
	return b.gate()
}

// EdgeXFctlOf reads a conditional edge's x-fctl without positions; see
// StageXFctlOf.
func EdgeXFctlOf(ext Extensions) EdgeXFctl {
	b, ok := extBlock(nil, ext)
	if !ok {
		return EdgeXFctl{}
	}
	return b.edge()
}

func (f *Factory) manifestBlock(ext Extensions) (xfctlBlock, bool) {
	if f.manifest == nil {
		return xfctlBlock{}, false
	}
	return f.xfctlBlock(f.manifest.Path, ext)
}

func (b xfctlBlock) stage() StageXFctl {
	return StageXFctl{
		Pos:      b.pos,
		Delivery: b.mode("delivery"),
		Parallel: b.boolean("parallel"),
		ReadOnly: b.boolean("readOnly"),
		Script:   b.script(),
		Timeout:  b.timeout(),
	}
}

func (b xfctlBlock) gate() GateXFctl {
	return GateXFctl{Pos: b.pos, Script: b.script(), Timeout: b.timeout()}
}

func (b xfctlBlock) edge() EdgeXFctl {
	return EdgeXFctl{Pos: b.pos, ExitCode: b.exitCode()}
}

// xfctlBlock is one x-fctl value and the document it sits in.
type xfctlBlock struct {
	doc *Document
	ptr string         // pointer of the x-fctl value
	pos diag.Pos       // position of the x-fctl value
	val map[string]any // the value; nil when it is not a mapping
}

func (f *Factory) xfctlBlock(file string, ext Extensions) (xfctlBlock, bool) {
	doc, ok := f.docs[file]
	if !ok {
		return xfctlBlock{}, false
	}
	return extBlock(doc, ext)
}

// extBlock is the x-fctl value in ext. A nil doc gives values without
// positions.
func extBlock(doc *Document, ext Extensions) (xfctlBlock, bool) {
	e, ok := ext.Lookup(XFctlKey)
	if !ok {
		return xfctlBlock{}, false
	}
	m, _ := e.Value.AnyValue().(map[string]any)
	return xfctlBlock{doc: doc, ptr: e.Value.Pos().Pointer, pos: e.Value.Pos(), val: m}, true
}

// fieldAt returns v as a Field positioned at path, or without positions when
// the block has no document.
func fieldAt[T any](b xfctlBlock, v T, path ...string) Field[T] {
	if b.doc == nil {
		return FieldOf(v, diag.Pos{}, diag.Pos{})
	}
	ptr := b.ptr + "/" + strings.Join(path, "/")
	return FieldOf(v, b.doc.KeyPos(ptr), b.doc.Pos(ptr))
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
	return fieldAt(b, m, path...)
}

// boolean reads a boolean at key.
func (b xfctlBlock) boolean(key string) Field[bool] {
	v, _ := walk(b.val, []string{key})
	t, ok := v.(bool)
	if !ok {
		return Field[bool]{}
	}
	return fieldAt(b, t, key)
}

// script reads script: a non-blank string, or a mapping whose only key is a
// non-blank file.
func (b xfctlBlock) script() Script {
	v, ok := walk(b.val, []string{"script"})
	if !ok {
		return Script{}
	}
	var keyPos, pos diag.Pos
	if b.doc != nil {
		keyPos, pos = b.doc.KeyPos(b.ptr+"/script"), b.doc.Pos(b.ptr+"/script")
	}
	switch v := v.(type) {
	case string:
		if strings.TrimSpace(v) == "" {
			return Script{}
		}
		return Script{KeyPos: keyPos, Pos: pos, Kind: ScriptInline, Command: fieldAt(b, v, "script")}
	case map[string]any:
		file, isStr := v["file"].(string)
		if len(v) != 1 || !isStr || strings.TrimSpace(file) == "" {
			return Script{}
		}
		return Script{KeyPos: keyPos, Pos: pos, Kind: ScriptFile, File: fieldAt(b, file, "script", "file")}
	}
	return Script{}
}

// ParseTimeout parses an x-fctl timeout: a Go duration greater than zero.
func ParseTimeout(s string) (time.Duration, bool) {
	d, err := time.ParseDuration(s)
	return d, err == nil && d > 0
}

// timeout reads timeout.
func (b xfctlBlock) timeout() Field[time.Duration] {
	v, _ := walk(b.val, []string{"timeout"})
	s, isStr := v.(string)
	if !isStr {
		return Field[time.Duration]{}
	}
	d, ok := ParseTimeout(s)
	if !ok {
		return Field[time.Duration]{}
	}
	return fieldAt(b, d, "timeout")
}

// ParseExitCodes reads an exitCode value as the JSON converter produces it:
// ExitCodeAny, a whole number from ExitCodeMin to ExitCodeMax, or a non-empty
// list of such numbers without repeats.
func ParseExitCodes(v any) (ExitCodes, bool) {
	switch v := v.(type) {
	case string:
		return ExitCodes{Any: true}, v == ExitCodeAny
	case json.Number:
		c, ok := exitCode(v)
		return ExitCodes{Codes: []int{c}}, ok
	case []any:
		if len(v) == 0 {
			return ExitCodes{}, false
		}
		codes := make([]int, 0, len(v))
		for _, item := range v {
			n, isNum := item.(json.Number)
			c, ok := exitCode(n)
			if !isNum || !ok || slices.Contains(codes, c) {
				return ExitCodes{}, false
			}
			codes = append(codes, c)
		}
		return ExitCodes{Codes: codes}, true
	}
	return ExitCodes{}, false
}

// exitCode reads one code. JSON Schema accepts 1.0 as an integer, so the
// text goes through big.Rat.
func exitCode(n json.Number) (int, bool) {
	r, ok := new(big.Rat).SetString(n.String())
	if !ok || !r.IsInt() || !r.Num().IsInt64() {
		return 0, false
	}
	i := r.Num().Int64()
	if i < ExitCodeMin || i > ExitCodeMax {
		return 0, false
	}
	return int(i), true
}

// exitCode reads exitCode.
func (b xfctlBlock) exitCode() Field[ExitCodes] {
	v, ok := walk(b.val, []string{"exitCode"})
	if !ok {
		return Field[ExitCodes]{}
	}
	e, ok := ParseExitCodes(v)
	if !ok {
		return Field[ExitCodes]{}
	}
	return fieldAt(b, e, "exitCode")
}

// backlogLabel reads backlog.label: a non-empty string.
func (b xfctlBlock) backlogLabel() Field[string] {
	v, _ := walk(b.val, []string{"backlog", "label"})
	s, isStr := v.(string)
	if !isStr || strings.TrimSpace(s) == "" {
		return Field[string]{}
	}
	return fieldAt(b, s, "backlog", "label")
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
	return fieldAt(b, int(i), "maxStageVisits")
}
