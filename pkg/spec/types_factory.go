package spec

import "github.com/ringmaster217/fctl/pkg/diag"

// RepoRef names a repository attached to the factory (common requiredRepos
// item, also used by a hook source's repository).
type RepoRef struct {
	Pos       diag.Pos
	Owner     Field[string] `key:"owner"`
	Name      Field[string] `key:"name"`
	CodeForge Field[string] `key:"codeForge"`
	Ext       Extensions
}

// HarnessRole says which schema a Harness was validated against. The fields
// are the same; what may be absent or null differs.
type HarnessRole uint8

const (
	// HarnessDefault is workerDefaults.harness (common harnessDefault): Type
	// and Model are always set; Type is non-empty; Model may be "".
	HarnessDefault HarnessRole = iota + 1
	// HarnessOverride is a worker's or automation's harness (common
	// harnessOverride): any subset of keys; Type, Model, ReasoningLevel and
	// Auth may be null.
	HarnessOverride
	// HarnessVariant is a benchmark configuration's harness: Type and Model
	// are set and non-empty, Auth is optional, ReasoningLevel never appears.
	HarnessVariant
)

// Harness selects an explicit agent harness (common harnessCommon).
type Harness struct {
	Pos            diag.Pos
	Role           HarnessRole
	Type           Field[string]      `key:"type"`           // null inherits
	Model          Field[string]      `key:"model"`          // null inherits; "" defers to the harness default
	ReasoningLevel Field[string]      `key:"reasoningLevel"` // null or "" clears
	Auth           Field[HarnessAuth] `key:"auth"`           // null clears
	Ext            Extensions
}

// HarnessAuth is where harness credentials come from (common harnessAuth).
type HarnessAuth struct {
	Pos        diag.Pos
	Source     Field[string] `key:"source"` // "secret" or "environment"
	SecretName Field[string] `key:"secretName"`
	Ext        Extensions
}

// MCPServer is one MCP server (common mcpServerEntry): command (stdio) or url.
type MCPServer struct {
	Pos     diag.Pos
	Command Field[string]             `key:"command"`
	Args    Field[[]Field[string]]    `key:"args"`
	Env     Field[Map[Field[string]]] `key:"env"`
	URL     Field[string]             `key:"url"`
	Headers Field[Map[Field[string]]] `key:"headers"`
	Ext     Extensions
}

// NetworkPolicy is an outbound egress policy (common networkPolicy). A set
// policy with no hosts ({}) denies all non-platform egress.
type NetworkPolicy struct {
	Pos          diag.Pos
	AllowedHosts Field[[]Field[string]] `key:"allowedHosts"`
	DeniedHosts  Field[[]Field[string]] `key:"deniedHosts"`
	Ext          Extensions
}

// HookSource is one hook source (common hookSource).
type HookSource struct {
	Pos           diag.Pos
	Format        Field[string]  `key:"format"`
	Path          Field[string]  `key:"path"`
	Repository    Field[RepoRef] `key:"repository"`
	Strict        Field[bool]    `key:"strict"`        // default false
	OnAsk         Field[string]  `key:"onAsk"`         // default "deny"
	AllowDeferred Field[bool]    `key:"allowDeferred"` // default false
	Ext           Extensions
}

// Manifest is factory.yaml.
type Manifest struct {
	Path           string // "factory.yaml"
	Pos            diag.Pos
	SchemaVersion  Field[string]          `key:"schemaVersion"`
	Name           Field[string]          `key:"name"`
	Description    Field[string]          `key:"description"` // optionalText: null means omitted
	CodeForges     Field[[]Field[string]] `key:"codeForges"`
	Repositories   Field[[]Repository]    `key:"repositories"`
	Secrets        Field[[]Field[string]] `key:"secrets"`
	MCPServers     Field[Map[MCPServer]]  `key:"mcpServers"`
	Hooks          Field[[]HookSource]    `key:"hooks"`
	NetworkPolicy  Field[NetworkPolicy]   `key:"networkPolicy"`
	CloudProviders Field[CloudProviders]  `key:"cloudProviders"`
	Integrations   Field[[]Integration]   `key:"integrations"`
	WorkerDefaults Field[WorkerDefaults]  `key:"workerDefaults"`
	ScorerDefaults Field[ScorerDefaults]  `key:"scorerDefaults"`
	Blueprint      Field[Blueprint]       `key:"blueprint"`
	Ext            Extensions
}

// Repository is one entry of factory.yaml repositories.
type Repository struct {
	Pos       diag.Pos
	Owner     Field[string] `key:"owner"`
	Name      Field[string] `key:"name"`
	CodeForge Field[string] `key:"codeForge"`
	Deferred  Field[bool]   `key:"deferred"` // default false
	Ext       Extensions
}

// Integration is one entry of factory.yaml integrations.
type Integration struct {
	Pos  diag.Pos
	Type Field[string] `key:"type"`
	Ext  Extensions
}

// CloudProviders is factory.yaml cloudProviders.
type CloudProviders struct {
	Pos diag.Pos
	GCP Field[GCPProvider] `key:"gcp"`
	AWS Field[AWSProvider] `key:"aws"`
	Ext Extensions
}

// GCPProvider is cloudProviders.gcp.
type GCPProvider struct {
	Pos                                  diag.Pos
	ProjectNumber                        Field[string] `key:"projectNumber"`
	ServiceAccountEmail                  Field[string] `key:"serviceAccountEmail"`
	WorkloadIdentityFederationPoolID     Field[string] `key:"workloadIdentityFederationPoolId"`
	WorkloadIdentityFederationProviderID Field[string] `key:"workloadIdentityFederationProviderId"`
	Ext                                  Extensions
}

// AWSProvider is cloudProviders.aws.
type AWSProvider struct {
	Pos     diag.Pos
	RoleARN Field[string] `key:"roleArn"`
	Ext     Extensions
}

// WorkerDefaults is factory.yaml workerDefaults, the top of the worker cascade.
type WorkerDefaults struct {
	Pos        diag.Pos
	Model      Field[string]          `key:"model"`   // modelDefault: never null
	Harness    Field[Harness]         `key:"harness"` // Role HarnessDefault
	Runner     Field[string]          `key:"runner"`  // null inherits (nothing above it)
	Secrets    Field[[]Field[string]] `key:"secrets"`
	MCPServers Field[Map[MCPServer]]  `key:"mcpServers"`
	Hooks      Field[[]HookSource]    `key:"hooks"`
	Ext        Extensions
}

// ScorerDefaults is factory.yaml scorerDefaults, the top of the scorer cascade.
type ScorerDefaults struct {
	Pos        diag.Pos
	Model      Field[string]          `key:"model"`
	Runner     Field[string]          `key:"runner"`
	Secrets    Field[[]Field[string]] `key:"secrets"`
	MCPServers Field[Map[MCPServer]]  `key:"mcpServers"`
	Ext        Extensions
}
