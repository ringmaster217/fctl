package harness

import (
	"context"
	"slices"
	"strings"
	"testing"

	"github.com/ringmaster217/fctl/pkg/sandbox"
)

func TestKnown(t *testing.T) {
	if !Known("claude-code") {
		t.Error(`Known("claude-code") = false`)
	}
	for _, s := range []string{"codex", "", "Claude-Code"} {
		if Known(s) {
			t.Errorf("Known(%q) = true", s)
		}
	}
}

func TestKnownTypes(t *testing.T) {
	got := KnownTypes()
	if !slices.IsSorted(got) {
		t.Errorf("not sorted: %q", got)
	}
	if !slices.Contains(got, Default) {
		t.Errorf("%q lacks the default %q", got, Default)
	}
	got[0] = "mutated"
	if Known("mutated") || !Known(Default) {
		t.Error("mutating the returned slice changed the known set")
	}
}

type stub struct{ t string }

func (s stub) Type() string { return s.t }
func (stub) Prepare(context.Context, sandbox.Backend, string) (Install, error) {
	return Install{}, nil
}
func (stub) Start(context.Context, sandbox.Sandbox, SessionRequest) (Session, error) {
	return nil, nil
}

func TestRegistry(t *testing.T) {
	r := NewRegistry()
	if _, err := r.Lookup(ClaudeCode); err == nil || !strings.Contains(err.Error(), "no adapter") {
		t.Errorf("declared without adapter: %v", err)
	}
	if _, err := r.Lookup("codex"); err == nil || !strings.Contains(err.Error(), "unknown harness type") || !strings.Contains(err.Error(), ClaudeCode) {
		t.Errorf("unknown: %v", err)
	}
	if err := r.Register(stub{"codex"}); err == nil {
		t.Error("registered an undeclared type")
	}
	if err := r.Register(stub{ClaudeCode}); err != nil {
		t.Fatal(err)
	}
	h, err := r.Lookup(ClaudeCode)
	if err != nil || h.Type() != ClaudeCode {
		t.Errorf("lookup: %v %v", h, err)
	}
	r.Declare(Descriptor{Type: "fake", Capabilities: Capabilities{MCPServers: true}})
	if got := strings.Join(r.Types(), ","); got != "claude-code,copilot,fake" {
		t.Errorf("types %s", got)
	}
	missing, err := r.Check("fake", Capabilities{Resume: true, MCPServers: true, Skills: true, ReasoningLevels: true})
	if err != nil || strings.Join(missing, ",") != "session resume,skills,reasoning levels" {
		t.Errorf("check: %v %v", missing, err)
	}
	if missing, _ := r.Check(ClaudeCode, Capabilities{Resume: true, MCPServers: true, Skills: true, ReasoningLevels: true}); len(missing) != 0 {
		t.Errorf("claude-code lacks %v", missing)
	}
	if _, err := r.Check("nope", Capabilities{}); err == nil {
		t.Error("check of unknown type")
	}
	// Declaring in a private registry does not leak into Builtin.
	if Known("fake") {
		t.Error("Builtin sees a test declaration")
	}
}
