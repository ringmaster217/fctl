// Package resolve computes the effective configuration of every worker,
// automation and scorer in a factory, with the source of every value.
//
// There are three cascades, outermost first:
//
//   - worker: factory.yaml (networkPolicy, hooks) -> workerDefaults -> workers/<name>/worker.md;
//   - automation (worker targets only): the resolved worker -> automations/<name>/automation.md;
//   - scorer: scorerDefaults -> scorers/<slug>/scorer.md (nothing comes from workerDefaults).
//
// The rules (SPEC §4, with common.schema.json for what §4 leaves out): an
// absent field inherits; null inherits on model, runner, networkPolicy,
// harness.type and harness.model; null clears harness.reasoningLevel and
// harness.auth, and so does reasoningLevel ""; harness.model "" is a value
// (the harness default); secrets, mcpServers and hooks replace and an empty
// list or map clears; networkPolicy {} is a value (deny all), never a clear;
// automation requiredRepos are added to the worker's; "model: X" means the
// default harness running X and replaces the whole inherited harness selection.
//
// Provenance is the position of the key (spec.Field.KeyPos) that supplied the
// value, plus the cascade level. Resolve must only be trusted on a factory
// with no error diagnostics, but it never panics on one that spec.Assemble
// returned. docs/resolution.md lists fctl's readings of ambiguous cases: model
// shorthand replaces the harness, a harness block merges by field, factory
// mcpServers are not inherited, and the networkPolicy parent of a worker is the
// factory top level.
package resolve
