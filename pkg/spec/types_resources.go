package spec

import "github.com/ringmaster217/fctl/pkg/diag"

// Worker is workers/<name>/worker.md.
type Worker struct {
	Name          string                  // directory name (identity)
	Path          string                  // slash-separated, relative to the root
	Pos           diag.Pos                // the frontmatter mapping
	Body          string                  // the prompt (raw Markdown, LF line endings)
	BodyPos       diag.Pos                // line the body starts on, column 1
	Extends       Field[string]           `key:"extends"`
	Params        Field[Map[PromptParam]] `key:"params"`
	Description   Field[string]           `key:"description"`
	WorkerRole    Field[string]           `key:"workerRole"`  // null or absent means custom
	SpawnableBy   Field[[]Field[string]]  `key:"spawnableBy"` // absent: foreman only; []: none
	Model         Field[string]           `key:"model"`
	Harness       Field[Harness]          `key:"harness"` // Role HarnessOverride
	Runner        Field[string]           `key:"runner"`
	Secrets       Field[[]Field[string]]  `key:"secrets"`
	MCPServers    Field[Map[MCPServer]]   `key:"mcpServers"`
	RequiredRepos Field[[]RepoRef]        `key:"requiredRepos"`
	Hooks         Field[[]HookSource]     `key:"hooks"`
	NetworkPolicy Field[NetworkPolicy]    `key:"networkPolicy"`
	Ext           Extensions
}

// Role returns workerRole, or "custom" when it is absent or null. (Inheriting
// a role from a shared worker is out of scope: fctl v1 rejects extends.)
func (w *Worker) Role() string { return w.WorkerRole.Or("custom") }

// IsForeman reports whether Role is "foreman".
func (w *Worker) IsForeman() bool { return w.Role() == "foreman" }

// Automation is automations/<name>/automation.md.
type Automation struct {
	Name          string
	Path          string
	Pos           diag.Pos
	BodyPos       diag.Pos
	Body          string                 // the run prompt
	DisplayName   Field[string]          `key:"displayName"`
	Enabled       Field[bool]            `key:"enabled"` // default true
	Worker        Field[string]          `key:"worker"`  // absent: the foreman
	Stage         Field[string]          `key:"stage"`
	Model         Field[string]          `key:"model"`
	Harness       Field[Harness]         `key:"harness"` // Role HarnessOverride
	Runner        Field[string]          `key:"runner"`
	Secrets       Field[[]Field[string]] `key:"secrets"`
	MCPServers    Field[Map[MCPServer]]  `key:"mcpServers"`
	RequiredRepos Field[[]RepoRef]       `key:"requiredRepos"` // added to the worker's
	Triggers      Field[[]Trigger]       `key:"triggers"`
	Ext           Extensions
}

// Trigger is one automation trigger.
type Trigger struct {
	Pos      diag.Pos
	Provider Field[string]         `key:"provider"`
	Event    Field[string]         `key:"event"`
	Filter   Field[map[string]any] `key:"filter"` // free-form JSON value; x-* keys here are filter data
	Schedule Field[Schedule]       `key:"schedule"`
	Ext      Extensions
}

// Schedule is a trigger's inline cron schedule.
type Schedule struct {
	Pos  diag.Pos
	Name Field[string] `key:"name"` // optionalText: null means omitted
	Cron Field[string] `key:"cron"`
	Ext  Extensions
}

// Runner is runners/<name>.yaml.
type Runner struct {
	Name          string
	Path          string
	Pos           diag.Pos
	Description   Field[string]          `key:"description"`
	SetupCommands Field[[]Field[string]] `key:"setupCommands"` // items may be null
	InstanceShape Field[InstanceShape]   `key:"instanceShape"`
	Capabilities  Field[Capabilities]    `key:"capabilities"`
	Platform      Field[Platform]        `key:"platform"`
	Ext           Extensions
}

// OS returns platform.os, or "linux" when it is absent.
func (r *Runner) OS() string { return r.Platform.Value().OS.Or("linux") }

// InstanceShape is a runner's requested compute size.
type InstanceShape struct {
	Pos      diag.Pos
	VCPUs    Field[int64] `key:"vcpus"`
	MemoryGB Field[int64] `key:"memoryGb"`
	Ext      Extensions
}

// Capabilities is a runner's optional sandbox capabilities.
type Capabilities struct {
	Pos         diag.Pos
	ComputerUse Field[bool] `key:"computerUse"` // default false
	Ext         Extensions
}

// Platform is a runner's target platform.
type Platform struct {
	Pos   diag.Pos
	OS    Field[string]        `key:"os"` // default "linux"
	Arch  Field[string]        `key:"arch"`
	Linux Field[LinuxPlatform] `key:"linux"`
	Mac   Field[MacPlatform]   `key:"mac"`
	Ext   Extensions
}

// LinuxPlatform is platform.linux.
type LinuxPlatform struct {
	Pos                          diag.Pos
	DockerImage                  Field[string] `key:"dockerImage"`
	RegistryCredentialSecretName Field[string] `key:"registryCredentialSecretName"`
	Ext                          Extensions
}

// MacPlatform is platform.mac.
type MacPlatform struct {
	Pos     diag.Pos
	Version Field[string] `key:"version"`
	Ext     Extensions
}

