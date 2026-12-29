package validate

import (
	"fmt"
	"regexp"
	"strings"

	"github.com/ringmaster217/fctl/pkg/blueprint"
	"github.com/ringmaster217/fctl/pkg/diag"
	"github.com/ringmaster217/fctl/pkg/harness"
	"github.com/ringmaster217/fctl/pkg/resolve"
	"github.com/ringmaster217/fctl/pkg/spec"
)

// reportHooks reports a hooks field that is set and not empty, at its key.
func reportHooks(c *diag.Collector, f spec.Field[[]spec.HookSource]) {
	if hs, ok := f.Get(); ok && len(hs) > 0 {
		addPolicy(c, diag.PolicyHooksUnsupported, f.KeyPos(),
			"hooks are "+unsupportedV1+": fctl v1 cannot enforce hook sources, so it rejects every hooks list that is not empty",
			"remove the hooks list (an empty list is accepted)")
	}
}

func checkHooksPolicy(env *checkEnv, c *diag.Collector) {
	if env.manifest != nil {
		reportHooks(c, env.manifest.Hooks)
		if wd, ok := env.manifest.WorkerDefaults.Get(); ok {
			reportHooks(c, wd.Hooks)
		}
	}
	for _, w := range env.f.Workers() {
		reportHooks(c, w.Hooks)
	}
}

func checkWorkerExtendsPolicy(env *checkEnv, c *diag.Collector) {
	for _, w := range env.f.Workers() {
		if ref, ok := w.Extends.Get(); ok {
			addPolicy(c, diag.PolicyWorkerExtendsUnsupported, w.Extends.Pos(),
				fmt.Sprintf("worker %q extends shared worker %q; shared workers are %s: fctl v1 cannot resolve them", w.Name, ref, unsupportedV1),
				"remove extends and params, and write the worker's settings and prompt in this worker.md")
		}
	}
}

const localWorkerFix = "staff it with a local worker, a directory under workers/"

func checkSharedWorkerRefPolicy(env *checkEnv, c *diag.Collector) {
	if sc := env.rootScope(); sc != nil {
		if name, ok := sc.Worker().Get(); ok && blueprint.IsSharedWorkerRef(name) {
			addPolicy(c, diag.PolicySharedWorkerRefUnsupported, sc.Worker().Pos(),
				fmt.Sprintf("the root scope's worker %q is a shared worker reference; shared workers are %s", name, unsupportedV1),
				localWorkerFix)
		}
	}
	if env.graph == nil {
		return
	}
	for _, s := range env.graph.Stages() {
		if name, ok := s.Worker.Get(); ok && blueprint.IsSharedWorkerRef(name) {
			addPolicy(c, diag.PolicySharedWorkerRefUnsupported, s.Worker.Pos(),
				fmt.Sprintf("stage %q is staffed by shared worker %q; shared workers are %s", s.Name, name, unsupportedV1),
				localWorkerFix)
		}
	}
}

func checkBlueprintExtendsPolicy(env *checkEnv, c *diag.Collector) {
	bp, ok := env.f.Blueprint()
	if !ok {
		return
	}
	if ref, ok := bp.Extends.Get(); ok {
		addPolicy(c, diag.PolicyBlueprintExtendsUnsupported, bp.Extends.Pos(),
			fmt.Sprintf("blueprint extends shared blueprint %q; shared blueprints are %s", ref, unsupportedV1),
			"write the root scope inline with worker, start and stages, and remove extends and its params, staffing, workers and gateOverrides")
	}
}

func checkImportedScopePolicy(env *checkEnv, c *diag.Collector) {
	if env.graph == nil {
		return
	}
	for _, s := range env.graph.Stages() {
		if s.Kind != spec.StageImport {
			continue
		}
		addPolicy(c, diag.PolicyImportedScopeUnsupported, s.Extends.Pos(),
			fmt.Sprintf("stage %q imports shared blueprint %q; imported scopes are %s", s.Name, s.Extends.Value(), unsupportedV1),
			"replace it with an inline nested scope that sets worker, start and stages")
	}
}

func checkRunnerOSPolicy(env *checkEnv, c *diag.Collector) {
	for _, r := range env.f.Runners() {
		os := r.OS()
		if os == "linux" {
			continue
		}
		addPolicy(c, diag.PolicyRunnerOSUnsupported, r.Platform.Value().OS.Pos(),
			fmt.Sprintf("runner %q targets %s; non-Linux runners are %s: fctl v1 runs every sandbox in local Docker on Linux", r.Name, os, unsupportedV1),
			"use a Linux runner: platform.os linux (or omitted) with platform.linux.dockerImage")
	}
}

