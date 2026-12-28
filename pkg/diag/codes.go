package diag

import (
	"fmt"
	"regexp"
	"slices"
	"strings"
)

// CodeInfo describes one registered code.
type CodeInfo struct {
	Code     Code
	Severity Severity
	Summary  string
}

var (
	codePattern = regexp.MustCompile(`^[a-z][a-z0-9]*\.[a-z0-9]+(-[a-z0-9]+)*$`)
	registry    = map[Code]CodeInfo{}
)

// define registers a code and returns it. It runs from package-level var
// declarations, so a malformed or duplicate code panics at program start.
func define(code string, sev Severity, summary string) Code {
	if !codePattern.MatchString(code) {
		panic(fmt.Sprintf("diag: malformed code %q (want <domain>.<kebab-name>)", code))
	}
	if sev != Error && sev != Warning {
		panic(fmt.Sprintf("diag: code %q has invalid severity", code))
	}
	if strings.TrimSpace(summary) == "" {
		panic(fmt.Sprintf("diag: code %q has no summary", code))
	}
	c := Code(code)
	if _, dup := registry[c]; dup {
		panic(fmt.Sprintf("diag: duplicate code %q", code))
	}
	registry[c] = CodeInfo{Code: c, Severity: sev, Summary: summary}
	return c
}

// Codes returns every registered code, sorted by code. The fixture coverage
// gate (plan_m0.md T16) uses it to require an invalid fixture for each one.
func Codes() []CodeInfo {
	out := make([]CodeInfo, 0, len(registry))
	for _, info := range registry {
		out = append(out, info)
	}
	slices.SortFunc(out, func(a, b CodeInfo) int { return strings.Compare(string(a.Code), string(b.Code)) })
	return out
}

// Lookup returns the registry entry for c.
func Lookup(c Code) (CodeInfo, bool) {
	info, ok := registry[c]
	return info, ok
}

// Adding a code
//
// Declare it below, in the same change as the check that emits it, grouped by
// domain:
//
//	// TreeSymlinkSkipped is reported for each symlink the walk skips.
//	var TreeSymlinkSkipped = define("tree.symlink-skipped", Warning, "symlink not followed")
//
// Then add an invalid/<code>/ fixture and run `make update-golden` to write
// its expected.txt. The coverage gate (internal/corpus TestCoverageGate) fails
// until the fixture exists.

// Codes for tree discovery (pkg/spec/tree.go).
var (
	// TreeFactoryMissing is reported when the root has no regular factory.yaml.
	TreeFactoryMissing = define("tree.factory-missing", Error, "factory.yaml not found at the factory root")
	// TreeSymlinkSkipped is reported for each symlink the walk skips.
	TreeSymlinkSkipped = define("tree.symlink-skipped", Warning, "symlink not followed")
	// TreeUnexpectedFile is reported for a file or directory that is not part of the factory layout.
	TreeUnexpectedFile = define("tree.unexpected-file", Warning, "file or directory not part of the factory layout")
	// TreeDefinitionMissing is reported when a resource directory lacks its definition file.
	TreeDefinitionMissing = define("tree.definition-missing", Error, "resource directory has no definition file")
)

// Codes for reading definition files (pkg/spec/parse.go).
var (
	// ParseYAMLSyntax is reported when a file or its frontmatter is not valid YAML.
	ParseYAMLSyntax = define("parse.yaml-syntax", Error, "invalid YAML syntax")
	// ParseNotMapping is reported when a document's root is not a mapping.
	ParseNotMapping = define("parse.not-mapping", Error, "document root is not a mapping")
	// ParseMultipleDocuments is reported when a YAML file holds more than one document.
	ParseMultipleDocuments = define("parse.multiple-documents", Error, "file holds more than one YAML document")
	// ParseDuplicateKey is reported when a mapping repeats a key.
	ParseDuplicateKey = define("parse.duplicate-key", Error, "mapping repeats a key")
	// ParseFrontmatterMissing is reported when a Markdown definition does not start with a --- fence.
	ParseFrontmatterMissing = define("parse.frontmatter-missing", Error, "Markdown file has no frontmatter")
	// ParseFrontmatterUnclosed is reported when the frontmatter has no closing --- fence.
	ParseFrontmatterUnclosed = define("parse.frontmatter-unclosed", Error, "frontmatter has no closing fence")
	// ParseUnsupportedYAML is reported for YAML features that have no faithful JSON form.
	ParseUnsupportedYAML = define("parse.unsupported-yaml", Error, "YAML feature not supported in factory files")
)

