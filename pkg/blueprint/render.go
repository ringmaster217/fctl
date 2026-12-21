package blueprint

import (
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/ringmaster217/fctl/pkg/spec"
)

// Format is a diagram language Render can print.
type Format string

// The supported formats.
const (
	Mermaid Format = "mermaid" // the default
	DOT     Format = "dot"     // Graphviz
)

// Formats returns the supported formats, the default first.
func Formats() []Format { return []Format{Mermaid, DOT} }

// ParseFormat returns the format named s. Names are exact and lowercase.
func ParseFormat(s string) (Format, bool) {
	for _, f := range Formats() {
		if string(f) == s {
			return f, true
		}
	}
	return "", false
}

// ErrNoInlineGraph is returned by Render for a blueprint that extends a shared
// blueprint: there is no inline graph to draw.
var ErrNoInlineGraph = errors.New("the blueprint extends a shared blueprint, so it has no inline graph")

// Render draws g in format f. The output is deterministic (the same graph
// always gives the same bytes), uses "\n" line endings and ends with a newline.
// It works on any graph New builds, valid or not: unresolved edges point at a
// placeholder node and repeated stage names get distinct node IDs.
func Render(g *Graph, f Format) (string, error) {
	switch f {
	case Mermaid, DOT:
	default:
		return "", fmt.Errorf("unknown format %q", f)
	}
	d, err := buildDiagram(g)
	if err != nil {
		return "", err
	}
	if f == Mermaid {
		return writeMermaid(d), nil
	}
	return writeDOT(d), nil
}

type nodeKind int

const (
	kindStart   nodeKind = iota
	kindEnd              // end of a scope
	kindInline           // leaf stage run in the scope worker's session
	kindChild            // leaf stage dispatched as a child run
	kindImport           // imported-scope stage (only reachable with --force)
	kindScript           // script stage: runs a script, no agent
	kindGate             // gate annotation
	kindMissing          // placeholder for an edge target that is not a sibling (only with --force)
)

// node is one box of the diagram. lines are raw, cleaned label lines; each
// writer escapes them and joins them with its own line break.
type node struct {
	id    string
	kind  nodeKind
	lines []string
}

// cluster is a scope: a titled box around its items, in output order.
type cluster struct {
	id    string
	title string
	items []item
}

// item is a node or a nested cluster; exactly one field is set.
type item struct {
	node    *node
	cluster *cluster
}

// link is an arrow between two node IDs.
type link struct {
	from, to string
	label    []string // nil: unconditional edge
	gate     bool     // dotted, arrowless link from a stage to its gate note
}

// diagram is the format-neutral picture of a blueprint.
type diagram struct {
	root  *cluster
	links []link // flow links first, then gate links
}

type builder struct {
	g        *Graph
	num      map[*spec.Stage]int // stage -> 1-based position in g.Stages(); lookup only
	missing  map[string]string   // scopeID + "\x00" + target name -> placeholder ID; lookup only
	flow     []link
	gateLink []link
}

func buildDiagram(g *Graph) (*diagram, error) {
	if g.Root() == nil {
		return nil, ErrNoInlineGraph
	}
	b := &builder{g: g, num: map[*spec.Stage]int{}, missing: map[string]string{}}
	for i, s := range g.Stages() {
		b.num[s] = i + 1
	}
	root := b.cluster(g.Root())
	for _, sc := range g.Scopes() {
		b.edges(sc)
	}
	// Gate links come last, in stage order. A scope stage's gates hang off its end.
	for _, s := range g.Stages() {
		anchor := b.stageID(s)
		if s.Kind == spec.StageScope {
			anchor += "_end"
		}
		for j := range g.Gates(s) {
			b.gateLink = append(b.gateLink, link{from: anchor, to: b.gateID(s, j), gate: true})
		}
	}
	return &diagram{root: root, links: append(b.flow, b.gateLink...)}, nil
}

func (b *builder) stageID(s *spec.Stage) string {
	return fmt.Sprintf("s%d_%s", b.num[s], idSuffix(s.Name))
}

