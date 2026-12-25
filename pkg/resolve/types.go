package resolve

import "github.com/ringmaster217/fctl/pkg/diag"

// Level is the cascade level a value came from.
type Level string

// The cascade levels.
const (
	LevelFactory        Level = "factory"        // top level of factory.yaml (networkPolicy, hooks, repositories) and skills/**
	LevelWorkerDefaults Level = "workerDefaults" // factory.yaml workerDefaults
	LevelWorker         Level = "worker"         // workers/<name>/worker.md (and workers/<name>/skills/**)
	LevelAutomation     Level = "automation"     // automations/<name>/automation.md
	LevelScorerDefaults Level = "scorerDefaults" // factory.yaml scorerDefaults
	LevelScorer         Level = "scorer"         // scorers/<slug>/scorer.md
	LevelDefault        Level = "default"        // a spec default applied because nothing was written (automation target = the foreman)
)

// State says whether an effective value exists.
type State uint8

// The states of an effective value.
const (
	Unset   State = iota // no level supplied a value; Source is zero
	Set                  // Value holds the effective value
	Cleared              // a level explicitly cleared the value (null, "" or an empty list or map)
)

// Source is where an effective value was written.
type Source struct {
	Level Level `json:"level"`
	diag.Pos
	// Shorthand marks values implied by "model: <id>" (SPEC §4): the default
	// harness type, the model, and any inherited reasoningLevel or auth it cleared.
	Shorthand bool `json:"shorthand,omitempty"`
}

// Value is one effective setting.
type Value[T any] struct {
	State  State
	Value  T      // meaningful only when State == Set
	Source Source // zero when State == Unset
}

// HarnessAuth is harness.auth.
type HarnessAuth struct {
	Source     string `json:"source"`
	SecretName string `json:"secretName,omitempty"`
}

// MCPServer is one MCP server, in document order.
type MCPServer struct {
	Name    string            `json:"name"`
	Command string            `json:"command,omitempty"`
	Args    []string          `json:"args,omitempty"`
	Env     map[string]string `json:"env,omitempty"`
	URL     string            `json:"url,omitempty"`
	Headers map[string]string `json:"headers,omitempty"`
}

// NetworkPolicy is an egress policy. The zero value is {} (deny all).
type NetworkPolicy struct {
	AllowedHosts []string `json:"allowedHosts,omitempty"`
	DeniedHosts  []string `json:"deniedHosts,omitempty"`
}

// RepoRef names a factory repository as a requiredRepos entry or hook wrote it.
type RepoRef struct {
	Owner     string `json:"owner"`
	Name      string `json:"name"`
	CodeForge string `json:"codeForge,omitempty"` // as written; "" when omitted
}

// Hook is one hook source with schema defaults applied.
type Hook struct {
	Format        string   `json:"format"`
	Path          string   `json:"path"`
	Repository    *RepoRef `json:"repository,omitempty"`
	Strict        bool     `json:"strict"`        // default false
	OnAsk         string   `json:"onAsk"`         // default "deny"
	AllowDeferred bool     `json:"allowDeferred"` // default false
}

// Harness is the effective harness selection. For workers and worker-target
// automations in a valid factory, Type and Model are always Set (workerDefaults
// must declare model or harness{type, model}). Model may be Set to "", meaning
// the harness environment's default model.
type Harness struct {
	Type           Value[string]      `json:"type"`
	Model          Value[string]      `json:"model"`
	ReasoningLevel Value[string]      `json:"reasoningLevel"`
	Auth           Value[HarnessAuth] `json:"auth"`
}

// RequiredRepo is one requiredRepos entry with where it was written.
type RequiredRepo struct {
	RepoRef
	Source Source `json:"source"`
}

// Repository is one repository prepared for a run.
type Repository struct {
	Owner      string   `json:"owner"`
	Name       string   `json:"name"`
	CodeForge  string   `json:"codeForge,omitempty"` // effective forge; "" when unknown
	Deferred   bool     `json:"deferred"`
	Declared   Source   `json:"declared"`             // the repositories entry (LevelFactory)
	RequiredBy []Source `json:"requiredBy,omitempty"` // requiredRepos entries that matched it: worker's first, then the automation's
}

