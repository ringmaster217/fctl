package main

import (
	"context"
	"fmt"
	"slices"

	"github.com/ringmaster217/fctl/pkg/harness"
	hcc "github.com/ringmaster217/fctl/pkg/harness/claudecode"
	"github.com/ringmaster217/fctl/pkg/harness/copilot"
	"github.com/ringmaster217/fctl/pkg/llm"
	llmcc "github.com/ringmaster217/fctl/pkg/llm/claudecode"
	llmcp "github.com/ringmaster217/fctl/pkg/llm/copilot"
	"github.com/ringmaster217/fctl/pkg/resolve"
	"github.com/ringmaster217/fctl/pkg/sandbox"
	"github.com/ringmaster217/fctl/pkg/secrets"
	"github.com/ringmaster217/fctl/pkg/workspace"
)

// This file is where fctl knows its harness adapters; nothing outside the
// command imports one.

// newRegistry returns a registry with every adapter in this build.
func newRegistry() (*harness.Registry, error) {
	reg := harness.NewRegistry()
	for _, h := range []harness.Harness{hcc.New(), copilot.New()} {
		if err := reg.Register(h); err != nil {
			return nil, err
		}
	}
	return reg, nil
}

// workerHarness is the descriptor of the harness w runs on.
func workerHarness(w *resolve.Worker) harness.Descriptor {
	return harness.Builtin.DescribeOrDefault(harnessType(&w.Config))
}

// workerAuth is w's harness.auth, zero when unset.
func workerAuth(w *resolve.Worker) resolve.HarnessAuth {
	if w.Config.Harness.Auth.State == resolve.Set {
		return w.Config.Harness.Auth.Value
	}
	return resolve.HarnessAuth{}
}

// harnessWorkers returns one worker per harness the factory's workers run
// on: the foreman, then the first of each other harness.
func harnessWorkers(rsl *resolve.Resolution) []*resolve.Worker {
	var out []*resolve.Worker
	add := func(w *resolve.Worker) {
		t := harnessType(&w.Config)
		if harness.Known(t) && !slices.ContainsFunc(out, func(o *resolve.Worker) bool { return harnessType(&o.Config) == t }) {
			out = append(out, w)
		}
	}
	if fw, ok := rsl.Foreman(); ok {
		add(fw)
	}
	for _, w := range rsl.Workers {
		add(w)
	}
	return out
}

// usedHarnesses are the harnesses rsl's workers run on; with a nil rsl,
// outside a factory, the default and every other harness with a stored
// token, or with onlyStored just the latter when there is one.
func usedHarnesses(rsl *resolve.Resolution, p secrets.Provider, onlyStored bool) ([]harness.Descriptor, error) {
	var out []harness.Descriptor
	if rsl != nil {
		for _, w := range harnessWorkers(rsl) {
			out = append(out, workerHarness(w))
		}
	} else {
		stored := 0
		for _, h := range harness.Builtin.Declared() {
			_, ok, err := p.Get(h.TokenSecret)
			if err != nil {
				return nil, err
			}
			if ok {
				stored++
			}
			if ok || h.Type == harness.Default && !onlyStored {
				out = append(out, h)
			}
		}
		if stored == 0 {
			out = nil
		}
	}
	if len(out) == 0 {
		out = []harness.Descriptor{harness.Builtin.DescribeOrDefault(harness.Default)}
	}
	return out, nil
}

// harnessTools returns the tools volume a harness installs into for an
// image platform, and the version it installs.
func harnessTools(harnessType, platform string) (volume, version string, err error) {
	switch harnessType {
	case harness.ClaudeCode:
		volume, err = hcc.ToolsVolumeFor(platform)
		return volume, hcc.Version, err
	case harness.Copilot:
		volume, err = copilot.ToolsVolumeFor(platform)
		return volume, copilot.Version, err
	}
	return "", "", fmt.Errorf("this build of fctl has no adapter for harness %q", harnessType)
}

// startModel pulls the runner image, installs harnessType's harness and
// starts its model-call container. Tests replace it.
var startModel = startHarnessModel

func startHarnessModel(ctx context.Context, b sandbox.Backend, harnessType string, rc workspace.Runner, runID, token string, chain secrets.Provider, eg *sandbox.Egress) (llm.Completer, error) {
	lookup := func(name string) (string, error) {
		ss, err := secrets.Require(chain, []string{name})
		if err != nil {
			return "", err
		}
		return ss[0].Value, nil
	}
	if err := rc.Pull(ctx, b, lookup); err != nil {
		return nil, err
	}
	switch harnessType {
	case harness.ClaudeCode:
		inst, err := hcc.New().Prepare(ctx, b, rc.Platform)
		if err != nil {
			return nil, err
		}
		return llmcc.Start(ctx, b, llmcc.Options{RunID: runID, Image: rc.Image, Platform: rc.Platform, Install: inst, Token: token, Egress: eg})
	case harness.Copilot:
		inst, err := copilot.New().Prepare(ctx, b, rc.Platform)
		if err != nil {
			return nil, err
		}
		return llmcp.Start(ctx, b, llmcp.Options{RunID: runID, Image: rc.Image, Platform: rc.Platform, Install: inst, Token: token, Egress: eg})
	}
	return nil, fmt.Errorf("this build of fctl has no model backend for harness %q", harnessType)
}
