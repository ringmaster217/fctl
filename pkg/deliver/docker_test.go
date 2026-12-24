//go:build docker

package deliver

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/ringmaster217/fctl/internal/gittest"
	"github.com/ringmaster217/fctl/internal/gittest/gitserver"
	forgefake "github.com/ringmaster217/fctl/pkg/forge/fake"
	"github.com/ringmaster217/fctl/pkg/sandbox"
	"github.com/ringmaster217/fctl/pkg/sandbox/docker"
	"github.com/ringmaster217/fctl/pkg/secrets"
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

// TestDockerSecretScan commits, in the real git helper image, a secret the
// agent wrote and one it removed, then delivers draft-pr: the patch series
// the helper made is scanned, the push is blocked, and nothing reaches the
// server.
func TestDockerSecretScan(t *testing.T) {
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
	const tok = "ghp_CANARY_docker_scan_token_0123456789"
	const secret = "npm_CANARY_docker_scan_value_abcdef"
	remote := gittest.NewRemote(t, map[string]string{"README.md": "hi\n", "old.env": "OLD=" + secret + "\n"})
	runID := "scan" + time.Now().Format("150405") + "abcdef"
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
	agent := `cd /workspace/widget && rm old.env && printf '//registry.npmjs.org/:_authToken=` + secret + `\n' > .npmrc`
	if code, err := b.RunOnce(ctx, sandbox.Spec{RunID: runID, Role: sandbox.RoleUtility, Image: workspace.HelperImage,
		Mounts: []sandbox.Mount{{Volume: vols.Workspace, Target: workspace.WorkspaceRoot}},
		Cmd:    []string{"sh", "-c", agent}}, sandbox.Streams{Stdout: &log, Stderr: &log}); err != nil || code != 0 {
		t.Fatalf("agent: %d %v\n%s", code, err, log.String())
	}
	changes, err := workspace.Commit(ctx, b, workspace.CommitRequest{RunID: runID, Volumes: vols, Bases: bases, Identity: workspace.Identity{Name: "Dev", Email: "dev@example.com"}})
	if err != nil {
		t.Fatal(err)
	}
	m := secrets.NewMasker([]secrets.Secret{{Name: "NPM_TOKEN", Value: secret}, {Name: "GITHUB_TOKEN", Value: tok}})
	f := forgefake.New(forgefake.Repo("acme", "widget"))
	req := Request{RunID: runID, Mode: spec.DeliveryDraftPR, Repos: []workspace.Repo{repo}, Bases: bases, Changes: changes,
		Result: Result{Summary: "s"}, Token: tok, Volumes: vols, Log: &log, FindSecrets: m.Find}
	d, err := (&Deliverer{Backend: b, Forge: f}).Deliver(ctx, req)
	var sie *SecretInDiffError
	if !errors.As(err, &sie) || d.Outcome != OutcomeBlocked {
		t.Fatalf("%+v %v", d, err)
	}
	if len(sie.Findings) != 1 || sie.Findings[0].Secret != "NPM_TOKEN" || sie.Findings[0].File != ".npmrc" || sie.Findings[0].Line != 1 {
		t.Errorf("findings %+v (the removed old.env must not count)", sie.Findings)
	}
	if got := srv.SHA("refs/heads/" + repo.WorkBranch); got != "" || len(f.Created) != 0 {
		t.Errorf("pushed %q, %d PRs", got, len(f.Created))
	}
}
