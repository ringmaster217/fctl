package harness

import (
	"fmt"
	"slices"
	"strings"
	"sync"
)

// Capabilities is what a harness supports.
type Capabilities struct {
	Resume          bool `json:"resume"`
	MCPServers      bool `json:"mcpServers"`
	Skills          bool `json:"skills"`
	ReasoningLevels bool `json:"reasoningLevels"`
}

// Missing returns the names of the capabilities need asks for that c lacks.
func (c Capabilities) Missing(need Capabilities) []string {
	var out []string
	if need.Resume && !c.Resume {
		out = append(out, "session resume")
	}
	if need.MCPServers && !c.MCPServers {
		out = append(out, "MCP servers")
	}
	if need.Skills && !c.Skills {
		out = append(out, "skills")
	}
	if need.ReasoningLevels && !c.ReasoningLevels {
		out = append(out, "reasoning levels")
	}
	return out
}

// Descriptor declares a supported harness type.
type Descriptor struct {
	Type         string
	Capabilities Capabilities
	// PlatformHosts are the hosts the harness's sessions must reach to talk
	// to their model. Every network policy allows them (docs/network.md).
	PlatformHosts []string
}

// declared lists the harness types fctl supports. An adapter can only
// register a declared type, so the names validation accepts and the adapters
// the engine can run never drift apart.
var declared = []Descriptor{
	{
		Type:         ClaudeCode,
		Capabilities: Capabilities{Resume: true, MCPServers: true, Skills: true, ReasoningLevels: true},
		// docs/sandbox.md, "Platform hosts": the model API, with the
		// adapter's environment turning off every other kind of traffic.
		PlatformHosts: []string{"api.anthropic.com"},
	},
}

// Registry maps harness types to their descriptors and adapters.
type Registry struct {
	mu       sync.RWMutex
	descs    map[string]Descriptor
	adapters map[string]Harness
}

// NewRegistry returns a registry with every declared type and no adapters.
func NewRegistry() *Registry {
	r := &Registry{descs: map[string]Descriptor{}, adapters: map[string]Harness{}}
	for _, d := range declared {
		r.descs[d.Type] = d
	}
	return r
}

// Builtin is the process-wide registry. Known and KnownTypes read it.
var Builtin = NewRegistry()

// Register adds an adapter for its declared type, replacing any earlier one.
func (r *Registry) Register(h Harness) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	t := h.Type()
	if _, ok := r.descs[t]; !ok {
		return fmt.Errorf("harness: %q is not a declared harness type", t)
	}
	r.adapters[t] = h
	return nil
}

// Declare adds a type (tests use it for fake harnesses).
func (r *Registry) Declare(d Descriptor) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.descs[d.Type] = d
}

// Lookup returns the adapter for t. Its Start refuses, with ErrUnsupported
// and before anything runs, a request that needs a capability t's descriptor
// does not claim.
func (r *Registry) Lookup(t string) (Harness, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	if h, ok := r.adapters[t]; ok {
		return guarded{Harness: h, d: r.descs[t]}, nil
	}
	if _, ok := r.descs[t]; ok {
		return nil, fmt.Errorf("harness %q has no adapter in this build of fctl", t)
	}
	return nil, fmt.Errorf("unknown harness type %q (fctl supports %s)", t, strings.Join(r.Types(), ", "))
}

// Describe returns t's descriptor.
func (r *Registry) Describe(t string) (Descriptor, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	d, ok := r.descs[t]
	return d, ok
}

// Types returns the declared types, sorted.
func (r *Registry) Types() []string {
	var out []string
	for t := range r.descs {
		out = append(out, t)
	}
	slices.Sort(out)
	return out
}

// Check returns the capabilities need asks for that t lacks, or an error for
// an unknown type. Validation calls it; no diagnostic uses it yet because the
// only adapter supports everything.
func (r *Registry) Check(t string, need Capabilities) ([]string, error) {
	d, ok := r.Describe(t)
	if !ok {
		return nil, fmt.Errorf("unknown harness type %q", t)
	}
	return d.Capabilities.Missing(need), nil
}

// PlatformHosts returns t's platform hosts, or nil for an unknown type.
func (r *Registry) PlatformHosts(t string) []string {
	if t == "" {
		t = Default
	}
	d, ok := r.Describe(t)
	if !ok {
		return nil
	}
	return slices.Clone(d.PlatformHosts)
}

// Known reports whether t is a harness type fctl supports.
func Known(t string) bool {
	_, ok := Builtin.Describe(t)
	return ok
}

// KnownTypes returns the supported harness types, sorted.
func KnownTypes() []string { return Builtin.Types() }
