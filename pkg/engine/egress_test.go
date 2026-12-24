package engine

import (
	"context"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"testing"

	"github.com/ringmaster217/fctl/pkg/events"
	hfake "github.com/ringmaster217/fctl/pkg/harness/fake"
	"github.com/ringmaster217/fctl/pkg/llm"
	"github.com/ringmaster217/fctl/pkg/resolve"
	"github.com/ringmaster217/fctl/pkg/sandbox"
	"github.com/ringmaster217/fctl/pkg/sandbox/fake"
	"github.com/ringmaster217/fctl/pkg/score"
	"github.com/ringmaster217/fctl/pkg/store"
	"github.com/ringmaster217/fctl/pkg/validate"
)

// policyWorker is the foreman with an allowlist.
const policyWorker = `---
workerRole: foreman
networkPolicy:
  allowedHosts: [registry.npmjs.org]
---
You are the foreman. Fix what you are asked to fix.
`

// egressEnv is an env whose fake backend can report egress and whose
// utility container gets the egress the engine asks for.
func egressEnv(t *testing.T, extra map[string]string) *env {
	t.Helper()
	e := newEnv(t, extra)
	e.engine.EgressImage = func() (string, error) { return "fctl-egress:test", nil }
	return e
}

// egressSpecs returns the Start and RunOnce specs that had Spec.Egress, by
// role.
func egressSpecs(e *env) map[string][]*sandbox.Egress {
	out := map[string][]*sandbox.Egress{}
	for _, c := range e.backend.Calls() {
		if (c.Op == "Start" || c.Op == "RunOnce") && c.Spec.Egress != nil {
			out[c.Spec.Role] = append(out[c.Spec.Role], c.Spec.Egress)
		}
	}
	return out
}

func eventsOf[T any](evs []events.Event) []T {
	var out []T
	for _, ev := range evs {
		if d, ok := ev.Data.(T); ok {
			out = append(out, d)
		}
	}
	return out
}

// deny reports one denied request for each command that mentions host.
func deny(host string) func(sandbox.Spec, []string) []sandbox.Decision {
	return func(_ sandbox.Spec, cmd []string) []sandbox.Decision {
		if !strings.Contains(strings.Join(cmd, " "), host) {
			return nil
		}
		return []sandbox.Decision{{Method: "CONNECT", Host: host, Port: 443, Rule: "not-listed"}}
	}
}

func TestNoPolicyNoEgress(t *testing.T) {
	e := egressEnv(t, nil)
	e.harness.Script = fix()
	rec, evs, err := e.run(TaskRequest{})
	if err != nil || rec.Status != store.StatusSucceeded {
		t.Fatalf("%v %+v", err, rec)
	}
	for _, c := range e.backend.Calls() {
		if c.Spec.Egress != nil {
			t.Errorf("%s of a %s container has Egress %+v", c.Op, c.Spec.Role, c.Spec.Egress)
		}
		if c.Op == "EnsureImage" && strings.Contains(c.Spec.Image, "egress") {
			t.Errorf("preflight pulled the egress image without a policy")
		}
	}
	if s := eventsOf[events.EgressStartedData](evs); len(s) != 0 {
		t.Errorf("egress.started %+v", s)
	}
}

func TestDenyAllWorker(t *testing.T) {
	e := egressEnv(t, map[string]string{"factory.yaml": factoryYAML + "networkPolicy: {}\n"})
	e.harness.Script = fix()
	rec, evs, err := e.run(TaskRequest{})
	if err != nil || rec.Status != store.StatusSucceeded {
		t.Fatalf("%v %+v", err, rec)
	}
	agents := egressSpecs(e)[sandbox.RoleAgent]
	if len(agents) != 1 {
		t.Fatalf("agent egress %+v", egressSpecs(e))
	}
	if got := agents[0].Policy.Effective(); !slices.Equal(got, []string{"api.anthropic.com"}) {
		t.Errorf("deny-all allows %v", got)
	}
	if agents[0].Tag != store.ArtifactEgress {
		t.Errorf("tag %q", agents[0].Tag)
	}
	st := eventsOf[events.EgressStartedData](evs)
	if len(st) != 1 || st[0].Container != events.EgressAgent || st[0].Policy != agents[0].Policy.Hash() || !strings.HasPrefix(st[0].Source, "factory.yaml:13") {
		t.Errorf("egress.started %+v", st)
	}
	// Preflight checked the egress image.
	if !slices.ContainsFunc(e.backend.Calls(), func(c fake.Call) bool { return c.Op == "EnsureImage" && c.Spec.Image == "fctl-egress:test" }) {
		t.Errorf("preflight did not pull the egress image: %+v", e.backend.Calls())
	}
	e.noLeftovers()
}

