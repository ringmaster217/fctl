//go:build docker

package workspace

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/ringmaster217/fctl/pkg/sandbox"
	"github.com/ringmaster217/fctl/pkg/sandbox/docker"
)

// TestDockerScripts runs scripts the way a script stage does: in a
// container on a fresh workspace, with only the secrets it is given.
func TestDockerScripts(t *testing.T) {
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
	runID := "scrp" + time.Now().Format("150405") + "abcdef"
	vols := VolumesFor(runID)
	if err := vols.Create(ctx, b, runID); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = b.Sweep(context.Background(), runID) }()
	sb, err := b.Start(ctx, sandbox.Spec{RunID: runID, Role: sandbox.RoleAgent, Image: HelperImage, WorkDir: WorkspaceRoot,
		Mounts: []sandbox.Mount{{Volume: vols.Workspace, Target: WorkspaceRoot}, {Volume: vols.State, Target: StateRoot}, {Volume: vols.Home, Target: sandbox.Home}}})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = sb.Remove(context.Background()) }()

	for _, c := range []struct {
		name string
		req  ScriptRequest
		code int
		tail string
	}{
		{"pass", ScriptRequest{Inline: "echo ok"}, 0, "ok"},
		{"fail", ScriptRequest{Inline: "echo failing; exit 3"}, 3, "failing"},
		{"file", ScriptRequest{File: []byte("#!/bin/sh\necho \"from $(basename \"$0\") as $(id -u)\"\nexit 4\n"), Name: "check.sh"}, 4, "from check.sh as 1000"},
		// The script sees the secrets it is given and no token: the
		// container's own environment holds none.
		{"env", ScriptRequest{Inline: `env | grep -E 'sk-ant|ghp_|TOKEN' && exit 9; echo "$API_KEY"`, Env: map[string]string{"API_KEY": "k1"}}, 0, "k1"},
	} {
		t.Run(c.name, func(t *testing.T) {
			req := c.req
			req.Sandbox, req.WorkDir = sb, WorkspaceRoot
			res, err := RunScript(ctx, req)
			if err != nil {
				t.Fatal(err)
			}
			if res.ExitCode != c.code || res.TimedOut || res.Tail != c.tail {
				t.Errorf("result %+v", res)
			}
		})
	}

	t.Run("timeout", func(t *testing.T) {
		start := time.Now()
		res, err := RunScript(ctx, ScriptRequest{Sandbox: sb, Inline: "echo started; sleep 60", Timeout: 2 * time.Second})
		if err != nil {
			t.Fatal(err)
		}
		if res.ExitCode != ExitTimedOut || !res.TimedOut || !strings.HasPrefix(res.Tail, "started\nfctl: the script timed out after 2s") {
			t.Errorf("result %+v", res)
		}
		if d := time.Since(start); d > 30*time.Second {
			t.Errorf("took %s", d)
		}
	})
}
