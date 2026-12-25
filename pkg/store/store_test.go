package store

import (
	"strings"
	"testing"
)

// Mask covers every delivery of a blueprint run and leaves the original's
// deliveries alone when called on a shallow copy (redaction audit
// regression).
func TestMaskDeliveries(t *testing.T) {
	r := &Run{Task: "use s3cret", Deliveries: []StageDelivery{{Stage: "a", Delivery: Delivery{Report: "s3cret here", Note: "and s3cret"}}}}
	c := *r
	c.Mask(func(s string) string { return strings.ReplaceAll(s, "s3cret", "[x]") })
	if c.Task != "use [x]" || c.Deliveries[0].Delivery.Report != "[x] here" || c.Deliveries[0].Delivery.Note != "and [x]" {
		t.Errorf("masked %+v", c)
	}
	if r.Deliveries[0].Delivery.Report != "s3cret here" || r.Task != "use s3cret" {
		t.Errorf("the original changed: %+v", r)
	}
}
