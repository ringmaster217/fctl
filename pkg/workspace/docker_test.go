//go:build docker

package workspace

import (
	"bytes"
	"context"
	"encoding/base64"
	"strings"
	"testing"
	"time"

	"github.com/ringmaster217/fctl/internal/gittest"
	"github.com/ringmaster217/fctl/internal/gittest/gitserver"
	"github.com/ringmaster217/fctl/pkg/sandbox"
	"github.com/ringmaster217/fctl/pkg/sandbox/docker"
)

func TestDockerCloneLeavesNoCredential(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	b, err := docker.New()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = b.Close() }()
	if err := b.EnsureImage(ctx, sandbox.Image{Ref: HelperImage}); err != nil {
		t.Fatal(err)
	}
	const token = "ghp_CANARY_docker_clone_token_0123456789"
	remote := gittest.NewRemote(t, map[string]string{"README.md": "hi\n"})
	runID := "dock" + time.Now().Format("150405") + "abcdef"
	vols := VolumesFor(runID)
	if err := vols.Create(ctx, b, runID); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = b.Sweep(context.Background(), runID) }()
	srv := gitserver.Start(ctx, t, b, runID, remote, token)
	url := srv.URL

	repo := Repo{Owner: "acme", Name: "widget", Dir: "widget", URL: url, WorkBranch: "fctl/x-test"}
	var log bytes.Buffer
	bases, err := Clone(ctx, b, CloneRequest{RunID: runID, Volumes: vols, Repos: []Repo{repo}, Token: token, Log: &log})
	if err != nil {
		t.Fatalf("%v\n%s", err, log.String())
	}
	if srv.Authed() == "" {
		t.Fatal("the server never saw the token: the clone did not use http.extraHeader")
	}
	if bases[0].SHA != remote.SHA("main") {
		t.Errorf("base %+v", bases[0])
	}

	// Scan both volumes from a separate container, as the agent would see them.
	b64 := base64.StdEncoding.EncodeToString([]byte("x-access-token:" + token))
	var out bytes.Buffer
	code, err := b.RunOnce(ctx, sandbox.Spec{RunID: runID, Role: sandbox.RoleUtility, Image: HelperImage,
		Mounts: []sandbox.Mount{{Volume: vols.Workspace, Target: WorkspaceRoot}, {Volume: vols.State, Target: StateRoot}},
		Env:    map[string]string{"T": token, "B": b64},
		Cmd: []string{"sh", "-c", `
grep -rlsF -e "$T" -e "$B" /workspace /fctl/state && echo FOUND-TOKEN
git -C /workspace/widget config --list --show-origin | grep -iE 'extraheader|credential|insteadof' && echo FOUND-CONFIG
git -C /workspace/widget remote get-url origin
stat -c '%u:%g' /workspace /workspace/widget /workspace/widget/README.md
true`},
	}, sandbox.Streams{Stdout: &out, Stderr: &out})
	if err != nil || code != 0 {
		t.Fatalf("scan: %d %v\n%s", code, err, out.String())
	}
	s := out.String()
	if strings.Contains(s, "FOUND-") {
		t.Errorf("credential left in the volume:\n%s", s)
	}
	if !strings.Contains(s, url+"\n") {
		t.Errorf("origin not reset to the plain URL:\n%s", s)
	}
	if strings.Count(s, "1000:1000") != 3 {
		t.Errorf("files not owned by the sandbox user:\n%s", s)
	}

	// Commit and bundle in a real git helper container.
	if code, err := b.RunOnce(ctx, sandbox.Spec{RunID: runID, Role: sandbox.RoleUtility, Image: HelperImage,
		Mounts: []sandbox.Mount{{Volume: vols.Workspace, Target: WorkspaceRoot}},
		Cmd:    []string{"sh", "-c", "echo change > /workspace/widget/new.txt"}}, sandbox.Streams{}); err != nil || code != 0 {
		t.Fatalf("edit: %d %v", code, err)
	}
	changes, err := Commit(ctx, b, CommitRequest{RunID: runID, Volumes: vols, Bases: bases, Identity: Identity{Name: "Dev", Email: "dev@example.com"}})
	if err != nil {
		t.Fatal(err)
	}
	if !changes[0].Changed || changes[0].Commits != 1 || len(changes[0].Bundle) == 0 {
		t.Errorf("change %+v", changes[0])
	}
}