func checkComputerUsePolicy(env *checkEnv, c *diag.Collector) {
	for _, r := range env.f.Runners() {
		cu := r.Capabilities.Value().ComputerUse
		if cu.Value() {
			addPolicy(c, diag.PolicyComputerUseUnsupported, cu.Pos(),
				fmt.Sprintf("runner %q enables computerUse; computer use is %s", r.Name, unsupportedV1),
				"remove capabilities.computerUse, or set it to false")
		}
	}
}

func reportHarness(c *diag.Collector, f spec.Field[spec.Harness]) {
	h, ok := f.Get()
	if !ok {
		return
	}
	t, ok := h.Type.Get()
	if !ok || harness.Known(t) {
		return
	}
	known := harness.KnownTypes()
	fix := didYouMean(suggest(t, known))
	if fix == "" {
		fix = fmt.Sprintf("use harness type %s, or set model instead of harness to run Claude Code", orList(quoteAll(known)))
	}
	addPolicy(c, diag.PolicyHarnessUnsupported, h.Type.Pos(),
		fmt.Sprintf("harness type %q is %s, which supports only %s", t, unsupportedV1, orList(quoteAll(known))),
		fix)
}

func checkHarnessPolicy(env *checkEnv, c *diag.Collector) {
	if env.manifest != nil {
		if wd, ok := env.manifest.WorkerDefaults.Get(); ok {
			reportHarness(c, wd.Harness)
		}
	}
	for _, w := range env.f.Workers() {
		reportHarness(c, w.Harness)
	}
	for _, a := range env.f.Automations() {
		reportHarness(c, a.Harness)
	}
	for _, s := range env.f.Suites() {
		for _, cfg := range s.Configurations.Value() {
			for _, wo := range cfg.Workers.Value() {
				reportHarness(c, wo.Harness)
			}
		}
	}
}

// checkReasoningLevelPolicy checks each written reasoningLevel against the
// harness of every worker and automation that ends up with it; a level none of
// them ends up with is checked against the harness written beside it.
func checkReasoningLevelPolicy(env *checkEnv, c *diag.Collector) {
	// The harness types that run with the level written at each key.
	used := map[diag.Pos][]string{}
	res := resolve.Resolve(env.f)
	effective := func(cfg *resolve.Config) {
		if cfg != nil && cfg.Harness.ReasoningLevel.State == resolve.Set {
			pos := cfg.Harness.ReasoningLevel.Source.Pos
			used[pos] = append(used[pos], cfg.Harness.Type.Value)
		}
	}
	for _, w := range res.Workers {
		effective(&w.Config)
	}
	for _, a := range res.Automations {
		effective(a.Config)
	}
	report := func(f spec.Field[spec.Harness]) {
		h, ok := f.Get()
		if !ok {
			return
		}
		level, ok := h.ReasoningLevel.Get()
		if !ok {
			return
		}
		types := used[h.ReasoningLevel.KeyPos()]
		if len(types) == 0 {
			t, _ := h.Type.Get()
			types = []string{t}
		}
		for _, t := range types {
			// The descriptor's own mapping, so validation and runs agree.
			d := harness.Builtin.DescribeOrDefault(t)
			if _, err := d.Effort(level); err != nil {
				addPolicy(c, diag.PolicyReasoningLevelUnsupported, h.ReasoningLevel.Pos(),
					fmt.Sprintf("reasoningLevel %q is %s, which has no such effort level", level, unsupportedV1),
					"use "+orList(d.Efforts)+", or remove reasoningLevel")
				return
			}
		}
	}
	if env.manifest != nil {
		if wd, ok := env.manifest.WorkerDefaults.Get(); ok {
			report(wd.Harness)
		}
	}
	for _, w := range env.f.Workers() {
		report(w.Harness)
	}
	for _, a := range env.f.Automations() {
		report(a.Harness)
	}
}

// envNameRE is what a secret name must match: fctl v1 injects each secret
// as an environment variable of the same name.
var envNameRE = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

func reportSecretName(c *diag.Collector, owner string, name spec.Field[string]) {
	v, ok := name.Get()
	if !ok || envNameRE.MatchString(v) {
		return
	}
	addPolicy(c, diag.PolicySecretNameNotEnv, name.Pos(),
		fmt.Sprintf("%s uses secret %q, which is %s: fctl v1 injects each secret as an environment variable of the same name, so names must match %s",
			owner, v, unsupportedV1, envNameRE),
		"rename the secret to letters, digits and underscores, not starting with a digit (such as "+envName(v)+")")
}

