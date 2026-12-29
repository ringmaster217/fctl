package engine

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/ringmaster217/fctl/pkg/harness"
	hfake "github.com/ringmaster217/fctl/pkg/harness/fake"
	"github.com/ringmaster217/fctl/pkg/llm"
	"github.com/ringmaster217/fctl/pkg/router"
	"github.com/ringmaster217/fctl/pkg/sandbox"
	"github.com/ringmaster217/fctl/pkg/secrets"
)

const mixedBlueprint = `blueprint:
  worker: foreman
  start:
    to: plan
  stages:
    plan:
      worker: foreman
      prompt: Plan it.
      to: build
    build:
      worker: builder
      prompt: Build it.
      to: end
`

const copilotWorkerMD = `---
workerRole: implement
harness:
  type: copilot
  model: claude-haiku-5.5
---
You build what the foreman planned.
`

const copilotToken = "github_pat_copilottesttoken"

// mixedEnv is a factory whose foreman runs on Claude Code and whose builder
// runs on Copilot CLI, under a network policy.
func mixedEnv(t *testing.T) (*env, *hfake.Harness, *[]ModelRequest) {
	t.Helper()
	e := newEnv(t, map[string]string{
		"factory.yaml":              factoryYAML + "networkPolicy:\n  allowedHosts: [example.com]\n" + mixedBlueprint,
		"workers/builder/worker.md": copilotWorkerMD,
	})
	e.engine.EgressImage = func() (string, error) { return "fctl-egress:test", nil }
	cp := &hfake.Harness{TypeName: harness.Copilot}
	if err := e.engine.Harnesses.Register(cp); err != nil {
		t.Fatal(err)
	}
	e.engine.Router = func(llm.Completer, router.Config) router.Router {
		return &router.Fake{Edges: map[string][]string{"plan": {"build"}}}
	}
	var mu sync.Mutex
	models := &[]ModelRequest{}
	inner := e.engine.Model
	e.engine.Model = func(ctx context.Context, mr ModelRequest) (llm.Completer, error) {
		mu.Lock()
		*models = append(*models, mr)
		mu.Unlock()
		return inner(ctx, mr)
	}
	return e, cp, models
}

// TestTwoHarnesses: each worker's sessions, token check and egress follow its
// own harness.
func TestTwoHarnesses(t *testing.T) {
	e, cp, models := mixedEnv(t)
	if err := e.secrets.Set(secrets.CopilotToken, copilotToken); err != nil {
		t.Fatal(err)
	}
	e.harness.Scripts = []hfake.Script{stage("Planned.", "s1")}
	cp.Scripts = []hfake.Script{stage("Built.", "s2")}
	rec, _, err := e.run(TaskRequest{Deliver: "report"})
	if err != nil {
		t.Fatal(err)
	}
	if got := stagePath(rec); !slices.Equal(got, []string{"plan", "build"}) {
		t.Fatalf("path %v", got)
	}
	claude, copilot := e.harness.Requests(), cp.Requests()
	if len(claude) != 1 || claude[0].Credential != "sk-ant-oat01-testtoken" || claude[0].Model != "claude-sonnet-5-5" {
		t.Errorf("claude sessions %+v", claude)
	}
	if len(copilot) != 1 || copilot[0].Credential != copilotToken || copilot[0].Model != "claude-haiku-5.5" {
		t.Errorf("copilot sessions %+v", copilot)
	}
	var checked []string
	for _, m := range *models {
		checked = append(checked, m.Harness+" "+m.Token)
		if m.Egress == nil || slices.Contains(m.Egress.Policy.Platform, "api.anthropic.com") != (m.Harness == harness.ClaudeCode) {
			t.Errorf("%s utility egress %+v", m.Harness, m.Egress)
		}
	}
	if want := []string{"claude-code sk-ant-oat01-testtoken", "copilot " + copilotToken}; !slices.Equal(checked, want) {
		t.Errorf("token checks %v, want %v", checked, want)
	}
	var platforms [][]string
	for _, eg := range egressSpecs(e)[sandbox.RoleAgent] {
		platforms = append(platforms, eg.Policy.Platform)
	}
	if len(platforms) != 2 || !slices.Contains(platforms[0], "api.anthropic.com") || slices.Contains(platforms[0], "api.github.com") ||
		!slices.Contains(platforms[1], "api.business.githubcopilot.com") || slices.Contains(platforms[1], "api.anthropic.com") {
		t.Errorf("agent platform hosts %v", platforms)
	}
}

func TestTwoHarnessesMissingToken(t *testing.T) {
	e, _, _ := mixedEnv(t)
	_, _, err := e.run(TaskRequest{Deliver: "report"})
	var pe *PreflightError
	if !errors.As(err, &pe) {
		t.Fatalf("err %v", err)
	}
	for _, c := range pe.Report {
		if c.Name == "Copilot CLI token for worker builder" && !c.OK && strings.Contains(c.Detail, "fctl auth login --harness copilot") {
			return
		}
	}
	t.Fatalf("report %+v", pe.Report)
}

// TestTwoHarnessesHints: a sign-in or limit failure names the harness that
// failed.
func TestTwoHarnessesHints(t *testing.T) {
	for _, c := range []struct {
		err  error
		want string
	}{
		{harness.ErrAuth, "Copilot CLI could not sign in. Run `fctl auth login --harness copilot`"},
		{harness.ErrRateLimit, "Your Copilot seat hit its usage limit."},
	} {
		e, cp, _ := mixedEnv(t)
		if err := e.secrets.Set(secrets.CopilotToken, copilotToken); err != nil {
			t.Fatal(err)
		}
		e.harness.Scripts = []hfake.Script{stage("Planned.", "s1")}
		cp.Scripts = []hfake.Script{{WaitErr: c.err}}
		rec, _, err := e.run(TaskRequest{Deliver: "report"})
		if err == nil || !strings.Contains(rec.Hint, c.want) {
			t.Errorf("%v: hint %q", c.err, rec.Hint)
		}
	}

	// Claude Code's hint reads as before.
	e, _, _ := mixedEnv(t)
	if err := e.secrets.Set(secrets.CopilotToken, copilotToken); err != nil {
		t.Fatal(err)
	}
	e.harness.Scripts = []hfake.Script{{WaitErr: harness.ErrAuth}}
	rec, _, _ := e.run(TaskRequest{Deliver: "report"})
	if want := ReasonHint(ReasonAuth, rec.ID); rec.Hint != want {
		t.Errorf("claude hint %q, want %q", rec.Hint, want)
	}
}