// Skill is one skill a worker sees.
type Skill struct {
	Name    string   `json:"name"`
	Source  Source   `json:"source"`            // LevelWorker or LevelFactory; File is the SKILL.md path, Line 0
	Shadows []Source `json:"shadows,omitempty"` // skills with the same name it hides
}

// Config is the effective configuration of a worker or a worker-target automation.
type Config struct {
	Harness       Harness              `json:"harness"`
	Runner        Value[string]        `json:"runner"`
	Secrets       Value[[]string]      `json:"secrets"`
	MCPServers    Value[[]MCPServer]   `json:"mcpServers"`
	NetworkPolicy Value[NetworkPolicy] `json:"networkPolicy"`
	Hooks         Value[[]Hook]        `json:"hooks"`        // the worker's own list (worker or workerDefaults)
	FactoryHooks  Value[[]Hook]        `json:"factoryHooks"` // factory.yaml hooks, appended after Hooks
	RequiredRepos []RequiredRepo       `json:"requiredRepos"`
	Repositories  []Repository         `json:"repositories"`
	Skills        []Skill              `json:"skills"`
}

// ScorerConfig is the effective configuration of a scorer.
type ScorerConfig struct {
	Model      Value[string]      `json:"model"`
	Runner     Value[string]      `json:"runner"`
	Secrets    Value[[]string]    `json:"secrets"`
	MCPServers Value[[]MCPServer] `json:"mcpServers"`
}

// Worker is one resolved worker.
type Worker struct {
	Name    string `json:"name"`
	Path    string `json:"path"`
	Role    string `json:"role"`              // spec.Worker.Role()
	Extends string `json:"extends,omitempty"` // shared base, not resolved (fctl v1 rejects extends): Config holds local and factory values only
	Config  Config `json:"config"`
}

// TargetKind is what an automation dispatches to.
type TargetKind string

// The automation target kinds.
const (
	TargetWorker TargetKind = "worker"
	TargetStage  TargetKind = "stage"
)

// Target is an automation's dispatch target.
type Target struct {
	Kind        TargetKind `json:"kind"`
	Name        string     `json:"name"`                  // worker or stage name; "" when the default foreman cannot be determined
	Source      Source     `json:"source"`                // the worker or stage key; LevelDefault (the foreman's workerRole key) when worker is omitted; zero when unknown
	StageWorker string     `json:"stageWorker,omitempty"` // stage targets: the stage's worker when the inline graph knows it
}

// Automation is one resolved automation.
type Automation struct {
	Name    string  `json:"name"`
	Path    string  `json:"path"`
	Enabled bool    `json:"enabled"` // enabled, default true
	Target  Target  `json:"target"`
	Config  *Config `json:"config,omitempty"` // nil for stage targets and for worker targets that do not resolve
}

// Scorer is one resolved scorer.
type Scorer struct {
	Slug   string       `json:"slug"`
	Name   string       `json:"name"`
	Path   string       `json:"path"`
	Config ScorerConfig `json:"config"`
}

// Resolution is the effective configuration of every worker, automation and scorer.
type Resolution struct {
	Workers     []*Worker     `json:"workers"`     // path order
	Automations []*Automation `json:"automations"` // path order
	Scorers     []*Scorer     `json:"scorers"`     // path order
}

// Worker returns the worker with the given directory name.
func (r *Resolution) Worker(name string) (*Worker, bool) {
	for _, w := range r.Workers {
		if w.Name == name {
			return w, true
		}
	}
	return nil, false
}

// Foreman returns the factory's only foreman (workerRole foreman). It returns
// false when there is none or more than one.
func (r *Resolution) Foreman() (*Worker, bool) {
	var found *Worker
	for _, w := range r.Workers {
		if w.Role != "foreman" {
			continue
		}
		if found != nil {
			return nil, false
		}
		found = w
	}
	return found, found != nil
}

// Automation returns the automation with the given directory name.
func (r *Resolution) Automation(name string) (*Automation, bool) {
	for _, a := range r.Automations {
		if a.Name == name {
			return a, true
		}
	}
	return nil, false
}

// Scorer returns the scorer in the directory slug.
func (r *Resolution) Scorer(slug string) (*Scorer, bool) {
	for _, s := range r.Scorers {
		if s.Slug == slug {
			return s, true
		}
	}
	return nil, false
}
