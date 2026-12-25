package leaktest

import (
	"os"
	"strings"
	"testing"
)

// TestSecurityDocListsChannels keeps docs/security.md's channel table and
// the inventory the leak test checks the same.
func TestSecurityDocListsChannels(t *testing.T) {
	b, err := os.ReadFile("../../docs/security.md")
	if err != nil {
		t.Fatal(err)
	}
	doc := string(b)
	for _, ch := range Channels {
		if !strings.Contains(doc, "\n| "+ch+" |") {
			t.Errorf("docs/security.md has no row for the %q channel", ch)
		}
	}
}

// Every canary is found in every encoding, and in none of the others'.
func TestFind(t *testing.T) {
	cs := Canaries()
	for _, c := range cs {
		for enc, v := range Encodings(c.Value) {
			if f := Find([]byte("x "+v+" y"), cs); !strings.HasPrefix(f, c.Kind+" ") {
				t.Errorf("%s %s: found %q", c.Kind, enc, f)
			}
		}
	}
	if f := Find([]byte("[redacted:WORKER_API_KEY] and nothing else"), cs); f != "" {
		t.Errorf("found %q in masked text", f)
	}
	if len(Kinds()) != 8 {
		t.Errorf("kinds %v", Kinds())
	}
}
