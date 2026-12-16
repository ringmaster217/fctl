package diag

import (
	"slices"
	"strings"
	"testing"
)

// Codes defined here exist only in this package's test binary, so they never
// reach the fixture coverage gate.
var (
	testErrA  = define("test.error-a", Error, "an error used in tests")
	testErrB  = define("test.error-b", Error, "another error used in tests")
	testWarnA = define("test.warning-a", Warning, "a warning used in tests")
)

func mustPanic(t *testing.T, want string, f func()) {
	t.Helper()
	defer func() {
		t.Helper()
		r := recover()
		if r == nil {
			t.Fatalf("expected panic containing %q", want)
		}
		if msg, _ := r.(string); !strings.Contains(msg, want) {
			t.Fatalf("panic %v does not contain %q", r, want)
		}
	}()
	f()
}

func TestRegistryEntriesAreWellFormed(t *testing.T) {
	infos := Codes()
	if len(infos) == 0 {
		t.Fatal("registry is empty")
	}
	for _, info := range infos {
		if !codePattern.MatchString(string(info.Code)) {
			t.Errorf("code %q is malformed", info.Code)
		}
		if info.Severity != Error && info.Severity != Warning {
			t.Errorf("code %q has invalid severity %v", info.Code, info.Severity)
		}
		if strings.TrimSpace(info.Summary) == "" {
			t.Errorf("code %q has no summary", info.Code)
		}
		if got, ok := Lookup(info.Code); !ok || got != info {
			t.Errorf("Lookup(%q) = %v, %v; want %v", info.Code, got, ok, info)
		}
	}
	if !slices.IsSortedFunc(infos, func(a, b CodeInfo) int { return strings.Compare(string(a.Code), string(b.Code)) }) {
		t.Error("Codes() is not sorted by code")
	}
}

func TestLookupUnknown(t *testing.T) {
	if _, ok := Lookup("nope.not-registered"); ok {
		t.Fatal("Lookup found an unregistered code")
	}
}

func TestDefineRejectsBadInput(t *testing.T) {
	tests := []struct {
		name    string
		code    string
		sev     Severity
		summary string
		want    string
	}{
		{"duplicate", "test.error-a", Error, "x", "duplicate"},
		{"no domain", "nodomain", Error, "x", "malformed"},
		{"uppercase", "test.Bad-Name", Error, "x", "malformed"},
		{"underscore", "test.bad_name", Error, "x", "malformed"},
		{"trailing dash", "test.bad-", Error, "x", "malformed"},
		{"two dots", "test.a.b", Error, "x", "malformed"},
		{"bad severity", "test.zero-severity", 0, "x", "invalid severity"},
		{"empty summary", "test.no-summary", Error, " ", "no summary"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			mustPanic(t, tt.want, func() { define(tt.code, tt.sev, tt.summary) })
		})
	}
}