// Codes for schema validation (pkg/validate/schema.go).
var (
	// SchemaVersionMissing is reported when factory.yaml has no schemaVersion key.
	SchemaVersionMissing = define("schema.version-missing", Error, "factory.yaml does not declare schemaVersion")
	// SchemaVersionUnsupported is reported when schemaVersion is not a version fctl supports.
	SchemaVersionUnsupported = define("schema.version-unsupported", Error, "schemaVersion is not a version fctl supports")
	// SchemaUnknownKey is reported for a key the schema does not define for that object.
	SchemaUnknownKey = define("schema.unknown-key", Error, "key not defined by the schema")
	// SchemaMissingKey is reported when a required key, or one of a required set of keys, is missing.
	SchemaMissingKey = define("schema.missing-key", Error, "required key missing")
	// SchemaConflictingKeys is reported for keys that cannot be used together or a key not allowed in this context.
	SchemaConflictingKeys = define("schema.conflicting-keys", Error, "keys cannot be used together")
	// SchemaWrongType is reported when a value has the wrong type.
	SchemaWrongType = define("schema.wrong-type", Error, "value has the wrong type")
	// SchemaInvalidValue is reported when a value has the right type but is not allowed.
	SchemaInvalidValue = define("schema.invalid-value", Error, "value not allowed by the schema")
)

