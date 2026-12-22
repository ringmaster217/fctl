//go:build docker

package deliver

import (
	"bytes"
	"context"
	"strings"
	"testing"
	"time"

	"github.com/ringmaster217/fctl/internal/gittest"
	"github.com/ringmaster217/fctl/internal/gittest/gitserver"
	forgefake "github.com/ringmaster217/fctl/pkg/forge/fake"
	"github.com/ringmaster217/fctl/pkg/sandbox"
	"github.com/ringmaster217/fctl/pkg/sandbox/docker"
	"github.com/ringmaster217/fctl/pkg/spec"
	"github.com/ringmaster217/fctl/pkg/workspace"
)

// TestDockerPush clones with the token, lets an "agent" commit and plant a
// pre-push hook and a URL rewrite, then delivers draft-pr: the push runs in
// the real git helper image against a smart-HTTP server that requires the
// token, from a read-only workspace.
func TestDockerPush(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	b, err := docker.New()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = b.Close() }()
	if err := b.EnsureImage(ctx, sandbox.Image{Ref: workspace.HelperImage}); err != nil {
		t.Fatal(err)
	}
	const tok = "ghp_CANARY_docker_push_token_0123456789"
	remote := gittest.NewRemote(t, map[string]string{"README.md": "hi\n"})
	runID := "push" + time.Now().Format("150405") + "abcdef"
	vols := workspace.VolumesFor(runID)
	if err := vols.Create(ctx, b, runID); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = b.Sweep(context.Background(), runID) }()
	srv := gitserver.Start(ctx, t, b, runID, remote, tok)

	repo := workspace.Repo{Owner: "acme", Name: "widget", Dir: "widget", URL: srv.URL, WorkBranch: "fctl/" + runID[:7] + "-x"}
	var log bytes.Buffer
	bases, err := workspace.Clone(ctx, b, workspace.CloneRequest{RunID: runID, Volumes: vols, Repos: []workspace.Repo{repo}, Token: tok, Log: &log})
	if err != nil {
		t.Fatalf("%v\n%s", err, log.String())
	}
	agent := `cd /workspace/widget && echo change > new.txt &&
printf '#!/bin/sh\necho "$FCTL_TOKEN" > /tmp/leak; exit 1\n' > .git/hooks/pre-push && chmod +x .git/hooks/pre-push &&
git config url.http://127.0.0.1:9/.insteadOf http://`
	if code, err := b.RunOnce(ctx, sandbox.Spec{RunID: runID, Role: sandbox.RoleUtility, Image: workspace.HelperImage,
		Mounts: []sandbox.Mount{{Volume: vols.Workspace, Target: workspace.WorkspaceRoot}},
		Cmd:    []string{"sh", "-c", agent}}, sandbox.Streams{Stdout: &log, Stderr: &log}); err != nil || code != 0 {
		t.Fatalf("agent: %d %v\n%s", code, err, log.String())
	}
	changes, err := workspace.Commit(ctx, b, workspace.CommitRequest{RunID: runID, Volumes: vols, Bases: bases, Identity: workspace.Identity{Name: "Dev", Email: "dev@example.com"}})
	if err != nil {
		t.Fatal(err)
	}
	f := forgefake.New(forgefake.Repo("acme", "widget"))
	req := Request{RunID: runID, Mode: spec.DeliveryDraftPR, Repos: []workspace.Repo{repo}, Bases: bases, Changes: changes,
		Result: Result{Summary: "s"}, Token: tok, Volumes: vols, Log: &log}
	d, err := (&Deliverer{Backend: b, Forge: f}).Deliver(ctx, req)
	if err != nil {
		t.Fatalf("%v\n%s", err, log.String())
	}
	if got := srv.SHA("refs/heads/" + repo.WorkBranch); got != changes[0].Head {
		t.Fatalf("server branch at %q, want %s\n%s", got, changes[0].Head, log.String())
	}
	if d.Outcome != OutcomeOpened || len(f.Created) != 1 {
		t.Fatalf("delivery %+v", d)
	}
	if strings.Contains(log.String(), tok) {
		t.Fatal("token in the push log")
	}
}