// TestSetupFailureUnderPolicyNoDenial: a setup failure under a policy with
// nothing denied hints that the tool may ignore the proxy.
func TestSetupFailureUnderPolicyNoDenial(t *testing.T) {
	runner := strings.Replace(runnerYAML, "echo installing", "echo offline >&2; exit 7", 1)
	e := egressEnv(t, map[string]string{"workers/foreman/worker.md": policyWorker, "runners/linux.yaml": runner})
	e.harness.Script = fix()
	rec, _, err := e.run(TaskRequest{})
	if err == nil || rec.Reason != ReasonSetup {
		t.Fatalf("%v %+v", err, rec)
	}
	if rec.Hint != proxyHint || rec.Docs != "docs/troubleshooting.md#setup-failed" {
		t.Errorf("hint %q, docs %q", rec.Hint, rec.Docs)
	}
}

func TestAllowlistedWorkerSetupDenial(t *testing.T) {
	runner := strings.Replace(runnerYAML, "echo installing", "echo fetching pypi.org >&2; exit 7", 1)
	e := egressEnv(t, map[string]string{"workers/foreman/worker.md": policyWorker, "runners/linux.yaml": runner})
	e.backend.EgressDecisions = deny("pypi.org")
	e.harness.Script = fix()
	rec, evs, err := e.run(TaskRequest{})
	if err == nil || rec.Reason != ReasonSetup {
		t.Fatalf("%v %+v", err, rec)
	}
	if !strings.Contains(rec.Error, "the egress proxy denied pypi.org") || !strings.Contains(rec.Error, "exited 7") {
		t.Errorf("error %q", rec.Error)
	}
	// The advice is the run's hint, not part of the cause (T82).
	if !strings.Contains(rec.Hint, "If the stage needs pypi.org, add it to networkPolicy.allowedHosts") || rec.Docs != "docs/troubleshooting.md#egress-denied" {
		t.Errorf("hint %q, docs %q", rec.Hint, rec.Docs)
	}
	agents := egressSpecs(e)[sandbox.RoleAgent]
	if len(agents) != 1 || !slices.Equal(agents[0].Policy.Effective(), []string{"api.anthropic.com", "registry.npmjs.org"}) {
		t.Fatalf("agent egress %+v", agents)
	}
	dn := eventsOf[events.EgressDeniedData](evs)
	if len(dn) != 1 || dn[0].Host != "pypi.org" || dn[0].Port != 443 || dn[0].Count != 1 || dn[0].Rule != "not-listed" || dn[0].Tag != store.ArtifactEgress {
		t.Errorf("egress.denied %+v", dn)
	}
	// The decision log is an artifact of the run.
	rc, err := e.store.OpenArtifact(context.Background(), rec.ID, store.ArtifactEgress)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(rc)
	_ = rc.Close()
	if !strings.Contains(string(b), `"host":"pypi.org"`) || strings.Count(string(b), "\n") != 1 {
		t.Errorf("egress log %q", b)
	}
	e.noLeftovers()
}

