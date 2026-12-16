package validate

import (
	"slices"

	"github.com/ringmaster217/fctl/pkg/blueprint"
	"github.com/ringmaster217/fctl/pkg/diag"
	"github.com/ringmaster217/fctl/pkg/spec"
)

// Invariants checks the cross-file rules of SPEC §5 that the JSON schemas
// cannot express and reports every violation to c. Blueprint graph rules (SPEC §5.3) are
// checked here too, on the model from pkg/blueprint. f must come from spec.Assemble: files that failed
// parsing or schema validation are absent from it, and each check skips what
// it cannot decide without them. All checks run, so one call reports every
// problem.
func Invariants(f *spec.Factory, c *diag.Collector) {
	env := newCheckEnv(f)
	for _, ck := range invariants {
		if ck.needsManifest && env.manifest == nil {
			continue
		}
		ck.run(env, c)
	}
}

// invariant is one cross-file rule. Each emits exactly one code.
type invariant struct {
	code          diag.Code
	needsManifest bool // skipped when factory.yaml did not decode
	run           func(*checkEnv, *diag.Collector)
}

// invariants lists every check in SPEC order. Output order comes from the
// collector, not from this list.
var invariants = []invariant{
	{diag.RepoForgeMissing, true, checkRepositoryForges},
	{diag.RepoNotDeclared, true, checkRepoRefsDeclared},
	{diag.RepoAmbiguous, true, checkRepoRefsUnambiguous},
	{diag.WorkerNone, true, checkHasWorkers},
	{diag.WorkerForemanMissing, true, checkForemanPresent},
	{diag.WorkerForemanDuplicate, true, checkForemanUnique},
	{diag.WorkerSpawnableUnknown, false, checkSpawnableByNames},
	{diag.WorkerSpawnableWithBlueprint, true, checkSpawnableByWithBlueprint},
	{diag.RunnerNotFound, false, checkRunnerRefs},
	{diag.BlueprintRootNotForeman, true, checkBlueprintRootForeman},
	{diag.BlueprintWorkerNotFound, true, checkBlueprintWorkers},
	{diag.BlueprintStageNameDuplicate, true, checkStageNamesUnique},
	{diag.BlueprintPromptPathAbsolute, true, checkPromptPathAbsolute},
	{diag.BlueprintPromptPathEscapes, true, checkPromptPathEscapes},
	{diag.BlueprintPromptFileMissing, true, checkPromptFileExists},
	{diag.BlueprintForemanNested, true, checkForemanNotNested},
	{diag.BlueprintContainmentCycle, true, checkContainmentAcyclic},
	{diag.BlueprintStartToEnd, true, checkStartNotEnd},
	{diag.BlueprintEdgeNotSibling, true, checkEdgeTargetsSiblings},
	{diag.BlueprintEdgeTargetUnknown, true, checkEdgeTargetsExist},
	{diag.BlueprintEndUnreachable, true, checkEndReachable},
	{diag.AutomationWorkerNotFound, false, checkAutomationWorker},
	{diag.AutomationNoBlueprint, true, checkAutomationStageBlueprint},
	{diag.AutomationStageNotFound, true, checkAutomationStage},
	{diag.AutomationScheduleNameMissing, false, checkScheduleNamesOmitted},
	{diag.AutomationScheduleNameDuplicate, false, checkScheduleNamesUnique},
	{diag.WebhookDeliveryHeaderInvalid, false, checkDeliveryIDHeaderName},
	{diag.WebhookDeliveryHeaderCredential, false, checkDeliveryIDHeaderCredential},
	{diag.ScorerRubricEmpty, false, checkScorerRubric},
	{diag.ScorerNameDuplicate, false, checkScorerNamesUnique},
	{diag.ScorerWorkerNotFound, false, checkScorerWorkers},
	{diag.ScorerNoBlueprint, true, checkScorerStagesBlueprint},
	{diag.ScorerStageNotFound, true, checkScorerStages},
	{diag.ScorerLabelDuplicate, false, checkLabelValuesUnique},
	{diag.ScorerLabelsOneSided, false, checkLabelsStraddlePassingScore},
	{diag.BenchmarkSuiteNameDuplicate, false, checkSuiteNamesUnique},
	{diag.BenchmarkWorkerNotFound, false, checkSuiteWorker},
	{diag.BenchmarkNoBlueprint, true, checkSuiteStageBlueprint},
	{diag.BenchmarkStageNotFound, true, checkSuiteStage},
	{diag.BenchmarkTaskFileMissing, false, checkSuiteTaskFiles},
	{diag.BenchmarkTaskUnlisted, false, checkSuiteTasksListed},
	{diag.BenchmarkConfigurationNameDuplicate, false, checkConfigurationNamesUnique},
	{diag.BenchmarkConfigurationWorkerNotFound, false, checkConfigurationWorkers},
}

// checkEnv is what every check reads: the factory plus values derived once.
type checkEnv struct {
	f        *spec.Factory
	manifest *spec.Manifest   // nil when factory.yaml did not decode
	inv      *spec.Inventory  // f.Inventory(), taken once (it clones)
	graph    *blueprint.Graph // nil when there is no manifest or no blueprint
	workers  []string         // worker names in the inventory, decoded or not
	runners  []string         // runner names in the inventory
}

func newCheckEnv(f *spec.Factory) *checkEnv {
	e := &checkEnv{f: f, manifest: f.Manifest(), inv: f.Inventory()}
	if bp, ok := f.Blueprint(); ok {
		e.graph = blueprint.New(bp)
	}
	for _, en := range e.inv.ByKind(spec.KindWorker) {
		e.workers = append(e.workers, en.Name)
	}
	for _, en := range e.inv.ByKind(spec.KindRunner) {
		e.runners = append(e.runners, en.Name)
	}
	return e
}

// stageNames returns the distinct stage names of the graph, for hints.
func (e *checkEnv) stageNames() []string {
	if e.graph == nil {
		return nil
	}
	var names []string
	for _, s := range e.graph.Stages() {
		if !contains(names, s.Name) {
			names = append(names, s.Name)
		}
	}
	slices.Sort(names)
	return names
}

// notFoundHint suggests a close candidate, or returns fallback.
func notFoundHint(name string, candidates []string, fallback string) string {
	if h := didYouMean(suggest(name, candidates)); h != "" {
		return h
	}
	return fallback
}

// stageMissing reports whether name is certainly absent from the blueprint:
// there is a graph, nothing in it comes from an import, and name is not a
// stage.
func (e *checkEnv) stageMissing(name string) bool {
	if e.graph == nil || e.graph.HasImports() {
		return false
	}
	_, ok := e.graph.StageByName(name)
	return !ok
}

const stageHint = "stage names are the keys under blueprint stages, including nested scopes"

// workerHint is the hint for a worker name that does not exist.
func (e *checkEnv) workerHint(name string) string {
	return notFoundHint(name, e.workers, "worker names are the directory names under workers/")
}

// stageHint is the hint for a stage name that is not in the blueprint.
func (e *checkEnv) stageHint(name string) string {
	return notFoundHint(name, e.stageNames(), stageHint)
}
