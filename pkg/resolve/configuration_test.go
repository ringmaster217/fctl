package resolve_test

import (
	"testing"

	"github.com/ringmaster217/fctl/pkg/resolve"
)

const benchBlueprint = `blueprint:
  worker: foreman
  start:
    to: build
  stages:
    build:
      worker: builder
      prompt: Build it.
      to: end
`

const benchSuite = `name: Bench
stage: build
configurations:
  - name: opus
    workers:
      - worker: builder
        harness:
          type: claude-code
          model: claude-opus-5-5
          auth:
            source: secret
            secretName: OTHER_TOKEN
  - name: haiku
    workers:
      - worker: builder
        model: claude-haiku-5-5
      - worker: foreman
        model: claude-sonnet-5-5
  - name: no-auth
    workers:
      - worker: builder
        harness:
          type: claude-code
          model: claude-opus-5-5
tasks:
  - one
`

const benchTask = "title: One\nprompt: Do one.\nsuccessCriteria: It is done.\nstartingRepoRefs:\n  - github.com:acme/app@" +
	"4b825dc642cb6eb9a060e54bf8d69288fbee4904\n"

func TestApplyConfiguration(t *testing.T) {
	files := tree(map[string]string{
		"factory.yaml":                      baseFactory + benchBlueprint,
		"benchmarks/bench/suite.yaml":       benchSuite,
		"benchmarks/bench/tasks/one.yaml":   benchTask,
		"benchmarks/plain/suite.yaml":       "name: Plain\nworker: builder\ntasks: [one]\n",
		"benchmarks/plain/tasks/one.yaml":   benchTask,
		"workers/builder/worker.md":         builder("model: builder-model\n"),
		"scorers/quality/scorer.md":         quality(""),
		"automations/nightly/automation.md": nightly(""),
	})
	f := load(t, writeTree(t, files))
	base := resolve.Resolve(f)
	suite, ok := f.Suite("bench")
	if !ok {
		t.Fatal("no suite")
	}
	baseBuilder, _ := base.Worker("builder")

	for _, tc := range []struct {
		name                   string
		worker                 string
		typ, model             string
		modelLevel             resolve.Level
		authState              resolve.State
		authSource, authSecret string
		reasoning              resolve.State
		reasoningValue         string
	}{
		// harness replaces type, model and auth as a group; reasoningLevel is kept
		// (the builder's model shorthand cleared it).
		{name: "opus", worker: "builder", typ: "claude-code", model: "claude-opus-5-5", modelLevel: "benchmark configuration opus",
			authState: resolve.Set, authSource: "secret", authSecret: "OTHER_TOKEN", reasoning: resolve.Cleared},
		// model sets the model and keeps the type and auth.
		{name: "haiku", worker: "builder", typ: "claude-code", model: "claude-haiku-5-5", modelLevel: "benchmark configuration haiku",
			authState: resolve.Cleared},
		// A worker that is not the suite's target (the blueprint's scope worker).
		{name: "haiku", worker: "foreman", typ: "claude-code", model: "claude-sonnet-5-5", modelLevel: "benchmark configuration haiku",
			authState: resolve.Set, authSource: "environment", reasoning: resolve.Set, reasoningValue: "medium"},
		// A harness without auth clears the inherited auth.
		{name: "no-auth", worker: "builder", typ: "claude-code", model: "claude-opus-5-5", modelLevel: "benchmark configuration no-auth",
			authState: resolve.Cleared, reasoning: resolve.Cleared},
	} {
		t.Run(tc.name+"/"+tc.worker, func(t *testing.T) {
			r, err := resolve.ApplyConfiguration(base, suite, tc.name)
			if err != nil {
				t.Fatal(err)
			}
			w, _ := r.Worker(tc.worker)
			h := w.Config.Harness
			if h.Type.Value != tc.typ || h.Model.Value != tc.model || h.Model.Source.Level != tc.modelLevel || !resolve.IsConfigurationLevel(h.Model.Source.Level) {
				t.Errorf("harness %+v", h)
			}
			if h.Model.Source.File != "benchmarks/bench/suite.yaml" || h.Model.Source.Line == 0 {
				t.Errorf("model source %+v", h.Model.Source)
			}
			if h.Auth.State != tc.authState || h.Auth.Value.Source != tc.authSource || h.Auth.Value.SecretName != tc.authSecret {
				t.Errorf("auth %+v", h.Auth)
			}
			if tc.reasoning != 0 && (h.ReasoningLevel.State != tc.reasoning || h.ReasoningLevel.Value != tc.reasoningValue) {
				t.Errorf("reasoning %+v", h.ReasoningLevel)
			}
			if w.Config.Runner != baseBuilder.Config.Runner && tc.worker == "builder" {
				t.Errorf("runner changed: %+v", w.Config.Runner)
			}
		})
	}
	// The base resolution is not changed.
	if b, _ := base.Worker("builder"); b.Config.Harness.Model.Value != "builder-model" {
		t.Errorf("base changed: %+v", b.Config.Harness)
	}

	// The implicit factory configuration of a suite without configurations.
	plain, _ := f.Suite("plain")
	if got := resolve.Configurations(plain); len(got) != 1 || got[0] != resolve.ImplicitConfiguration {
		t.Errorf("configurations %v", got)
	}
	r, err := resolve.ApplyConfiguration(base, plain, resolve.ImplicitConfiguration)
	if err != nil || r != base {
		t.Errorf("implicit configuration: %v (same: %v)", err, r == base)
	}
	if got := resolve.Configurations(suite); len(got) != 3 || got[1] != "haiku" {
		t.Errorf("configurations %v", got)
	}
	if _, err := resolve.ApplyConfiguration(base, suite, "nope"); err == nil {
		t.Error("unknown configuration accepted")
	}
	if _, err := resolve.ApplyOverrides(base, "x", []resolve.WorkerOverride{{Worker: "ghost"}}); err == nil {
		t.Error("override of a missing worker accepted")
	}
}