func (b *builder) scopeID(sc *Scope) string {
	if sc.IsRoot() {
		return "root"
	}
	return b.stageID(sc.ScopeStage())
}

// stageTitle is the stage name, or "<displayName> (<name>)".
func stageTitle(s *spec.Stage) string {
	if dn, ok := s.DisplayName.Get(); ok {
		return clean(dn) + " (" + clean(s.Name) + ")"
	}
	return clean(s.Name)
}

// cluster builds the box of sc: start, children, placeholders, end and, for a
// nested scope, the gates of its scope stage.
func (b *builder) cluster(sc *Scope) *cluster {
	sid := b.scopeID(sc)
	c := &cluster{id: sid}
	worker := clean(sc.Worker().Value())
	if sc.IsRoot() {
		c.title = "blueprint, driven by " + worker
	} else {
		mode := "child run"
		if b.g.IsInline(sc.ScopeStage()) {
			mode = "inline"
		}
		var tags string
		if sc.IsParallel() {
			tags += ", parallel"
		}
		if b.g.IsReadOnly(sc.ScopeStage()) {
			tags += ", read-only"
		}
		c.title = stageTitle(sc.ScopeStage()) + tags + ", driven by " + worker + " (" + mode + ")"
	}
	c.items = append(c.items, item{node: &node{id: sid + "_start", kind: kindStart, lines: []string{"start"}}})
	for _, s := range sc.Stages() {
		if nested := b.g.NestedScope(s); nested != nil {
			c.items = append(c.items, item{cluster: b.cluster(nested)})
			continue
		}
		c.items = append(c.items, item{node: b.stageNode(s)})
		for _, n := range b.gates(s) {
			c.items = append(c.items, item{node: n})
		}
	}
	for _, name := range b.placeholders(sc) {
		c.items = append(c.items, item{node: &node{
			id:    b.missing[sid+"\x00"+name],
			kind:  kindMissing,
			lines: []string{"not in this scope: " + clean(name)},
		}})
	}
	c.items = append(c.items, item{node: &node{id: sid + "_end", kind: kindEnd, lines: []string{"end"}}})
	if !sc.IsRoot() {
		for _, n := range b.gates(sc.ScopeStage()) {
			c.items = append(c.items, item{node: n})
		}
	}
	return c
}

func (b *builder) stageNode(s *spec.Stage) *node {
	n := &node{id: b.stageID(s)}
	title := stageTitle(s)
	switch {
	case s.Kind == spec.StageImport:
		n.kind = kindImport
		n.lines = []string{title, "imported scope: " + clean(s.Extends.Value())}
	case b.g.IsScript(s):
		w, _ := b.g.Worker(s)
		sc, _ := b.g.Script(s)
		n.kind = kindScript
		n.lines = append([]string{title, "script stage: " + clean(w)}, scriptLines(sc)...)
		return n
	case b.g.IsInline(s):
		w, _ := b.g.Worker(s)
		n.kind = kindInline
		n.lines = []string{title, "inline: " + clean(w)}
	default:
		w, _ := b.g.Worker(s)
		n.kind = kindChild
		n.lines = []string{title, "child run: " + clean(w)}
	}
	if s.Kind == spec.StageLeaf && b.g.IsReadOnly(s) {
		n.lines = append(n.lines, "read-only")
	}
	return n
}

// scriptLines is the "script: ..." label of a script, wrapped.
func scriptLines(sc spec.Script) []string {
	text := sc.Command.Value()
	if sc.Kind == spec.ScriptFile {
		text = sc.File.Value()
	}
	return wrap("script: "+text, wrapWidth)
}

// gateID returns the ID of the j'th (0-based) gate note of s.
func (b *builder) gateID(s *spec.Stage, j int) string {
	return fmt.Sprintf("%s_gate%d", b.stageID(s), j+1)
}