// envName suggests an environment variable name for a secret name.
func envName(v string) string {
	b := []byte(strings.ToUpper(v))
	for i, ch := range b {
		if (ch < 'A' || ch > 'Z') && (ch < '0' || ch > '9') {
			b[i] = '_'
		}
	}
	s := string(b)
	if s == "" || (s[0] >= '0' && s[0] <= '9') {
		s = "_" + s
	}
	return s
}

func reportSecretList(c *diag.Collector, owner string, f spec.Field[[]spec.Field[string]]) {
	for _, n := range f.Value() {
		reportSecretName(c, owner, n)
	}
}

func reportAuthSecret(c *diag.Collector, owner string, f spec.Field[spec.Harness]) {
	if h, ok := f.Get(); ok {
		if a, ok := h.Auth.Get(); ok {
			reportSecretName(c, owner+"'s harness.auth", a.SecretName)
		}
	}
}

func checkSecretNamePolicy(env *checkEnv, c *diag.Collector) {
	if m := env.manifest; m != nil {
		if wd, ok := m.WorkerDefaults.Get(); ok {
			reportSecretList(c, "workerDefaults", wd.Secrets)
			reportAuthSecret(c, "workerDefaults", wd.Harness)
		}
		if sd, ok := m.ScorerDefaults.Get(); ok {
			reportSecretList(c, "scorerDefaults", sd.Secrets)
		}
	}
	for _, w := range env.f.Workers() {
		owner := fmt.Sprintf("worker %q", w.Name)
		reportSecretList(c, owner, w.Secrets)
		reportAuthSecret(c, owner, w.Harness)
	}
	for _, a := range env.f.Automations() {
		owner := fmt.Sprintf("automation %q", a.Name)
		reportSecretList(c, owner, a.Secrets)
		reportAuthSecret(c, owner, a.Harness)
	}
	for _, s := range env.f.Scorers() {
		reportSecretList(c, fmt.Sprintf("scorer %q", s.Slug), s.Secrets)
	}
	for _, s := range env.f.Suites() {
		for _, cfg := range s.Configurations.Value() {
			for _, wo := range cfg.Workers.Value() {
				reportAuthSecret(c, fmt.Sprintf("benchmark suite %q", s.Slug), wo.Harness)
			}
		}
	}
}

const (
	githubForge = "github"
	githubHost  = "github.com"
)

func checkCodeForgePolicy(env *checkEnv, c *diag.Collector) {
	if m := env.manifest; m != nil {
		for _, item := range m.CodeForges.Value() {
			if v, ok := item.Get(); ok && v != githubForge {
				addPolicy(c, diag.PolicyCodeForgeUnsupported, item.Pos(),
					fmt.Sprintf("code forge %q is %s, which works only with %q", v, unsupportedV1, githubForge),
					fmt.Sprintf("remove %q from codeForges", v))
			}
		}
		for _, r := range m.Repositories.Value() {
			if v, ok := r.CodeForge.Get(); ok && v != githubForge {
				addPolicy(c, diag.PolicyCodeForgeUnsupported, r.CodeForge.Pos(),
					fmt.Sprintf("repository %s/%s is on code forge %q; code forges other than %q are %s", r.Owner.Value(), r.Name.Value(), v, githubForge, unsupportedV1),
					"use codeForge: github, or remove the repository")
			}
		}
	}
	// requiredRepos and hook repository references are not reported: each one
	// matches a declared repository (reported at its declaration) or fires
	// repo.not-declared.
	for _, s := range env.f.Suites() {
		for _, t := range env.f.Tasks(s.Slug) {
			for _, pin := range t.StartingRepoRefs.Value() {
				switch pin.Form {
				case spec.PinObject:
					if v, ok := pin.CodeForge.Get(); ok && v != githubForge {
						addPolicy(c, diag.PolicyCodeForgeUnsupported, pin.CodeForge.Pos(),
							fmt.Sprintf("code forge %q is %s, which works only with %q", v, unsupportedV1, githubForge),
							"use codeForge: github")
					}
				case spec.PinShorthand:
					if !strings.EqualFold(pin.Host, githubHost) {
						addPolicy(c, diag.PolicyCodeForgeUnsupported, pin.Pos,
							fmt.Sprintf("starting repository host %q is %s, which checks out only from %s", pin.Host, unsupportedV1, githubHost),
							"pin a repository on github.com")
					}
				}
			}
		}
	}
}