// Codes for cross-file invariants (pkg/validate/invariants.go).
var (
	// RepoForgeMissing is reported for a repository without codeForge when codeForges lists more than one forge.
	RepoForgeMissing = define("repo.forge-missing", Error, "repository has no codeForge though codeForges lists several forges")
	// RepoNotDeclared is reported when a requiredRepos entry or hook repository matches no declared repository.
	RepoNotDeclared = define("repo.not-declared", Error, "repository reference matches no repository in factory.yaml")
	// RepoAmbiguous is reported when a repository reference omits codeForge but owner/name is declared on several forges.
	RepoAmbiguous = define("repo.ambiguous", Error, "repository reference without codeForge matches repositories on several forges")
	// WorkerNone is reported when the factory has no workers.
	WorkerNone = define("worker.none", Error, "factory has no workers")
	// WorkerForemanMissing is reported when no worker declares workerRole: foreman.
	WorkerForemanMissing = define("worker.foreman-missing", Error, "no worker has workerRole: foreman")
	// WorkerForemanDuplicate is reported on each worker when several workers declare workerRole: foreman.
	WorkerForemanDuplicate = define("worker.foreman-duplicate", Error, "more than one worker has workerRole: foreman")
	// WorkerSpawnableUnknown is reported for a spawnableBy entry that names no worker.
	WorkerSpawnableUnknown = define("worker.spawnable-unknown", Error, "spawnableBy names a worker that does not exist")
	// WorkerSpawnableWithBlueprint is reported when a worker sets spawnableBy and factory.yaml defines a blueprint.
	WorkerSpawnableWithBlueprint = define("worker.spawnable-with-blueprint", Error, "spawnableBy declared while factory.yaml defines a blueprint")
	// RunnerNotFound is reported when a runner reference names a runner with no file.
	RunnerNotFound = define("runner.not-found", Error, "runner reference has no runners/<name>.yaml")
	// AutomationWorkerNotFound is reported when an automation's worker does not exist.
	AutomationWorkerNotFound = define("automation.worker-not-found", Error, "automation targets a worker that does not exist")
	// AutomationNoBlueprint is reported when an automation targets a stage and factory.yaml has no blueprint.
	AutomationNoBlueprint = define("automation.no-blueprint", Error, "automation targets a stage but factory.yaml has no blueprint")
	// AutomationStageNotFound is reported when an automation's stage is not in the blueprint.
	AutomationStageNotFound = define("automation.stage-not-found", Error, "automation targets a stage that is not in the blueprint")
	// AutomationScheduleNameMissing is reported for each unnamed schedule after the first in an automation.
	AutomationScheduleNameMissing = define("automation.schedule-name-missing", Error, "more than one schedule in an automation omits name")
	// AutomationScheduleNameDuplicate is reported when two schedules in one automation share a name.
	AutomationScheduleNameDuplicate = define("automation.schedule-name-duplicate", Warning, "two schedules in an automation share a name")
	// WebhookDeliveryHeaderInvalid is reported when deliveryIdHeader is not a valid HTTP header name.
	WebhookDeliveryHeaderInvalid = define("webhook.delivery-header-invalid", Error, "deliveryIdHeader is not a valid HTTP header name")
	// WebhookDeliveryHeaderCredential is reported when deliveryIdHeader names a header that carries credentials.
	WebhookDeliveryHeaderCredential = define("webhook.delivery-header-credential", Error, "deliveryIdHeader names a credential-bearing header")
	// ScorerRubricEmpty is reported when scorer.md has no text after its frontmatter.
	ScorerRubricEmpty = define("scorer.rubric-empty", Error, "scorer.md has an empty rubric")
	// ScorerNameDuplicate is reported on each later scorer that reuses a scorer name.
	ScorerNameDuplicate = define("scorer.name-duplicate", Error, "two scorers share a name")
	// ScorerWorkerNotFound is reported when a scorer's workers entry names no worker.
	ScorerWorkerNotFound = define("scorer.worker-not-found", Error, "scorer targets a worker that does not exist")
	// ScorerNoBlueprint is reported when a scorer targets stages and factory.yaml has no blueprint.
	ScorerNoBlueprint = define("scorer.no-blueprint", Error, "scorer targets stages but factory.yaml has no blueprint")
	// ScorerStageNotFound is reported when a scorer's stages entry is not in the blueprint.
	ScorerStageNotFound = define("scorer.stage-not-found", Error, "scorer targets a stage that is not in the blueprint")
	// ScorerLabelDuplicate is reported when two labels of a scorer share a value.
	ScorerLabelDuplicate = define("scorer.label-duplicate", Error, "two scorer labels share a value")
	// ScorerLabelsOneSided is reported when every label passes, or every label fails, against passingScore.
	ScorerLabelsOneSided = define("scorer.labels-one-sided", Error, "scorer labels do not score on both sides of passingScore")
	// BenchmarkSuiteNameDuplicate is reported on each later suite that reuses a suite name.
	BenchmarkSuiteNameDuplicate = define("benchmark.suite-name-duplicate", Error, "two benchmark suites share a name")
	// BenchmarkWorkerNotFound is reported when a suite's worker does not exist.
	BenchmarkWorkerNotFound = define("benchmark.worker-not-found", Error, "suite targets a worker that does not exist")
	// BenchmarkNoBlueprint is reported when a suite targets a stage and factory.yaml has no blueprint.
	BenchmarkNoBlueprint = define("benchmark.no-blueprint", Error, "suite targets a stage but factory.yaml has no blueprint")
	// BenchmarkStageNotFound is reported when a suite's stage is not in the blueprint.
	BenchmarkStageNotFound = define("benchmark.stage-not-found", Error, "suite targets a stage that is not in the blueprint")
	// BenchmarkTaskFileMissing is reported when a suite's tasks entry has no task file.
	BenchmarkTaskFileMissing = define("benchmark.task-file-missing", Error, "suite lists a task with no task file")
	// BenchmarkTaskUnlisted is reported when a task file is not listed in its suite's tasks.
	BenchmarkTaskUnlisted = define("benchmark.task-unlisted", Error, "task file is not listed in its suite's tasks")
	// BenchmarkConfigurationNameDuplicate is reported when two configurations of a suite share a name.
	BenchmarkConfigurationNameDuplicate = define("benchmark.configuration-name-duplicate", Error, "two configurations in a suite share a name")
	// BenchmarkConfigurationWorkerNotFound is reported when a configuration overrides a worker that does not exist.
	BenchmarkConfigurationWorkerNotFound = define("benchmark.configuration-worker-not-found", Error, "configuration overrides a worker that does not exist")
)

