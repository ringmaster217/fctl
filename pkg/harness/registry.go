package harness

import (
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/ringmaster217/fctl/pkg/secrets"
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

// Descriptor declares a supported harness type: what it can do and what
// fctl has to know to sign it in, without depending on its adapter.
type Descriptor struct {
	Type string
	// Name is the harness's display name, and APIName the model service it
	// talks to, as messages use them.
	Name    string
	APIName string
	// Seat is what a user's plan is called: "your Claude seat".
	Seat         string
	Capabilities Capabilities
	// PlatformHosts are the hosts the harness's sessions must reach to talk
	// to their model. Every network policy allows them (docs/network.md).
	PlatformHosts []string
	// TokenSecret is the secret `fctl auth login` stores the harness's
	// token under, and TokenEnv the host variable harness.auth
	// {source: environment} reads it from.
	TokenSecret string
	TokenEnv    string
	// LoginSteps says how to get a token and store it, to follow "run " in
	// a message; LoginNext joins the two steps ("A", then "B").
	LoginSteps [2]string
	// TokenLifetime is how long a token lasts; zero when fctl cannot know.
	TokenLifetime time.Duration
	// Reserved reports whether a worker secret of this name would interfere
	// with the harness's sign-in or configuration.
	Reserved func(name string) bool
	// Efforts are the reasoningLevel values the harness takes, and
	// EffortAliases other spellings of them.
	Efforts       []string
	EffortAliases map[string]string
}

// Login says how to sign in: "run `a`, then `b`".
func (d Descriptor) Login() string {
	if d.LoginSteps[0] == "" {
		return "run " + d.LoginSteps[1]
	}
	return "run " + d.LoginSteps[0] + ", then " + d.LoginSteps[1]
}

// Renew is Login for a token that still works: "run `a` and `b`".
func (d Descriptor) Renew() string {
	if d.LoginSteps[0] == "" {
		return "run " + d.LoginSteps[1]
	}
	return "run " + d.LoginSteps[0] + " and " + d.LoginSteps[1]
}

// ReservedEnv reports whether a worker secret named name is reserved.
func (d Descriptor) ReservedEnv(name string) bool {
	return d.Reserved != nil && d.Reserved(name)
}

// Effort maps a reasoningLevel to the harness's value for it; "" stays "".
// A harness that declares no levels takes any value as written.
func (d Descriptor) Effort(level string) (string, error) {
	l := strings.ToLower(strings.TrimSpace(level))
	if l == "" || len(d.Efforts) == 0 {
		return l, nil
	}
	if a, ok := d.EffortAliases[l]; ok {
		return a, nil
	}
	if slices.Contains(d.Efforts, l) {
		return l, nil
	}
	return "", fmt.Errorf("reasoningLevel %q is not a %s effort level (%s)", level, d.Name, strings.Join(d.Efforts, ", "))
}

// copilotReserved reserves every COPILOT_* variable and the ones that would
// give Copilot CLI another GitHub token or host.
func copilotReserved(name string) bool {
	u := strings.ToUpper(name)
	return strings.HasPrefix(u, "COPILOT_") || u == "GH_TOKEN" || u == "GITHUB_TOKEN" || u == "GH_HOST"
}

// claudeReserved reserves every ANTHROPIC_* and CLAUDE_CODE_* variable, and
// CLAUDE_CONFIG_DIR.
func claudeReserved(name string) bool {
	u := strings.ToUpper(name)
	return strings.HasPrefix(u, "ANTHROPIC_") || strings.HasPrefix(u, "CLAUDE_CODE_") || u == "CLAUDE_CONFIG_DIR"
}

// declared lists the harness types fctl supports. An adapter can only
// register a declared type, so the names validation accepts and the adapters
// the engine can run never drift apart.
var declared = []Descriptor{
	{
		Type:         ClaudeCode,
		Name:         "Claude Code",
		APIName:      "Claude API",
		Seat:         "Claude",
		Capabilities: Capabilities{Resume: true, MCPServers: true, Skills: true, ReasoningLevels: true},
		// docs/sandbox.md, "Platform hosts": the model API, with the
		// adapter's environment turning off every other kind of traffic.
		PlatformHosts: []string{"api.anthropic.com"},
		TokenSecret:   secrets.ClaudeCodeToken,
		TokenEnv:      "CLAUDE_CODE_OAUTH_TOKEN",
		LoginSteps:    [2]string{"`claude setup-token`", "`fctl auth login`"},
		// Setup-tokens last a year.
		TokenLifetime: 365 * 24 * time.Hour,
		Reserved:      claudeReserved,
		Efforts:       []string{"low", "medium", "high", "xhigh", "max"},
		EffortAliases: map[string]string{"minimal": "low", "maximum": "max"},
	},
	{
		Type:         Copilot,
		Name:         "Copilot CLI",
		APIName:      "Copilot API",
		Seat:         "Copilot",
		Capabilities: Capabilities{Resume: true, MCPServers: true, Skills: true, ReasoningLevels: true},
		// The model host follows the seat's plan; a network policy has no
		// wildcards, so each is named (docs/network.md).
		PlatformHosts: []string{"api.github.com", "api.githubcopilot.com", "api.individual.githubcopilot.com",
			"api.business.githubcopilot.com", "api.enterprise.githubcopilot.com"},
		TokenSecret: secrets.CopilotToken,
		TokenEnv:    "COPILOT_GITHUB_TOKEN",
		LoginSteps:  [2]string{"", "`fctl auth login --harness copilot` with a fine-grained token that has the Copilot Requests permission"},
		Reserved:    copilotReserved,
		// Each model takes some of these; Copilot CLI refuses the others.
		Efforts:       []string{"none", "minimal", "low", "medium", "high", "xhigh", "max"},
		EffortAliases: map[string]string{"maximum": "max"},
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

// Declared returns every declared descriptor, sorted by type.
func (r *Registry) Declared() []Descriptor {
	var out []Descriptor
	for _, t := range r.Types() {
		if d, ok := r.Describe(t); ok {
			out = append(out, d)
		}
	}
	return out
}

// DescribeOrDefault returns t's descriptor, or the default harness's when t
// is "" or unknown.
func (r *Registry) DescribeOrDefault(t string) Descriptor {
	if d, ok := r.Describe(t); ok {
		return d
	}
	d, _ := r.Describe(Default)
	return d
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
