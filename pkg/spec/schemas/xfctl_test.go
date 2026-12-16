package schemas

import "testing"

func TestLoadXFctl(t *testing.T) {
	set, err := LoadXFctl()
	if err != nil {
		t.Fatal(err)
	}
	for _, l := range XFctlLevels() {
		if set.Schema(l) == nil {
			t.Errorf("Schema(%s) is nil", l)
		}
	}
	again, _ := LoadXFctl()
	if again != set {
		t.Error("LoadXFctl compiled twice")
	}
	defer func() {
		if recover() == nil {
			t.Error("Schema(bogus) did not panic")
		}
	}()
	set.Schema("bogus")
}

func TestXFctlMinimal(t *testing.T) {
	set, err := LoadXFctl()
	if err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		level XFctlLevel
		doc   string
		ok    bool
	}{
		{XFctlFactory, `{}`, true},
		{XFctlFactory, `{"delivery":{"default":"pr"}}`, true},
		{XFctlFactory, `{"maxStageVisits":5}`, true},
		{XFctlFactory, `{"maxStageVisits":100000}`, true},
		{XFctlFactory, `{"maxStageVisits":5.0}`, true},
		{XFctlWorker, `{"delivery":"report"}`, true},
		{XFctlStage, `{"delivery":"report"}`, true},
		{XFctlWorker, `{"delivery":"anything"}`, true},
		{XFctlFactory, `{"delivery":"report"}`, false},
		{XFctlWorker, `{"delivery":{"default":"pr"}}`, false},
		{XFctlStage, `{"maxStageVisits":5}`, false},
		{XFctlFactory, `{"maxStageVisits":0}`, false},
		{XFctlFactory, `{"maxStageVisits":2.5}`, false},
		{XFctlFactory, `null`, false},
		{XFctlFactory, `{"bogus":1}`, false},
	}
	for _, tc := range cases {
		err := set.Schema(tc.level).Validate(decode(t, tc.doc))
		if (err == nil) != tc.ok {
			t.Errorf("%s %s: err = %v, want ok=%v", tc.level, tc.doc, err, tc.ok)
		}
	}
}

func TestXFctlLookup(t *testing.T) {
	set, err := LoadXFctl()
	if err != nil {
		t.Fatal(err)
	}
	rel := set.Relative(set.Schema(XFctlWorker).Location)
	if rel != "x-fctl.schema.json#/$defs/worker" {
		t.Fatalf("Relative = %q", rel)
	}
	if _, ok := set.Lookup(rel); !ok {
		t.Errorf("Lookup(%q) failed", rel)
	}
	if _, ok := set.Lookup("x-fctl.schema.json#/$defs/factory/properties/delivery"); !ok {
		t.Error("factory delivery subschema not indexed")
	}
}