func TestScriptGateUnderPolicy(t *testing.T) {
	bp := `networkPolicy:
  allowedHosts: [api.example.com]
blueprint:
  worker: foreman
  start:
    to: implement
  stages:
    implement:
      worker: foreman
      prompt: Implement the change.
      gates:
        tests:
          prompt: The checks must pass.
          outputs: pass or fail
          x-fctl: {script: 'echo calling evil.example; exit 3'}
      to:
        - {stage: end, when: the checks pass, x-fctl: {exitCode: 0}}
        - {stage: end, when: the checks fail, x-fctl: {exitCode: any}}
`
	e := deliveryEnv(t, bp, writes("impl.txt", "Implemented."))
	e.engine.EgressImage = func() (string, error) { return "fctl-egress:test", nil }
	e.backend.EgressDecisions = deny("evil.example")
	rec, evs, err := e.run(TaskRequest{Deliver: "report"})
	if err != nil {
		t.Fatalf("%v; flow %v", err, flow(evs))
	}
	// The gate's container shares the agent's role; its tag names the gate.
	var scriptEg []*sandbox.Egress
	for _, c := range e.backend.Calls() {
		if c.Op == "Start" && c.Spec.Egress != nil && strings.Contains(c.Spec.Egress.Tag, "tests") {
			scriptEg = append(scriptEg, c.Spec.Egress)
		}
	}
	if len(scriptEg) != 1 || !slices.Equal(scriptEg[0].Policy.Effective(), []string{"api.anthropic.com", "api.example.com"}) {
		t.Fatalf("script egress %+v", egressSpecs(e))
	}
	var gate []events.EgressStartedData
	for _, d := range eventsOf[events.EgressStartedData](evs) {
		if d.Container == events.EgressScript {
			gate = append(gate, d)
		}
	}
	if len(gate) != 1 || gate[0].Gate != "tests" || gate[0].Attempt != 1 {
		t.Errorf("gate egress.started %+v", gate)
	}
	dn := eventsOf[events.EgressDeniedData](evs)
	if len(dn) != 1 || dn[0].Host != "evil.example" || dn[0].Gate != "tests" || dn[0].Container != events.EgressScript {
		t.Errorf("egress.denied %+v", dn)
	}
	if rec.Status != store.StatusSucceeded {
		t.Errorf("record %+v", rec)
	}
	e.noLeftovers()
}

func TestUtilityPlatformOnly(t *testing.T) {
	e := egressEnv(t, map[string]string{"factory.yaml": factoryYAML + "networkPolicy: {}\n" + pipeline("build", "review")})
	e.harness.Scripts = []hfake.Script{writes("main.go", "Built it."), writes("fix.go", "Reviewed.")}
	var asked []*sandbox.Egress
	model := e.engine.Model
	e.engine.Model = func(ctx context.Context, mr ModelRequest) (llm.Completer, error) {
		asked = append(asked, mr.Egress)
		return model(ctx, mr)
	}
	if _, evs, err := e.run(TaskRequest{Deliver: "report"}); err != nil {
		t.Fatalf("%v; flow %v", err, flow(evs))
	}
	if len(asked) == 0 {
		t.Fatal("the run started no utility container")
	}
	for _, eg := range asked {
		if eg == nil || !slices.Equal(eg.Policy.Effective(), []string{"api.anthropic.com"}) {
			t.Errorf("utility egress %+v", eg)
		}
	}
}

func TestProxyFailsToStart(t *testing.T) {
	proxyDown := fmt.Errorf("%w: the egress image is missing", sandbox.ErrEgress)
	t.Run("stage", func(t *testing.T) {
		e := egressEnv(t, map[string]string{"workers/foreman/worker.md": policyWorker})
		// The utility container gets past preflight; the stage's does not.
		model := e.engine.Model
		e.engine.Model = func(ctx context.Context, mr ModelRequest) (llm.Completer, error) {
			mr.Egress = nil
			return model(ctx, mr)
		}
		e.backend.EgressError = proxyDown
		e.harness.Script = fix()
		rec, _, err := e.run(TaskRequest{})
		if err == nil || rec == nil || rec.Status != store.StatusFailed || rec.Reason != ReasonSandbox || !strings.Contains(rec.Error, "egress proxy failed") {
			t.Fatalf("%v %+v", err, rec)
		}
		// No fallback: no agent container ran without the policy.
		for _, c := range e.backend.Calls() {
			if c.Op == "Start" && c.Spec.Role == sandbox.RoleAgent && c.Spec.Egress == nil {
				t.Errorf("an agent container started with full egress")
			}
		}
		if len(e.harness.Requests()) != 0 {
			t.Error("the agent ran")
		}
		e.noLeftovers()
	})
	t.Run("preflight", func(t *testing.T) {
		e := egressEnv(t, map[string]string{"workers/foreman/worker.md": policyWorker})
		e.backend.EgressError = proxyDown
		e.harness.Script = fix()
		_, _, err := e.run(TaskRequest{})
		if err == nil || !strings.Contains(err.Error(), "egress proxy failed") {
			t.Fatalf("%v", err)
		}
		if len(e.harness.Requests()) != 0 {
			t.Error("the agent ran")
		}
		e.noLeftovers()
	})
}

