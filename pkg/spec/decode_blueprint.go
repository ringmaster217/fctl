package spec

import (
	"strings"

	"go.yaml.in/yaml/v3"
)

func decBlueprint(d *decoder, n *yaml.Node, ptr string) Blueprint {
	o := d.object(n, ptr)
	b := Blueprint{Pos: o.pos()}
	b.Import = decImport(o)
	b.Worker = field(o, "worker", decString)
	b.Start = field(o, "start", decStart)
	b.Stages = field(o, "stages", decStages)
	b.Ext = o.ext()
	o.done()
	return b
}

// decImport reads the five keys that import a shared blueprint.
func decImport(o *object) Import {
	return Import{
		Extends:       field(o, "extends", decString),
		Params:        field(o, "params", mapOf(mapOf(decPromptParam))),
		Staffing:      field(o, "staffing", fieldMapOf(decString)),
		Workers:       field(o, "workers", fieldMapOf(decString)),
		GateOverrides: field(o, "gateOverrides", mapOf(fieldMapOf(decGateOverride))),
	}
}

func decStart(d *decoder, n *yaml.Node, ptr string) Start {
	o := d.object(n, ptr)
	s := Start{Pos: o.pos()}
	s.To = field(o, "to", decEdges)
	s.Ext = o.ext()
	o.done()
	return s
}

func decEdges(d *decoder, n *yaml.Node, ptr string) Edges {
	p := d.pos(n, ptr)
	switch n.Kind {
	case yaml.ScalarNode:
		return Edges{Pos: p, Kind: EdgeSingle, Target: FieldOf(decString(d, n, ptr), p, p)}
	case yaml.SequenceNode:
		return Edges{Pos: p, Kind: EdgeConditional, Conditional: listOf(decEdge)(d, n, ptr)}
	}
	d.failf(n, ptr, "want a stage name or a list of edges")
	return Edges{Pos: p}
}

func decEdge(d *decoder, n *yaml.Node, ptr string) Edge {
	o := d.object(n, ptr)
	e := Edge{Pos: o.pos()}
	e.Stage = field(o, "stage", decString)
	e.When = field(o, "when", decString)
	e.Ext = o.ext()
	o.done()
	return e
}

func decStages(d *decoder, n *yaml.Node, ptr string) Map[*Stage] {
	m := mapOf(decStage)(d, n, ptr)
	for _, e := range m {
		e.Value.Name = e.Key
		e.Value.NamePos = e.KeyPos
	}
	return m
}

func decStage(d *decoder, n *yaml.Node, ptr string) *Stage {
	o := d.object(n, ptr)
	s := &Stage{Pos: o.pos()}
	s.DisplayName = field(o, "displayName", decString)
	s.Description = field(o, "description", decString)
	s.Worker = field(o, "worker", decString)
	s.Import = decImport(o)
	s.Inputs = field(o, "inputs", decString)
	s.Outputs = field(o, "outputs", decString)
	s.Prompt = field(o, "prompt", decPrompt)
	s.Gates = field(o, "gates", decGates)
	s.To = field(o, "to", decEdges)
	s.Start = field(o, "start", decStart)
	s.Stages = field(o, "stages", decStages)
	s.Ext = o.ext()
	o.done()
	switch {
	case s.Extends.IsSet():
		s.Kind = StageImport
	case s.Prompt.IsSet():
		s.Kind = StageLeaf
	case s.Start.IsSet() && s.Stages.IsSet():
		s.Kind = StageScope
	default:
		d.failf(n, ptr, "stage is not a leaf, scope or import")
	}
	return s
}

func decPrompt(d *decoder, n *yaml.Node, ptr string) Prompt {
	if n.Kind == yaml.ScalarNode {
		p := d.pos(n, ptr)
		return Prompt{Pos: p, Kind: PromptInline, Text: FieldOf(decString(d, n, ptr), p, p)}
	}
	o := d.object(n, ptr)
	pr := Prompt{Pos: o.pos(), Kind: PromptFile}
	pr.File = field(o, "file", decString)
	pr.Ext = o.ext()
	o.done()
	return pr
}

func decGates(d *decoder, n *yaml.Node, ptr string) Map[Gate] {
	m := mapOf(decGate)(d, n, ptr)
	for i := range m {
		m[i].Value.Name = m[i].Key
	}
	return m
}

func decGate(d *decoder, n *yaml.Node, ptr string) Gate {
	o := d.object(n, ptr)
	g := Gate{Pos: o.pos()}
	g.When = field(o, "when", decString)
	g.Prompt = field(o, "prompt", decString)
	g.Outputs = field(o, "outputs", decString)
	g.Ext = o.ext()
	o.done()
	return g
}

func decGateOverride(d *decoder, n *yaml.Node, ptr string) GateOverride {
	o := d.object(n, ptr)
	g := GateOverride{Pos: o.pos()}
	g.When = field(o, "when", decString)
	g.Prompt = field(o, "prompt", decString)
	g.Outputs = field(o, "outputs", decString)
	o.done()
	return g
}

func decPromptParam(d *decoder, n *yaml.Node, ptr string) PromptParam {
	if n.Kind == yaml.ScalarNode {
		p := d.pos(n, ptr)
		return PromptParam{Pos: p, Kind: ParamString, Value: FieldOf(decString(d, n, ptr), p, p)}
	}
	o := d.object(n, ptr)
	pp := PromptParam{Pos: o.pos(), Kind: ParamText}
	v := field(o, "text", decString)
	o.done()
	if v.IsSet() {
		pp.Value = FieldOf(v.Value(), v.Pos(), v.Pos())
	} else {
		d.failf(n, ptr, "text parameter has no text")
	}
	return pp
}

// decRepoPin reads a starting repo ref in either form.
func decRepoPin(d *decoder, n *yaml.Node, ptr string) RepoPin {
	if n.Kind == yaml.ScalarNode {
		p := d.pos(n, ptr)
		text := decString(d, n, ptr)
		pin := RepoPin{Pos: p, Form: PinShorthand, Text: text}
		// The schema pattern guarantees host:owner/repo@sha.
		host, rest, ok1 := strings.Cut(text, ":")
		at := strings.LastIndexByte(rest, '@')
		slash := -1
		if at >= 0 {
			slash = strings.LastIndexByte(rest[:at], '/')
		}
		if !ok1 || at < 0 || slash < 0 {
			d.failf(n, ptr, "starting repo ref %q is not host:owner/repo@sha", text)
			return pin
		}
		pin.Host = host
		pin.Owner = FieldOf(rest[:slash], p, p)
		pin.Repo = FieldOf(rest[slash+1:at], p, p)
		pin.Ref = FieldOf(rest[at+1:], p, p)
		return pin
	}
	o := d.object(n, ptr)
	pin := RepoPin{Pos: o.pos(), Form: PinObject}
	pin.CodeForge = field(o, "codeForge", decString)
	pin.Owner = field(o, "owner", decString)
	pin.Repo = field(o, "repo", decString)
	pin.Ref = field(o, "ref", decString)
	pin.Ext = o.ext()
	o.done()
	return pin
}
