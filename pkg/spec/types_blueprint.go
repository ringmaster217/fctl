package spec

import "github.com/ringmaster217/fctl/pkg/diag"

// Blueprint is factory.yaml blueprint: either an inline root scope (Worker,
// Start, Stages) or a whole shared blueprint (Import.Extends). T10 rejects
// the second in fctl v1; T9 must still not crash on it.
type Blueprint struct {
	Pos diag.Pos
	Import
	Worker Field[string]      `key:"worker"`
	Start  Field[Start]       `key:"start"`
	Stages Field[Map[*Stage]] `key:"stages"` // in workflow order
	Ext    Extensions
}

// IsExtends reports whether the blueprint is a shared blueprint import.
func (b Blueprint) IsExtends() bool { return b.Extends.IsSet() }

// Import holds the keys that import a shared blueprint, on the blueprint root
// or on an imported-scope stage.
type Import struct {
	Extends       Field[string]                        `key:"extends"`
	Params        Field[Map[Map[PromptParam]]]         `key:"params"`        // stage -> parameter -> value
	Staffing      Field[Map[Field[string]]]            `key:"staffing"`      // stage or "foreman" -> worker
	Workers       Field[Map[Field[string]]]            `key:"workers"`       // shared worker name -> local worker
	GateOverrides Field[Map[Map[Field[GateOverride]]]] `key:"gateOverrides"` // stage -> gate -> patch; null removes the gate
}

// Start is a scope's entry transitions (factory blueprintStart).
type Start struct {
	Pos diag.Pos
	To  Field[Edges] `key:"to"`
	Ext Extensions
}

// EdgeKind says how a "to" was written.
type EdgeKind uint8

const (
	// EdgeSingle is a single unconditional target: to: name.
	EdgeSingle EdgeKind = iota + 1
	// EdgeConditional is an ordered list of {stage, when}.
	EdgeConditional
)

// Edges is a "to" value (factory blueprintEdges).
type Edges struct {
	Pos         diag.Pos
	Kind        EdgeKind
	Target      Field[string] // EdgeSingle only; KeyPos == Pos
	Conditional []Edge        // EdgeConditional only, in evaluation order
}

// Targets returns every target in evaluation order: the single target, or
// each conditional edge's stage.
func (e Edges) Targets() []Field[string] {
	if e.Kind == EdgeSingle {
		return []Field[string]{e.Target}
	}
	out := make([]Field[string], 0, len(e.Conditional))
	for _, c := range e.Conditional {
		out = append(out, c.Stage)
	}
	return out
}

// Edge is one conditional transition.
type Edge struct {
	Pos   diag.Pos
	Stage Field[string] `key:"stage"`
	When  Field[string] `key:"when"`
	Ext   Extensions
}

// StageKind is the shape of a stage (SPEC §5.3).
type StageKind uint8

const (
	// StageLeaf has a prompt.
	StageLeaf StageKind = iota + 1
	// StageScope is an inline nested scope with its own start and stages.
	StageScope
	// StageImport is an imported scope: extends plus its own to.
	StageImport
)

// Stage is one stage (factory blueprintStage).
type Stage struct {
	Name        string   // the mapping key
	NamePos     diag.Pos // where the key was written
	Pos         diag.Pos
	Kind        StageKind
	DisplayName Field[string] `key:"displayName"`
	Description Field[string] `key:"description"`
	Worker      Field[string] `key:"worker"` // leaf: who runs it; scope: who drives the nested scope
	Import
	Inputs  Field[string]      `key:"inputs"`
	Outputs Field[string]      `key:"outputs"`
	Prompt  Field[Prompt]      `key:"prompt"`
	Gates   Field[Map[Gate]]   `key:"gates"` // ordered
	To      Field[Edges]       `key:"to"`
	Start   Field[Start]       `key:"start"`
	Stages  Field[Map[*Stage]] `key:"stages"` // in workflow order
	Ext     Extensions
}

// PromptKind says how a leaf prompt was written.
type PromptKind uint8

const (
	// PromptInline is inline text.
	PromptInline PromptKind = iota + 1
	// PromptFile is {file: path}, relative to the factory root.
	PromptFile
)

// Prompt is a leaf stage prompt.
type Prompt struct {
	Pos  diag.Pos
	Kind PromptKind
	Text Field[string] // PromptInline only; KeyPos == Pos
	File Field[string] `key:"file"` // PromptFile only
	Ext  Extensions    // PromptFile only
}

// Gate is one human gate (factory blueprintGate).
type Gate struct {
	Name    string // the mapping key; its position is the Map entry's KeyPos
	Pos     diag.Pos
	When    Field[string] `key:"when"`
	Prompt  Field[string] `key:"prompt"`
	Outputs Field[string] `key:"outputs"`
	Ext     Extensions
}

// GateOverride patches one gate of an imported blueprint. A null
// Field[GateOverride] in Import.GateOverrides removes the gate.
type GateOverride struct {
	Pos     diag.Pos
	When    Field[string] `key:"when"`
	Prompt  Field[string] `key:"prompt"`
	Outputs Field[string] `key:"outputs"`
}

// ParamKind says how a prompt parameter was written (common promptParam).
type ParamKind uint8

const (
	// ParamString is a bare string: selects a choice or supplies text.
	ParamString ParamKind = iota + 1
	// ParamText is {text: ...}; text may be "" in blueprint params, to clear.
	ParamText
)

// PromptParam is one prompt parameter value.
type PromptParam struct {
	Pos   diag.Pos
	Kind  ParamKind
	Value Field[string] // the string, or the text key's value; KeyPos == Pos
}