// gates returns the gate notes of s.
func (b *builder) gates(s *spec.Stage) []*node {
	var out []*node
	for j, e := range b.g.Gates(s) {
		lines := []string{fmt.Sprintf("gate %d: %s", j+1, clean(e.Key))}
		sc, script := b.g.GateScript(e.Value)
		when, hasWhen := e.Value.When.Get()
		switch {
		case script:
			lines = append(lines, scriptLines(sc)...)
			if hasWhen { // invalid, only drawn with --force
				lines = append(lines, wrap("when: "+when, wrapWidth)...)
			}
		case hasWhen:
			lines = append(lines, wrap("when: "+when, wrapWidth)...)
		default:
			lines = append(lines, "always opens")
		}
		out = append(out, &node{id: b.gateID(s, j), kind: kindGate, lines: lines})
	}
	return out
}

// scopeEdges returns every edge that belongs to sc: its start edges, then its
// children's edges, each list in evaluation order.
func (b *builder) scopeEdges(sc *Scope) []Edge {
	out := sc.StartEdges()
	for _, s := range sc.Stages() {
		out = append(out, b.g.Edges(s)...)
	}
	return out
}

// placeholders registers one placeholder per distinct unresolved target name of
// sc, in order of first reference, and returns the names.
func (b *builder) placeholders(sc *Scope) []string {
	sid := b.scopeID(sc)
	var names []string
	for _, e := range b.scopeEdges(sc) {
		if e.Resolved() {
			continue
		}
		name := e.Target.Value()
		key := sid + "\x00" + name
		if _, ok := b.missing[key]; ok {
			continue
		}
		b.missing[key] = fmt.Sprintf("%s_missing%d", sid, len(names)+1)
		names = append(names, name)
	}
	return names
}

// edges records the flow links of sc. Control enters a nested scope at its
// start and leaves from its end. A parallel scope whose edges all resolve is
// drawn as it runs, start fanning out to every job and every job joining at
// end, not as the chain it is written as.
func (b *builder) edges(sc *Scope) {
	all := b.scopeEdges(sc)
	if sc.IsParallel() && !slices.ContainsFunc(all, func(e Edge) bool { return !e.Resolved() }) {
		sid := b.scopeID(sc)
		for _, s := range sc.Stages() {
			b.flow = append(b.flow, link{from: sid + "_start", to: b.entry(s)})
		}
		for _, s := range sc.Stages() {
			b.flow = append(b.flow, link{from: b.exit(s), to: sid + "_end"})
		}
		return
	}
	for _, e := range all {
		l := link{from: b.source(e), to: b.target(e)}
		if e.Conditional {
			when := e.When.Value()
			if codes, ok := e.ExitCodes.Get(); ok {
				when = "exit " + codes.String() + ": " + when
			}
			l.label = condLabel(e.Index, when)
		}
		b.flow = append(b.flow, l)
	}
}

// entry is the node control enters s at: its own, or its nested scope's start.
func (b *builder) entry(s *spec.Stage) string {
	if s.Kind == spec.StageScope {
		return b.stageID(s) + "_start"
	}
	return b.stageID(s)
}

// exit is the node control leaves s from: its own, or its nested scope's end.
func (b *builder) exit(s *spec.Stage) string {
	if s.Kind == spec.StageScope {
		return b.stageID(s) + "_end"
	}
	return b.stageID(s)
}

func (b *builder) source(e Edge) string {
	switch {
	case e.From == nil:
		return b.scopeID(e.Scope) + "_start"
	case e.From.Kind == spec.StageScope:
		return b.stageID(e.From) + "_end"
	}
	return b.stageID(e.From)
}

func (b *builder) target(e Edge) string {
	switch {
	case e.IsEnd():
		return b.scopeID(e.Scope) + "_end"
	case e.To == nil:
		return b.missing[b.scopeID(e.Scope)+"\x00"+e.Target.Value()]
	case e.To.Kind == spec.StageScope:
		return b.stageID(e.To) + "_start"
	}
	return b.stageID(e.To)
}

// indent returns n levels of four spaces.
func indent(n int) string { return strings.Repeat("    ", n) }
