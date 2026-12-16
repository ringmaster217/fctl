// Package blueprint models a factory's blueprint graph: scopes, stages, ordered
// edges, gates and each stage's effective worker. fctl validate, fctl graph and
// the M2 engine all read this model, and Render draws it as Mermaid or
// Graphviz DOT for fctl graph. The SPEC §5.3 checks that report
// diagnostics live in pkg/validate, which owns the check registry; the graph
// algorithms they use (reachability, worker containment, prompt-file lookup)
// are here.
package blueprint