// Codes for blueprint graph rules (SPEC §5.3, pkg/validate/invariants_blueprint.go).
var (
	// BlueprintRootNotForeman is reported when the root scope's worker exists but is not the foreman.
	BlueprintRootNotForeman = define("blueprint.root-not-foreman", Error, "the blueprint's root worker is not the foreman")
	// BlueprintWorkerNotFound is reported when the root scope or a stage names a local worker that does not exist.
	BlueprintWorkerNotFound = define("blueprint.worker-not-found", Error, "blueprint names a worker that does not exist")
	// BlueprintStageNameDuplicate is reported for each stage that reuses a name from another scope.
	BlueprintStageNameDuplicate = define("blueprint.stage-name-duplicate", Error, "two stages in the blueprint share a name")
	// BlueprintPromptPathAbsolute is reported when a leaf's prompt file path is absolute.
	BlueprintPromptPathAbsolute = define("blueprint.prompt-path-absolute", Error, "stage prompt file path is absolute")
	// BlueprintPromptPathEscapes is reported when a leaf's prompt file path uses .. to leave the factory root.
	BlueprintPromptPathEscapes = define("blueprint.prompt-path-escapes", Error, "stage prompt file path leaves the factory root")
	// BlueprintPromptFileMissing is reported when a leaf's prompt file is not a regular file inside the root (missing, a directory, or behind a symlink).
	BlueprintPromptFileMissing = define("blueprint.prompt-file-missing", Error, "stage prompt file does not exist")
	// BlueprintForemanNested is reported when the root scope's worker drives a nested scope or runs a stage inside one.
	BlueprintForemanNested = define("blueprint.foreman-nested", Error, "the root worker is staffed inside a nested scope")
	// BlueprintContainmentCycle is reported for a nested scope staffed by the worker of an enclosing scope.
	BlueprintContainmentCycle = define("blueprint.containment-cycle", Error, "a nested scope is staffed by the worker of an enclosing scope")
	// BlueprintStartToEnd is reported when a scope's start targets end.
	BlueprintStartToEnd = define("blueprint.start-to-end", Error, "a scope's start targets end")
	// BlueprintEdgeNotSibling is reported when an edge targets a stage that is in another scope.
	BlueprintEdgeNotSibling = define("blueprint.edge-not-sibling", Error, "edge targets a stage in another scope")
	// BlueprintEdgeTargetUnknown is reported when an edge targets a name that is no stage in the blueprint.
	BlueprintEdgeTargetUnknown = define("blueprint.edge-target-unknown", Error, "edge targets a stage that does not exist")
	// BlueprintEndUnreachable is reported when no path leads from a scope's start to end.
	BlueprintEndUnreachable = define("blueprint.end-unreachable", Error, "no path from a scope's start reaches end")
)

