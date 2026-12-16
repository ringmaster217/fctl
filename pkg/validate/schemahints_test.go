package validate

import (
	"strings"
	"testing"
)

// TestSchemaHintKeysExist catches drift after scripts/sync-schemas.sh: every
// key must still name a location in the schemas.
func TestSchemaHintKeysExist(t *testing.T) {
	set := mustSet(t)
	for key := range schemaHints {
		if _, ok := set.Lookup(key); ok {
			continue
		}
		if _, ok := set.Lookup(key + "/0"); ok { // a oneOf or anyOf array
			continue
		}
		if parent, ok := strings.CutSuffix(key, "/properties"); ok {
			if sch, ok := set.Lookup(parent); ok && len(sch.Properties) > 0 {
				continue
			}
		}
		t.Errorf("hint key %q does not name a schema location", key)
	}
}

func TestTableHint(t *testing.T) {
	tests := []struct {
		loc  string
		want bool
	}{
		{"scorer.schema.json#", false},
		{"scorer.schema.json#/properties/name", false},
		{"scorer.schema.json#/oneOf", true},
		{"scorer.schema.json#/oneOf/0/not", true},
		{"scorer.schema.json#/oneOfX", false},
		{"runner.schema.json#/allOf/1/then/properties/platform", true},
	}
	for _, tt := range tests {
		if got := tableHint(tt.loc) != ""; got != tt.want {
			t.Errorf("tableHint(%q) found=%v, want %v", tt.loc, got, tt.want)
		}
	}
}
