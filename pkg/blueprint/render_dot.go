package blueprint

import "strings"

// dotAttrs are the attributes after the label, by node kind.
var dotAttrs = map[nodeKind]string{
	kindStart:   "shape=oval",
	kindEnd:     "shape=oval",
	kindInline:  "shape=box, style=rounded",
	kindChild:   "shape=box, peripheries=2",
	kindImport:  "shape=component",
	kindScript:  "shape=box, style=\"rounded,dashed\"",
	kindGate:    "shape=note",
	kindMissing: "shape=box, style=dashed",
}

// dotText escapes each line and joins them with the two characters \n.
func dotText(lines []string) string {
	esc := make([]string, len(lines))
	for i, l := range lines {
		esc[i] = dotString(l)
	}
	return strings.Join(esc, `\n`)
}

// writeDOT prints d as a Graphviz digraph with one cluster per scope.
func writeDOT(d *diagram) string {
	var b strings.Builder
	b.WriteString("digraph blueprint {\n" + indent(1) + "rankdir=TB;\n")
	dotCluster(&b, d.root, 1)
	for _, l := range d.links {
		b.WriteString(indent(1) + l.from + " -> " + l.to)
		switch {
		case l.gate:
			b.WriteString(" [style=dotted, arrowhead=none]")
		case l.label != nil:
			b.WriteString(` [label="` + dotText(l.label) + `"]`)
		}
		b.WriteString(";\n")
	}
	b.WriteString("}\n")
	return b.String()
}

func dotCluster(b *strings.Builder, c *cluster, level int) {
	b.WriteString(indent(level) + "subgraph cluster_" + c.id + " {\n")
	b.WriteString(indent(level+1) + `label="` + dotString(c.title) + `";` + "\n")
	for _, it := range c.items {
		if it.cluster != nil {
			dotCluster(b, it.cluster, level+1)
			continue
		}
		n := it.node
		b.WriteString(indent(level+1) + n.id + ` [label="` + dotText(n.lines) + `", ` + dotAttrs[n.kind] + "];\n")
	}
	b.WriteString(indent(level) + "}\n")
}
