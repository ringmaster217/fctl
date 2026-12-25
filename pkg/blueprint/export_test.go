package blueprint

// DiagramParts returns the node IDs, cluster IDs and link endpoints of g's
// diagram, in output order, for tests in package blueprint_test.
func DiagramParts(g *Graph) (nodes, clusters []string, links [][2]string, err error) {
	d, err := buildDiagram(g)
	if err != nil {
		return nil, nil, nil, err
	}
	var walk func(c *cluster)
	walk = func(c *cluster) {
		clusters = append(clusters, c.id)
		for _, it := range c.items {
			if it.cluster != nil {
				walk(it.cluster)
			} else {
				nodes = append(nodes, it.node.id)
			}
		}
	}
	walk(d.root)
	for _, l := range d.links {
		links = append(links, [2]string{l.from, l.to})
	}
	return nodes, clusters, links, nil
}
