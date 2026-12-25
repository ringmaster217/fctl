//go:build live

package router_test

// The live smoke test starts the utility container in Docker and routes
// the README blueprint's triage edges with the API:
//
//	CLAUDE_CODE_OAUTH_TOKEN=... go test -tags live ./pkg/router

import (
	"context"
	"os"
	"runtime"
	"testing"
	"time"

	"github.com/ringmaster217/fctl/pkg/blueprint/walk"
	"github.com/ringmaster217/fctl/pkg/events"
	hcc "github.com/ringmaster217/fctl/pkg/harness/claudecode"
	llmcc "github.com/ringmaster217/fctl/pkg/llm/claudecode"
	"github.com/ringmaster217/fctl/pkg/router"
	"github.com/ringmaster217/fctl/pkg/sandbox"
	"github.com/ringmaster217/fctl/pkg/sandbox/docker"
)

const liveImage = "docker.io/library/node@sha256:d1ad65ef0c4244223de9fb5fb5752cf756231585484fd1de67e1d66e156ca4c5"

func TestLiveTriage(t *testing.T) {
	token := os.Getenv("CLAUDE_CODE_OAUTH_TOKEN")
	if token == "" {
		t.Skip("set CLAUDE_CODE_OAUTH_TOKEN")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	b, err := docker.New()
	if err != nil {
		t.Skipf("docker: %v", err)
	}
	defer func() { _ = b.Close() }()
	plat, err := sandbox.PlatformFor(runtime.GOARCH)
	if err != nil {
		t.Fatal(err)
	}
	if err := b.EnsureImage(ctx, sandbox.Image{Ref: liveImage, Platform: plat}); err != nil {
		t.Fatal(err)
	}
	inst, err := hcc.New().Prepare(ctx, b, plat)
	if err != nil {
		t.Fatal(err)
	}
	runID := events.NewRunID(time.Now())
	defer func() { _ = b.Sweep(context.Background(), runID) }()
	c, err := llmcc.Start(ctx, b, llmcc.Options{RunID: runID, Image: liveImage, Platform: plat, Install: inst, Token: token})
	if err != nil {
		t.Fatal(err)
	}
	r := router.New(c, router.Config{System: "You are the foreman of a software factory. You route tasks between stages."})

	for _, tc := range []struct{ task, triage, want string }{
		{"Add a created_by field to the audit log API response.",
			"One service (audit-api) changes: its response gains a field read from an existing column. Clear and small; no spec needed.", "implement"},
		{"Which port does the audit API listen on?",
			"This is a question, not a change: the answer is in audit-api's config (port 8080). Nothing to build.", "handoff"},
	} {
		d := triage()
		d.Task = tc.task
		d.Results = []walk.Result{{Stage: "triage", Attempt: 1, Result: events.StageResult{Summary: tc.triage}}}
		ch, err := r.Choose(ctx, d)
		if err != nil {
			t.Fatalf("%s: %v", tc.task, err)
		}
		if ch.Target != tc.want || ch.Reason == "" || ch.Usage.CostUSD == 0 {
			t.Errorf("%s: %+v, want %s", tc.task, ch, tc.want)
		}
	}
}
