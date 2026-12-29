package harness

import "testing"

func TestDescriptorEffort(t *testing.T) {
	claude := Builtin.DescribeOrDefault(ClaudeCode)
	for in, want := range map[string]string{"": "", "high": "high", " Maximum ": "max", "minimal": "low"} {
		if got, err := claude.Effort(in); err != nil || got != want {
			t.Errorf("Effort(%q) = %q, %v; want %q", in, got, err, want)
		}
	}
	_, err := claude.Effort("none")
	if want := `reasoningLevel "none" is not a Claude Code effort level (low, medium, high, xhigh, max)`; err == nil || err.Error() != want {
		t.Errorf("got %v, want %s", err, want)
	}
}
