package validate

import (
	"slices"
	"testing"
)

func TestOSADistance(t *testing.T) {
	tests := []struct {
		a, b string
		want int
	}{
		{"modle", "model", 1}, //nolint:misspell // a deliberate typo
		{"workerRoel", "workerRole", 1},
		{"wrkerRole", "workerRole", 1},
		{"wokrRole", "workerRole", 2},
		{"abc", "abc", 0},
		{"", "abc", 3},
		{"abc", "", 3},
		{"héllo", "hello", 1},
		{"日本語", "日本", 1},
		{"ab", "ba", 1},
		{"ca", "abc", 3},
	}
	for _, tt := range tests {
		if got := osaDistance(tt.a, tt.b); got != tt.want {
			t.Errorf("osaDistance(%q, %q) = %d, want %d", tt.a, tt.b, got, tt.want)
		}
	}
}

func TestSuggest(t *testing.T) {
	tests := []struct {
		name       string
		word       string
		candidates []string
		want       []string
	}{
		{"transposition", "modle", []string{"model", "harness"}, []string{"model"}}, //nolint:misspell // a deliberate typo
		{"exact match is not a typo", "model", []string{"model"}, nil},
		{"short words allow one edit", "to", []string{"id"}, nil},
		{"short word one edit", "tpo", []string{"top", "tip2"}, []string{"top"}},
		{"long words allow two edits", "wokrRole", []string{"workerRole"}, []string{"workerRole"}},
		{"too far", "banana", []string{"workerRole"}, nil},
		{"ties return both sorted", "stat", []string{"stag", "star", "other"}, []string{"stag", "star"}},
		{"closest wins", "workrs", []string{"workers", "worker"}, []string{"workers"}},
		{"none", "x", nil, nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := suggest(tt.word, tt.candidates)
			if !slices.Equal(got, tt.want) {
				t.Errorf("suggest(%q, %v) = %v, want %v", tt.word, tt.candidates, got, tt.want)
			}
		})
	}
}

func TestDidYouMean(t *testing.T) {
	if got := didYouMean(nil); got != "" {
		t.Errorf("none = %q", got)
	}
	if got := didYouMean([]string{"a"}); got != `did you mean "a"?` {
		t.Errorf("one = %q", got)
	}
	if got := didYouMean([]string{"a", "b"}); got != `did you mean "a" or "b"?` {
		t.Errorf("two = %q", got)
	}
}
