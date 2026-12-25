package blueprint

import "strings"

// mermaidShapes maps a node kind to the syntax around its quoted label.
var mermaidShapes = map[nodeKind][2]string{
	kindStart:   {`(["`, `"])`},
	kindEnd:     {`(["`, `"])`},
	kindInline:  {`("`, `")`},
	kindChild:   {`[["`, `"]]`},
	kindImport:  {`[/"`, `"/]`},
	kindScript:  {`[/"`, `"\]`},
	kindGate:    {`{{"`, `"}}`},
	kindMissing: {`["`, `"]`},
}

// mermaidText escapes each line and joins them with <br/>.
func mermaidText(lines []string) string {
	esc := make([]string, len(lines))
	for i, l := range lines {
		esc[i] = mermaidLine(l)
	}
	return strings.Join(esc, "<br/>")
}

// writeMermaid prints d as a Mermaid flowchart. Every node is declared inside
// its subgraph and every link comes after the root subgraph closes: Mermaid
// puts a node in the first subgraph that mentions it.
func writeMermaid(d *diagram) string {
	var b strings.Builder
	b.WriteString("flowchart TD\n")
	mermaidCluster(&b, d.root, 1)
	for _, l := range d.links {
		b.WriteString(indent(1) + l.from)
		switch {
		case l.gate:
			b.WriteString(" -.- ")
		case l.label != nil:
			b.WriteString(` -->|"` + mermaidText(l.label) + `"| `)
		default:
			b.WriteString(" --> ")
		}
		b.WriteString(l.to + "\n")
	}
	return b.String()
}

func mermaidCluster(b *strings.Builder, c *cluster, level int) {
	b.WriteString(indent(level) + "subgraph " + c.id + `["` + mermaidLine(c.title) + `"]` + "\n")
	for _, it := range c.items {
		if it.cluster != nil {
			mermaidCluster(b, it.cluster, level+1)
			continue
		}
		n := it.node
		sh := mermaidShapes[n.kind]
		b.WriteString(indent(level+1) + n.id + sh[0] + mermaidText(n.lines) + sh[1] + "\n")
	}
	b.WriteString(indent(level) + "end\n")
}
