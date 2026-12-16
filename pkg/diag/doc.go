// Package diag defines the diagnostic type, collector and renderers shared by
// every validation stage.
//
// Every problem fctl reports is a [Diagnostic] with a stable [Code] such as
// "blueprint.end-unreachable". Codes have the form <domain>.<kebab-name>, where
// the domain is one of tree, parse, schema, factory, worker, automation,
// runner, webhook, scorer, benchmark, blueprint, policy or xfctl.
//
// Each code is declared once in codes.go, together with its severity. Emitters
// pass a code and a message to a [Collector], which fills in the severity from
// the registry, so a code has the same severity wherever it is emitted. The
// registry is also what the fixture coverage gate (plan_m0.md T16) walks to
// check that every code has an invalid fixture.
package diag
