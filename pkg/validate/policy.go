package validate

import (
	"fmt"

	"github.com/ringmaster217/fctl/pkg/diag"
	"github.com/ringmaster217/fctl/pkg/spec"
)

// Policy reports what fctl v1 does not support: features that are valid Open
// Factory Spec but that this runtime rejects (errors), and automations and
// webhooks, which v1 reads but never runs (warnings). These checks are kept
// apart from Invariants because they describe the runtime, not the spec, and
// a later fctl or the hosted service may relax them. f must come from
// spec.Assemble; files that failed parsing or schema validation are absent and
// are not checked. Every check runs, so one call reports every problem.
func Policy(f *spec.Factory, c *diag.Collector) {
	env := newCheckEnv(f)
	for _, p := range policies {
		p.run(env, c)
	}
}

// policyRule is one v1 support rule. Each emits exactly one code.
type policyRule struct {
	code diag.Code
	run  func(*checkEnv, *diag.Collector)
}

// policies lists every rule. Output order comes from the collector.
var policies = []policyRule{
	{diag.PolicyHooksUnsupported, checkHooksPolicy},
	{diag.PolicyWorkerExtendsUnsupported, checkWorkerExtendsPolicy},
	{diag.PolicySharedWorkerRefUnsupported, checkSharedWorkerRefPolicy},
	{diag.PolicyBlueprintExtendsUnsupported, checkBlueprintExtendsPolicy},
	{diag.PolicyImportedScopeUnsupported, checkImportedScopePolicy},
	{diag.PolicyRunnerOSUnsupported, checkRunnerOSPolicy},
	{diag.PolicyComputerUseUnsupported, checkComputerUsePolicy},
	{diag.PolicyNetworkPolicyUnsupported, checkNetworkPolicyPolicy},
	{diag.PolicyHarnessUnsupported, checkHarnessPolicy},
	{diag.PolicySecretNameNotEnv, checkSecretNamePolicy},
	{diag.PolicyCodeForgeUnsupported, checkCodeForgePolicy},
	{diag.PolicyBenchPinRepoUndeclared, checkBenchPinPolicy},
	{diag.PolicyScorerNameReserved, checkScorerNamePolicy},
	{diag.PolicyScorerToolsWithoutRunner, checkScorerToolsPolicy},
	{diag.PolicyAutomationWillNotFire, checkAutomationsPolicy},
	{diag.PolicyWebhookWillNotFire, checkWebhooksPolicy},
}

// PolicyNote is the fctl document that explains each v1 limit: the user-facing
// version of plan.md's Scope table. Every policy hint points to a section of it.
const PolicyNote = "docs/v1-support.md"

// policyAnchors maps each policy code to its section of PolicyNote.
// TestPolicyNoteSections checks that every anchor exists. It is separate from
// policies because the check functions read it and policies holds them (an
// initialization cycle otherwise).
var policyAnchors = map[diag.Code]string{
	diag.PolicyHooksUnsupported:            "hooks",
	diag.PolicyWorkerExtendsUnsupported:    "shared-workers",
	diag.PolicySharedWorkerRefUnsupported:  "shared-workers",
	diag.PolicyBlueprintExtendsUnsupported: "shared-blueprints",
	diag.PolicyImportedScopeUnsupported:    "shared-blueprints",
	diag.PolicyRunnerOSUnsupported:         "runners",
	diag.PolicyComputerUseUnsupported:      "runners",
	diag.PolicyNetworkPolicyUnsupported:    "network-policy",
	diag.PolicyHarnessUnsupported:          "harnesses",
	diag.PolicySecretNameNotEnv:            "secret-names",
	diag.PolicyCodeForgeUnsupported:        "code-forges",
	diag.PolicyBenchPinRepoUndeclared:      "benchmark-pins",
	diag.PolicyScorerNameReserved:          "the-correctness-scorer",
	diag.PolicyScorerToolsWithoutRunner:    "scorer-tools",
	diag.PolicyAutomationWillNotFire:       "automations-and-webhooks",
	diag.PolicyWebhookWillNotFire:          "automations-and-webhooks",
}

// unsupportedV1 is the phrase every policy error message contains.
const unsupportedV1 = "valid Open Factory Spec but not supported by fctl v1"

// addPolicy records a policy diagnostic whose hint is fix followed by the
// note section for code.
func addPolicy(c *diag.Collector, code diag.Code, pos diag.Pos, msg, fix string) {
	anchor, ok := policyAnchors[code]
	if !ok {
		panic(fmt.Sprintf("validate: policy code %q has no section in %s", code, PolicyNote))
	}
	c.Add(diag.Diagnostic{Code: code, Pos: pos, Message: msg,
		Hint: fmt.Sprintf("%s; see fctl %s#%s", fix, PolicyNote, anchor)})
}