func TestSandboxedJudgeUnderFactoryPolicy(t *testing.T) {
	e, rec, h, _ := judgeEnv(t)
	// The factory's top-level policy, written after the run, as a scoring
	// pass reads the factory as it is now.
	j := rejudge(t, e, factoryYAML+"networkPolicy:\n  allowedHosts: [pkg.go.dev]\n"+pipeline("build", "review"))
	e.backend.EgressDecisions = func(spec sandbox.Spec, cmd []string) []sandbox.Decision {
		if spec.Role != sandbox.RoleAgent || !strings.Contains(strings.Join(cmd, " "), "installing") {
			return nil
		}
		return []sandbox.Decision{{Method: "CONNECT", Host: "pkg.go.dev", Port: 443, Allowed: true, Rule: "allowedHosts"},
			{Method: "CONNECT", Host: "evil.example", Port: 443, Rule: "not-listed"}}
	}
	e.harness.Scripts = []hfake.Script{sees("pass", "j1", "main.go")}
	target := score.Target{Kind: store.TargetTask}
	req := judgeReq(rec, h, target)
	if _, err := j.Judge(context.Background(), req); err != nil {
		t.Fatal(err)
	}
	var judgeEg []*sandbox.Egress
	for _, c := range e.backend.Calls() {
		if c.Op == "Start" && c.Spec.Role == sandbox.RoleAgent && c.Spec.RunID != rec.ID {
			judgeEg = append(judgeEg, c.Spec.Egress)
		}
	}
	if len(judgeEg) != 1 || judgeEg[0] == nil || !slices.Equal(judgeEg[0].Policy.Effective(), []string{"api.anthropic.com", "pkg.go.dev"}) {
		t.Fatalf("judge egress %+v", judgeEg)
	}
	name := req.Artifact + "." + store.KindEgress
	rc, err := e.store.OpenArtifact(context.Background(), rec.ID, name)
	if err != nil {
		t.Fatalf("judge egress log %s: %v", name, err)
	}
	b, _ := io.ReadAll(rc)
	_ = rc.Close()
	if !strings.Contains(string(b), "evil.example") || !strings.Contains(string(b), "pkg.go.dev") {
		t.Errorf("judge egress log %q", b)
	}
	e.noLeftovers()
}

func TestSandboxedJudgeDenialInError(t *testing.T) {
	e, rec, h, _ := judgeEnv(t)
	j := rejudge(t, e, factoryYAML+"networkPolicy: {}\n"+pipeline("build", "review"))
	e.backend.EgressDecisions = func(spec sandbox.Spec, cmd []string) []sandbox.Decision {
		if spec.Role != sandbox.RoleAgent || !strings.Contains(strings.Join(cmd, " "), "installing") {
			return nil
		}
		return []sandbox.Decision{{Method: "CONNECT", Host: "evil.example", Port: 443, Rule: "not-listed"}}
	}
	s := sees("pass", "j1")
	s.WaitErr = errors.New("the session crashed")
	e.harness.Scripts = []hfake.Script{s}
	_, err := j.Judge(context.Background(), judgeReq(rec, h, score.Target{Kind: store.TargetTask}))
	if err == nil || !strings.Contains(err.Error(), "the egress proxy denied evil.example") {
		t.Fatalf("%v", err)
	}
}

// rejudge rewrites factory.yaml and returns a sandboxed judge reading it.
func rejudge(t *testing.T, e *env, factory string) score.Sandboxed {
	t.Helper()
	write(t, e.dir, map[string]string{"factory.yaml": factory})
	e.engine.EgressImage = func() (string, error) { return "fctl-egress:test", nil }
	res, err := validate.Run(e.dir)
	if err != nil || res.Summary.Errors > 0 {
		t.Fatalf("factory: %v %+v", err, res)
	}
	return score.Sandboxed{Runner: &JudgeAgents{E: e.engine, F: res.Factory, Res: resolve.Resolve(res.Factory)}}
}
