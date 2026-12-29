package harness

import (
	"encoding/json"
	"strings"
)

// Helpers adapters share for reporting what an agent did.

// summaryLen bounds a tool call's input or output summary.
const summaryLen = 200

// Summary shortens s for a tool call's input or output.
func Summary(s string) string {
	s = strings.TrimSpace(s)
	if len(s) <= summaryLen {
		return s
	}
	return s[:summaryLen] + "…"
}

// InputSummary returns the part of a tool's JSON input a person wants to see.
func InputSummary(raw json.RawMessage) string {
	var m map[string]any
	if json.Unmarshal(raw, &m) == nil {
		for _, k := range []string{"command", "file_path", "path", "pattern", "url", "query", "description", "prompt"} {
			if v, ok := m[k].(string); ok && v != "" {
				return Summary(v)
			}
		}
	}
	return Summary(string(raw))
}

// Tail keeps the last Max bytes written, for a process's stderr.
type Tail struct {
	Max int
	b   []byte
}

// Write implements io.Writer.
func (t *Tail) Write(p []byte) (int, error) {
	t.b = append(t.b, p...)
	if len(t.b) > t.Max {
		t.b = t.b[len(t.b)-t.Max:]
	}
	return len(p), nil
}

// String returns what is kept.
func (t *Tail) String() string { return string(t.b) }