// Codes for the fctl v1 support policy (pkg/validate/policy.go). These are not
// spec rules: they say what this runtime supports. See docs/v1-support.md.
var (
	// PolicyHooksUnsupported is reported for each non-empty hooks list (factory, workerDefaults, worker).
	PolicyHooksUnsupported = define("policy.hooks-unsupported", Error, "hooks are not supported in fctl v1")
	// PolicyWorkerExtendsUnsupported is reported for a worker that extends a shared worker.
	PolicyWorkerExtendsUnsupported = define("policy.worker-extends-unsupported", Error, "worker extends is not supported in fctl v1")
	// PolicySharedWorkerRefUnsupported is reported for a blueprint worker value that names a shared worker.
	PolicySharedWorkerRefUnsupported = define("policy.shared-worker-ref-unsupported", Error, "shared worker references are not supported in fctl v1")
	// PolicyBlueprintExtendsUnsupported is reported when the blueprint extends a shared blueprint.
	PolicyBlueprintExtendsUnsupported = define("policy.blueprint-extends-unsupported", Error, "blueprint extends is not supported in fctl v1")
	// PolicyImportedScopeUnsupported is reported for each imported-scope stage.
	PolicyImportedScopeUnsupported = define("policy.imported-scope-unsupported", Error, "imported scopes are not supported in fctl v1")
	// PolicyRunnerOSUnsupported is reported for a runner whose platform.os is not linux.
	PolicyRunnerOSUnsupported = define("policy.runner-os-unsupported", Error, "non-Linux runners are not supported in fctl v1")
	// PolicyComputerUseUnsupported is reported for a runner with capabilities.computerUse: true.
	PolicyComputerUseUnsupported = define("policy.computer-use-unsupported", Error, "computerUse is not supported in fctl v1")
	// PolicyHarnessUnsupported is reported for a harness type fctl v1 does not know.
	PolicyHarnessUnsupported = define("policy.harness-unsupported", Error, "harness type is not supported in fctl v1")
	// PolicyReasoningLevelUnsupported is reported for a harness.reasoningLevel Claude Code has no effort level for.
	PolicyReasoningLevelUnsupported = define("policy.reasoning-level-unsupported", Error, "reasoningLevel is not a Claude Code effort level")
	// PolicySecretNameNotEnv is reported for a secret name used by a worker, workerDefaults, an automation, a scorer, scorerDefaults or harness.auth that is not an environment variable name.
	PolicySecretNameNotEnv = define("policy.secret-name-not-env", Error, "secret name is not an environment variable name")
	// PolicyCodeForgeUnsupported is reported for a code forge other than github.
	PolicyCodeForgeUnsupported = define("policy.code-forge-unsupported", Error, "code forges other than github are not supported in fctl v1")
	// PolicyBenchPinRepoUndeclared is reported for a benchmark startingRepoRefs entry naming a repository the factory does not declare.
	PolicyBenchPinRepoUndeclared = define("policy.bench-pin-repo-undeclared", Error, "benchmark pins a repository the factory does not declare")
	// PolicyScorerNameReserved is reported for a scorer named like the built-in correctness scorer in a factory with benchmark suites.
	PolicyScorerNameReserved = define("policy.scorer-name-reserved", Error, "scorer uses the built-in correctness scorer's name")
	// PolicyScorerToolsWithoutRunner is reported for a scorer with secrets or MCP servers but no runner: its classification call has no tools.
	PolicyScorerToolsWithoutRunner = define("policy.scorer-tools-without-runner", Warning, "scorer has secrets or MCP servers but no runner")
	// PolicyAutomationWillNotFire is reported for each enabled automation.
	PolicyAutomationWillNotFire = define("policy.automation-will-not-fire", Warning, "automations do not fire in fctl v1")
	// PolicyWebhookWillNotFire is reported for each enabled webhook.
	PolicyWebhookWillNotFire = define("policy.webhook-will-not-fire", Warning, "webhooks do not receive deliveries in fctl v1")
)

