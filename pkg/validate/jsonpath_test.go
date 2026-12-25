package validate

import (
	"encoding/json"
	"math/big"
	"testing"
)

func TestPointer(t *testing.T) {
	tests := []struct {
		tokens []string
		want   string
	}{
		{nil, ""},
		{[]string{"a"}, "/a"},
		{[]string{"a/b", "c~d", "0"}, "/a~1b/c~0d/0"},
	}
	for _, tt := range tests {
		if got := pointer(tt.tokens); got != tt.want {
			t.Errorf("pointer(%q) = %q, want %q", tt.tokens, got, tt.want)
		}
	}
}

func TestDisplayPath(t *testing.T) {
	root := map[string]any{
		"blueprint":  map[string]any{"stages": map[string]any{"triage": map[string]any{"to": []any{"a", map[string]any{"stage": "b"}}}}},
		"mcpServers": map[string]any{"my server": map[string]any{"url": "x"}},
		"repos":      []any{"a", "b"},
	}
	tests := []struct {
		tokens []string
		want   string
	}{
		{nil, ""},
		{[]string{"blueprint", "stages", "triage", "to", "1", "stage"}, "blueprint.stages.triage.to[1].stage"},
		{[]string{"mcpServers", "my server", "url"}, `mcpServers["my server"].url`},
		{[]string{"repos", "1"}, "repos[1]"},
		{[]string{"a/b"}, `["a/b"]`},
	}
	for _, tt := range tests {
		if got := displayPath(root, tt.tokens); got != tt.want {
			t.Errorf("displayPath(%q) = %q, want %q", tt.tokens, got, tt.want)
		}
	}
}

func TestValueAt(t *testing.T) {
	root := map[string]any{"a": []any{"x", map[string]any{"b": "y"}}}
	if v, ok := valueAt(root, []string{"a", "1", "b"}); !ok || v != "y" {
		t.Errorf("valueAt = %v, %v", v, ok)
	}
	for _, bad := range [][]string{{"z"}, {"a", "9"}, {"a", "x"}, {"a", "0", "b"}} {
		if _, ok := valueAt(root, bad); ok {
			t.Errorf("valueAt(%v) found a value", bad)
		}
	}
}

func TestDescribeAndLists(t *testing.T) {
	long := ""
	for range 70 {
		long += "x"
	}
	tests := []struct{ got, want string }{
		{describeValue("hi"), `the string "hi"`},
		{describeValue(long), `the string "` + long[:60] + `"…`},
		{describeValue(json.Number("1.5")), "the number 1.5"},
		{describeValue(true), "the boolean true"},
		{describeValue(nil), "null"},
		{describeValue([]any{}), "a list"},
		{describeValue(map[string]any{}), "a mapping"},
		{wantList([]string{"null", "string"}), "a string or null"},
		{wantList([]string{"string", "array"}), "a string or a list"},
		{wantList([]string{"integer"}), "a whole number"},
		{orList([]string{"a", "b", "c"}), "a, b or c"},
		{andList([]string{"a", "b"}), "a and b"},
		{andList([]string{"a"}), "a"},
		{ratString(big.NewRat(1, 1)), "1"},
		{ratString(big.NewRat(3, 2)), "1.5"},
		{ratString(big.NewRat(1, 3)), "0.3333333333"},
	}
	for _, tt := range tests {
		if tt.got != tt.want {
			t.Errorf("got %q, want %q", tt.got, tt.want)
		}
	}
}

func TestSplitPointerRoundTrip(t *testing.T) {
	for _, p := range []string{"", "/x-fctl", "/blueprint/stages/a~1b/x-fctl", "/a~0b", "/a~01b"} {
		if got := pointer(splitPointer(p)); got != p {
			t.Errorf("pointer(splitPointer(%q)) = %q", p, got)
		}
	}
	if got := splitPointer(""); got != nil {
		t.Errorf("splitPointer(\"\") = %v, want nil", got)
	}
}