// Webhook is webhooks/<name>.yaml.
type Webhook struct {
	Name             string
	Path             string
	Pos              diag.Pos
	AuthMode         Field[string] `key:"authMode"` // default "token"
	SignatureScheme  Field[string] `key:"signatureScheme"`
	SecretName       Field[string] `key:"secretName"`
	DeliveryIDHeader Field[string] `key:"deliveryIdHeader"`
	Enabled          Field[bool]   `key:"enabled"` // default true
	Ext              Extensions
}

// TargetKind is what a scorer or benchmark suite evaluates.
type TargetKind uint8

const (
	// TargetWorker is a scorer's workers list or a suite's worker.
	TargetWorker TargetKind = iota + 1
	// TargetStage is a scorer's stages list or a suite's stage.
	TargetStage
	// TargetTask is scopeMode: task.
	TargetTask
)

// Scorer is scorers/<slug>/scorer.md.
type Scorer struct {
	Slug         string // the directory name; identity is Name
	Path         string
	Pos          diag.Pos
	BodyPos      diag.Pos
	Body         string                 // the rubric
	Name         Field[string]          `key:"name"`
	Description  Field[string]          `key:"description"`
	Workers      Field[[]Field[string]] `key:"workers"`
	Stages       Field[[]Field[string]] `key:"stages"`
	ScopeMode    Field[string]          `key:"scopeMode"`
	Output       Field[string]          `key:"output"` // default "classification"
	Labels       Field[[]Label]         `key:"labels"`
	PassingScore Field[float64]         `key:"passingScore"`
	SamplingRate Field[float64]         `key:"samplingRate"` // default 100
	Model        Field[string]          `key:"model"`
	Runner       Field[string]          `key:"runner"`
	Secrets      Field[[]Field[string]] `key:"secrets"`
	MCPServers   Field[Map[MCPServer]]  `key:"mcpServers"`
	Ext          Extensions
}

// Target returns which of workers, stages or scopeMode is set. The schema
// guarantees exactly one.
func (s *Scorer) Target() TargetKind {
	switch {
	case s.Workers.IsSet():
		return TargetWorker
	case s.Stages.IsSet():
		return TargetStage
	}
	return TargetTask
}

// Label is one scorer classification label.
type Label struct {
	Pos         diag.Pos
	Value       Field[string]  `key:"value"`
	Score       Field[float64] `key:"score"`
	Description Field[string]  `key:"description"`
	Ext         Extensions
}

// BenchmarkSuite is benchmarks/<slug>/suite.yaml.
type BenchmarkSuite struct {
	Slug              string
	Path              string
	Pos               diag.Pos
	Name              Field[string]            `key:"name"`
	Description       Field[string]            `key:"description"`
	Worker            Field[string]            `key:"worker"`
	Stage             Field[string]            `key:"stage"`
	ScopeMode         Field[string]            `key:"scopeMode"`
	CorrectnessScorer Field[CorrectnessScorer] `key:"correctnessScorer"`
	Configurations    Field[[]Configuration]   `key:"configurations"`
	Tasks             Field[[]Field[string]]   `key:"tasks"`
	Ext               Extensions
}

// Target returns which of worker, stage or scopeMode is set.
func (s *BenchmarkSuite) Target() TargetKind {
	switch {
	case s.Worker.IsSet():
		return TargetWorker
	case s.Stage.IsSet():
		return TargetStage
	}
	return TargetTask
}

// CorrectnessScorer overrides the built-in correctness scorer.
type CorrectnessScorer struct {
	Pos    diag.Pos
	Runner Field[string] `key:"runner"`
	Model  Field[string] `key:"model"`
	Ext    Extensions
}

// Configuration is one named benchmark comparison variant.
type Configuration struct {
	Pos     diag.Pos
	Name    Field[string]           `key:"name"`
	Workers Field[[]WorkerOverride] `key:"workers"`
	Ext     Extensions
}

// WorkerOverride swaps one worker's model or harness in a configuration.
type WorkerOverride struct {
	Pos     diag.Pos
	Worker  Field[string]  `key:"worker"`
	Model   Field[string]  `key:"model"`
	Harness Field[Harness] `key:"harness"` // Role HarnessVariant
	Ext     Extensions
}

// BenchmarkTask is benchmarks/<suite>/tasks/<slug>.yaml.
type BenchmarkTask struct {
	Suite            string
	Slug             string
	Path             string
	Pos              diag.Pos
	Title            Field[string]          `key:"title"`
	Prompt           Field[string]          `key:"prompt"`
	SuccessCriteria  Field[string]          `key:"successCriteria"`
	Tags             Field[[]Field[string]] `key:"tags"`
	StartingRepoRefs Field[[]RepoPin]       `key:"startingRepoRefs"`
	Ext              Extensions
}

// PinForm says how a starting repo ref was written.
type PinForm uint8

const (
	// PinShorthand is "<host>:<owner>/<repo>@<sha>".
	PinShorthand PinForm = iota + 1
	// PinObject is {codeForge, owner, repo, ref}.
	PinObject
)

// RepoPin is one startingRepoRefs entry, pinned to a commit.
type RepoPin struct {
	Pos       diag.Pos
	Form      PinForm
	Text      string        // PinShorthand: the whole string
	Host      string        // PinShorthand: the part before ':'
	CodeForge Field[string] `key:"codeForge"` // PinObject only
	Owner     Field[string] `key:"owner"`     // both forms; parsed from Text for shorthand
	Repo      Field[string] `key:"repo"`
	Ref       Field[string] `key:"ref"`
	Ext       Extensions    // PinObject only
}
