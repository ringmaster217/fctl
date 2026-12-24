package engine

import (
	"context"
	"errors"
	"strings"
	"testing"

	hfake "github.com/ringmaster217/fctl/pkg/harness/fake"
	"github.com/ringmaster217/fctl/pkg/router"
	"github.com/ringmaster217/fctl/pkg/store"
)

// TestRunWithOverrides runs with a configuration's model override: the
// session gets the override's model and the record keeps the overrides.
func TestRunWithOverrides(t *testing.T) {
	e := newEnv(t, nil)
	e.harness.Script = fix()
	o := &store.Overrides{Configuration: "haiku", Workers: []store.WorkerOverride{{Worker: "foreman", Model: "claude-haiku-5-5"}}}
	rec, _, err := e.run(TaskRequest{Deliver: "report", Overrides: o})
	if err != nil {
		t.Fatal(err)
	}
	if req := e.harness.Requests()[0]; req.Model != "claude-haiku-5-5" {
		t.Errorf("model %q", req.Model)
	}
	got, _ := e.store.GetRun(context.Background(), rec.ID)
	if got.Overrides == nil || got.Overrides.Configuration != "haiku" || got.Overrides.Workers[0].Model != "claude-haiku-5-5" {
		t.Errorf("stored overrides %+v", got.Overrides)
	}
	// An override of a worker that does not exist is a usage error.
	_, _, err = e.run(TaskRequest{Deliver: "report", Overrides: &store.Overrides{Configuration: "x", Workers: []store.WorkerOverride{{Worker: "ghost", Model: "m"}}}})
	if !errors.Is(err, ErrUsage) {
		t.Errorf("ghost worker: %v", err)
	}
}

// TestHarnessOverrideSelectsToken checks that a harness override's auth
// picks the token: a secret the factory never names.
func TestHarnessOverrideSelectsToken(t *testing.T) {
	e := newEnv(t, nil)
	if err := e.secrets.Set("OTHER_TOKEN", "sk-ant-oat01-othertoken"); err != nil {
		t.Fatal(err)
	}
	e.harness.Script = fix()
	o := &store.Overrides{Configuration: "opus", Workers: []store.WorkerOverride{{Worker: "foreman",
		Harness: &store.HarnessOverride{Type: "claude-code", Model: "claude-opus-5-5", Auth: &store.HarnessAuth{Source: "secret", SecretName: "OTHER_TOKEN"}}}}}
	if _, _, err := e.run(TaskRequest{Deliver: "report", Overrides: o}); err != nil {
		t.Fatal(err)
	}
	req := e.harness.Requests()[0]
	if req.Credential != "sk-ant-oat01-othertoken" || req.Model != "claude-opus-5-5" {
		t.Errorf("request credential %q model %q", req.Credential, req.Model)
	}
}

// TestPreflightPerConfiguration checks Engine.Preflight: it passes with
// the default token, fails when a configuration selects a missing secret,
// and leaves no run and no containers behind.
func TestPreflightPerConfiguration(t *testing.T) {
	e := newEnv(t, nil)
	ctx := context.Background()
	req := TaskRequest{FactoryDir: e.dir, Task: "bench", Deliver: "report"}
	if err := e.engine.Preflight(ctx, req); err != nil {
		t.Fatalf("factory configuration: %v", err)
	}
	req.Overrides = &store.Overrides{Configuration: "opus", Workers: []store.WorkerOverride{{Worker: "foreman",
		Harness: &store.HarnessOverride{Type: "claude-code", Model: "claude-opus-5-5", Auth: &store.HarnessAuth{Source: "secret", SecretName: "MISSING_TOKEN"}}}}}
	err := e.engine.Preflight(ctx, req)
	var pe *PreflightError
	if !errors.As(err, &pe) || !strings.Contains(err.Error(), "MISSING_TOKEN") {
		t.Fatalf("missing secret: %v", err)
	}
	runs, _ := e.store.ListRuns(ctx, store.ListOptions{All: true})
	if len(runs) != 0 {
		t.Errorf("preflight created runs: %v", runs)
	}
	e.noLeftovers()
}

// TestResumeReappliesOverrides pauses a run that has overrides and checks
// the resumed stage still gets the configuration's model.
func TestResumeReappliesOverrides(t *testing.T) {
	rt := &router.Fake{Gates: map[string][]bool{"schema": {true}}, Edges: map[string][]string{"spec": {"build"}}}
	e := gatedEnv(t, rt, nil)
	e.harness.Scripts = []hfake.Script{stage("Adds a column.", "s1"), stage("Built it.", "s2")}
	o := &store.Overrides{Configuration: "haiku", Workers: []store.WorkerOverride{{Worker: "foreman", Model: "claude-haiku-5-5"}}}
	rec, _, err := e.run(TaskRequest{Deliver: "report", Overrides: o})
	if !errors.Is(err, ErrPaused) {
		t.Fatal(err)
	}
	e.engine.Gates = &responder{answers: []string{"ship it"}}
	rec, err = e.engine.Resume(context.Background(), rec.ID, ResumeOptions{Answer: &Answer{Text: "approved", Source: "flag"}})
	if err != nil {
		t.Fatal(err)
	}
	reqs := e.harness.Requests()
	if len(reqs) != 2 || reqs[0].Model != "claude-haiku-5-5" || reqs[1].Model != "claude-haiku-5-5" {
		t.Fatalf("models %q", []string{reqs[0].Model, reqs[len(reqs)-1].Model})
	}
	if rec.Overrides == nil || rec.Overrides.Configuration != "haiku" {
		t.Errorf("record overrides %+v", rec.Overrides)
	}
}
