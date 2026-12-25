package blueprint

import (
	"encoding/json"
	"os"
	"testing"
)

func TestSharedWorkerRefMatchesSchema(t *testing.T) {
	b, err := os.ReadFile("../spec/schemas/0.2.0/common.schema.json")
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Defs struct {
			SharedWorkerRef struct {
				Pattern string `json:"pattern"`
			} `json:"sharedWorkerRef"`
		} `json:"$defs"`
	}
	if err := json.Unmarshal(b, &doc); err != nil {
		t.Fatal(err)
	}
	if got := sharedWorkerRef.String(); got != doc.Defs.SharedWorkerRef.Pattern {
		t.Errorf("pattern = %q, schema has %q", got, doc.Defs.SharedWorkerRef.Pattern)
	}
}