// checkBenchPinPolicy reports a starting repo ref whose repository the
// factory does not declare: fctl clones declared repositories only, into
// their declared layout.
func checkBenchPinPolicy(env *checkEnv, c *diag.Collector) {
	declared := func(owner, name string) bool {
		if env.manifest == nil {
			return false
		}
		for _, r := range env.manifest.Repositories.Value() {
			if strings.EqualFold(r.Owner.Value(), owner) && strings.EqualFold(r.Name.Value(), name) {
				return true
			}
		}
		return false
	}
	for _, s := range env.f.Suites() {
		for _, t := range env.f.Tasks(s.Slug) {
			for _, pin := range t.StartingRepoRefs.Value() {
				owner, name := pin.Owner.Value(), pin.Repo.Value()
				if owner == "" || name == "" || declared(owner, name) {
					continue
				}
				addPolicy(c, diag.PolicyBenchPinRepoUndeclared, pin.Pos,
					fmt.Sprintf("benchmark task %q pins %s/%s, which the factory does not declare; this is %s, which clones only declared repositories", t.Slug, owner, name, unsupportedV1),
					fmt.Sprintf("add %s/%s to repositories in factory.yaml (deferred: true keeps it out of ordinary runs), or remove the pin", owner, name))
			}
		}
	}
}

// checkScorerNamePolicy reports a scorer whose directory or name is
// "correctness" when the factory has benchmark suites: fctl's built-in
// correctness scorer judges every trial under that name, and the two sets of
// scores would mix.
func checkScorerNamePolicy(env *checkEnv, c *diag.Collector) {
	if len(env.f.Suites()) == 0 {
		return
	}
	for _, s := range env.f.Scorers() {
		pos := s.Pos
		switch {
		case strings.EqualFold(s.Name.Value(), "correctness"):
			pos = s.Name.Pos()
		case strings.EqualFold(s.Slug, "correctness"):
		default:
			continue
		}
		addPolicy(c, diag.PolicyScorerNameReserved, pos,
			fmt.Sprintf("scorer %q (scorers/%s) uses the name of fctl's built-in correctness scorer, which judges every benchmark trial; this is %s, which keeps the two sets of scores apart by name", s.Name.Value(), s.Slug, unsupportedV1),
			"rename the scorer and its directory, for example to criteria")
	}
}

// checkScorerToolsPolicy reports a scorer whose effective secrets or MCP
// servers (its own or scorerDefaults') are not empty while it has no
// effective runner: it is judged by a classification call, which has no
// tools, so they are never used.
func checkScorerToolsPolicy(env *checkEnv, c *diag.Collector) {
	if len(env.f.Scorers()) == 0 {
		return
	}
	res := resolve.Resolve(env.f)
	for _, s := range env.f.Scorers() {
		rs, ok := res.Scorer(s.Slug)
		if !ok || (rs.Config.Runner.State == resolve.Set && rs.Config.Runner.Value != "") {
			continue
		}
		var what []string
		pos := s.Pos
		if v := rs.Config.Secrets; v.State == resolve.Set && len(v.Value) > 0 {
			what = append(what, "secrets ("+string(v.Source.Level)+")")
			if v.Source.Level == resolve.LevelScorer {
				pos = s.Secrets.KeyPos()
			}
		}
		if v := rs.Config.MCPServers; v.State == resolve.Set && len(v.Value) > 0 {
			what = append(what, "mcpServers ("+string(v.Source.Level)+")")
			if v.Source.Level == resolve.LevelScorer && pos == s.Pos {
				pos = s.MCPServers.KeyPos()
			}
		}
		if len(what) == 0 {
			continue
		}
		addPolicy(c, diag.PolicyScorerToolsWithoutRunner, pos,
			fmt.Sprintf("scorer %q has %s but no runner; giving a scorer tools without a runner is %s, which judges such a scorer with a single model call that has no tools, so they are never used", s.Name.Value(), strings.Join(what, " and "), unsupportedV1),
			"give the scorer (or scorerDefaults) a runner to judge it in a sandbox with them, or remove them")
	}
}

func checkAutomationsPolicy(env *checkEnv, c *diag.Collector) {
	for _, a := range env.f.Automations() {
		if !a.Enabled.Or(true) {
			continue
		}
		pos := a.Triggers.KeyPos()
		if !a.Triggers.IsSet() {
			pos = a.Pos
		}
		addPolicy(c, diag.PolicyAutomationWillNotFire, pos,
			fmt.Sprintf("automation %q is valid Open Factory Spec but will not fire in fctl v1: v1 has no trigger runtime, so its triggers are never evaluated", a.Name),
			"start the work from the terminal instead, or set enabled: false to silence this warning")
	}
}

func checkWebhooksPolicy(env *checkEnv, c *diag.Collector) {
	for _, w := range env.f.Webhooks() {
		if !w.Enabled.Or(true) {
			continue
		}
		addPolicy(c, diag.PolicyWebhookWillNotFire, w.Pos,
			fmt.Sprintf("webhook %q is valid Open Factory Spec but will not receive deliveries in fctl v1: v1 runs no webhook server", w.Name),
			"set enabled: false to silence this warning")
	}
}
