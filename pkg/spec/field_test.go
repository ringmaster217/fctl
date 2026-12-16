package spec

import (
	"reflect"
	"testing"

	"github.com/ringmaster217/fctl/pkg/diag"
)

func TestFieldStates(t *testing.T) {
	kp := diag.Pos{File: "f", Line: 1, Column: 1, Pointer: "/a"}
	vp := diag.Pos{File: "f", Line: 1, Column: 4, Pointer: "/a"}

	var zero Field[string]
	if !zero.IsAbsent() || !zero.IsZero() || zero.IsNull() || zero.IsSet() {
		t.Errorf("zero Field is not absent: %v", zero.State())
	}
	if zero.Pos() != (diag.Pos{}) || zero.KeyPos() != (diag.Pos{}) {
		t.Errorf("zero Field has positions: %v %v", zero.Pos(), zero.KeyPos())
	}

	tests := []struct {
		name   string
		f      Field[string]
		state  FieldState
		get    string
		getOK  bool
		or     string
		anyVal any
	}{
		{"absent", AbsentField[string](), FieldAbsent, "", false, "def", nil},
		{"null", NullField[string](kp, vp), FieldNull, "", false, "def", nil},
		{"set", FieldOf("v", kp, vp), FieldSet, "v", true, "v", "v"},
		{"set empty", FieldOf("", kp, vp), FieldSet, "", true, "", ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if tt.f.State() != tt.state {
				t.Errorf("State = %v, want %v", tt.f.State(), tt.state)
			}
			if v, ok := tt.f.Get(); v != tt.get || ok != tt.getOK {
				t.Errorf("Get = %q, %v", v, ok)
			}
			if tt.f.Value() != tt.get {
				t.Errorf("Value = %q", tt.f.Value())
			}
			if got := tt.f.Or("def"); got != tt.or {
				t.Errorf("Or = %q, want %q", got, tt.or)
			}
			if got := tt.f.AnyValue(); got != tt.anyVal {
				t.Errorf("AnyValue = %v, want %v", got, tt.anyVal)
			}
		})
	}

	null := NullField[string](kp, vp)
	if null.Pos() != vp || null.KeyPos() != kp {
		t.Errorf("null positions = %v, %v", null.Pos(), null.KeyPos())
	}
}

func TestFieldStateString(t *testing.T) {
	for s, want := range map[FieldState]string{FieldAbsent: "absent", FieldNull: "null", FieldSet: "set", 9: "unknown"} {
		if got := s.String(); got != want {
			t.Errorf("FieldState(%d) = %q, want %q", s, got, want)
		}
	}
}

func TestMap(t *testing.T) {
	m := Map[int]{{Key: "b", Value: 2}, {Key: "a", Value: 1}}
	if got := m.Keys(); !reflect.DeepEqual(got, []string{"b", "a"}) {
		t.Errorf("Keys = %v, want document order", got)
	}
	if v, ok := m.Get("a"); !ok || v != 1 {
		t.Errorf("Get(a) = %d, %v", v, ok)
	}
	if e, ok := m.Lookup("b"); !ok || e.Value != 2 {
		t.Errorf("Lookup(b) = %v, %v", e, ok)
	}
	if _, ok := m.Get("zz"); ok {
		t.Error("Get(zz) found a missing key")
	}
	var nilMap Map[int]
	if _, ok := nilMap.Get("a"); ok {
		t.Error("nil Map.Get found a key")
	}
	if got := nilMap.Keys(); len(got) != 0 {
		t.Errorf("nil Map.Keys = %v", got)
	}
}
