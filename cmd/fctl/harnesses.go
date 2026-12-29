package main

import (
	"context"
	"fmt"

	"github.com/ringmaster217/fctl/pkg/harness"
	hcc "github.com/ringmaster217/fctl/pkg/harness/claudecode"
	"github.com/ringmaster217/fctl/pkg/harness/copilot"
	"github.com/ringmaster217/fctl/pkg/llm"
	llmcc "github.com/ringmaster217/fctl/pkg/llm/claudecode"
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

// startModel pulls the runner image, installs harnessType's harness and
// starts its model-call container.
func startModel(ctx context.Context, b sandbox.Backend, harnessType string, rc workspace.Runner, runID, token string, chain secrets.Provider, eg *sandbox.Egress) (llm.Completer, error) {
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
	}
	return nil, fmt.Errorf("this build of fctl has no model backend for harness %q", harnessType)
}
