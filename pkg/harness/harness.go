package harness

import "slices"

// ClaudeCode is the Claude Code harness type, matching the schema's example name.
const ClaudeCode = "claude-code"

// Default is the harness that runs a bare model: "model: X" means Default running X (SPEC §4).
const Default = ClaudeCode

// known lists the supported harness types. M1 replaces it with the adapter
// registry; keep every other package going through Known and KnownTypes.
var known = []string{ClaudeCode}

// Known reports whether t is a harness type fctl supports.
func Known(t string) bool { return slices.Contains(known, t) }

// KnownTypes returns the supported harness types, sorted.
func KnownTypes() []string {
	out := slices.Clone(known)
	slices.Sort(out)
	return out
}