// Codes for fctl's own x-fctl extension key (pkg/validate/xfctl.go and
// xfctl_blueprint.go). The
// spec leaves x-* keys to each runtime; these say what fctl accepts under
// its key. See docs/x-fctl.md.
var (
	// XFctlUnknownKey is reported for a key that x-fctl does not define at that place (factory, worker or stage).
	XFctlUnknownKey = define("xfctl.unknown-key", Error, "key not defined for x-fctl here")
	// XFctlWrongType is reported when an x-fctl value has the wrong type, including x-fctl: null.
	XFctlWrongType = define("xfctl.wrong-type", Error, "x-fctl value has the wrong type")
	// XFctlInvalidValue is reported when an x-fctl value has the right type but is not allowed (maxStageVisits below 1).
	XFctlInvalidValue = define("xfctl.invalid-value", Error, "x-fctl value not allowed")
	// XFctlDeliveryUnknown is reported for a delivery mode fctl does not know.
	XFctlDeliveryUnknown = define("xfctl.delivery-unknown", Error, "unknown delivery mode")
	// XFctlDeliveryUpdatePR is reported for update-pr set anywhere in the factory; it is only a run flag.
	XFctlDeliveryUpdatePR = define("xfctl.delivery-update-pr", Error, "update-pr is only accepted as a run flag")
	// XFctlMisplaced is reported for x-fctl on an object fctl does not read it from.
	XFctlMisplaced = define("xfctl.misplaced", Error, "x-fctl is not read on this object")
	// XFctlGateAnswerUnknown is reported for a benchmark task's gateAnswers key that names no gate of the blueprint, or any key when the factory has no blueprint.
	XFctlGateAnswerUnknown = define("xfctl.gate-answer-unknown", Error, "gate answer names no gate of the blueprint")

	// XFctlParallelNotScope is reported for parallel: true on a leaf or imported stage.
	XFctlParallelNotScope = define("xfctl.parallel-not-scope", Error, "parallel is only valid on a nested scope")
	// XFctlParallelNotChain is reported when a parallel scope's start and children are not one chain of single targets through every child.
	XFctlParallelNotChain = define("xfctl.parallel-not-chain", Error, "a parallel scope's jobs must be written as one chain")
	// XFctlParallelGate is reported for a gate on a direct child of a parallel scope.
	XFctlParallelGate = define("xfctl.parallel-gate", Error, "jobs of a parallel scope cannot have gates")
	// XFctlParallelWriters is reported when more than one direct child of a parallel scope may change code.
	XFctlParallelWriters = define("xfctl.parallel-writers", Error, "only one job of a parallel scope may change code")

	// XFctlScriptNotLeaf is reported for script on a nested-scope or imported stage.
	XFctlScriptNotLeaf = define("xfctl.script-not-leaf", Error, "script is only valid on a leaf stage or a gate")
	// XFctlScriptMultiple is reported for a stage with more than one script (its own and a gate's, or two gates').
	XFctlScriptMultiple = define("xfctl.script-multiple", Error, "a stage may have only one script")
	// XFctlScriptGateWhen is reported for a script gate with when.
	XFctlScriptGateWhen = define("xfctl.script-gate-when", Error, "a script gate always runs and takes no when")
	// XFctlScriptPathAbsolute is reported for a {file} script with an absolute path.
	XFctlScriptPathAbsolute = define("xfctl.script-path-absolute", Error, "script file path is absolute")
	// XFctlScriptPathEscapes is reported for a {file} script path that leaves the factory root.
	XFctlScriptPathEscapes = define("xfctl.script-path-escapes", Error, "script file is outside the factory root")
	// XFctlScriptFileMissing is reported for a {file} script that is not a regular file inside the root (missing, a directory, or behind a symlink).
	XFctlScriptFileMissing = define("xfctl.script-file-missing", Error, "script file not found")
	// XFctlScriptNotExecutable is reported for a {file} script without an executable bit.
	XFctlScriptNotExecutable = define("xfctl.script-not-executable", Error, "script file is not executable")

	// XFctlExitCodeWithoutScript is reported for exitCode on an edge of a stage with no script.
	XFctlExitCodeWithoutScript = define("xfctl.exit-code-without-script", Error, "exitCode needs a script on the stage")
	// XFctlExitCodeMissing is reported for a conditional edge without exitCode on a stage that routes on a script's exit code.
	XFctlExitCodeMissing = define("xfctl.exit-code-missing", Error, "edge of a script stage has no exitCode")
	// XFctlExitCodeUnreachable is reported for an edge whose exit codes are all matched by earlier edges.
	XFctlExitCodeUnreachable = define("xfctl.exit-code-unreachable", Warning, "edge can never be taken")
	// XFctlExitCodesIncomplete is reported when some exit codes match no edge of a stage that routes on them.
	XFctlExitCodesIncomplete = define("xfctl.exit-codes-incomplete", Warning, "some exit codes match no edge")
)

// Network policy codes (docs/network.md): fctl's reading of networkPolicy.
var (
	// NetworkHostInvalid is reported for an allowedHosts or deniedHosts entry that is not a literal hostname or IP address (a wildcard, scheme, path or port).
	NetworkHostInvalid = define("network.host-invalid", Error, "networkPolicy entry is not a literal hostname or IP address")
	// NetworkPlatformHostDenied is reported for a deniedHosts entry naming a platform host of a harness the policy applies to.
	NetworkPlatformHostDenied = define("network.platform-host-denied", Error, "networkPolicy denies a platform host")
	// NetworkDeniedWithoutAllowed is reported for a policy with deniedHosts and no allowedHosts: it allows only platform hosts, so the list does nothing.
	NetworkDeniedWithoutAllowed = define("network.denied-without-allowed", Warning, "networkPolicy has deniedHosts but no allowedHosts")
	// NetworkMCPHostNotAllowed is reported for a worker's url MCP server whose host the worker's effective policy does not allow.
	NetworkMCPHostNotAllowed = define("network.mcp-host-not-allowed", Warning, "MCP server host is not allowed by the worker's networkPolicy")
)
