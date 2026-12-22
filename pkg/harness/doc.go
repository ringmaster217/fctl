// Package harness defines the agent harness interface and the registry of
// harness types. Every agent harness sits behind Harness, so adding one later
// does not touch the engine: adapters register under their harness.type name
// and the engine looks them up in a Registry rather than importing one.
//
// The registry declares each supported type with its capabilities whether or
// not its adapter is linked in, so validation, resolution and fctl init (which
// only need the names) work in every binary and test. Claude Code is the only
// type in v1; its adapter lives in harness/claudecode and registers itself
// from cmd/fctl.
package harness
