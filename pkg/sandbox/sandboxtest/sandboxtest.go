// Package sandboxtest holds interface tests every sandbox backend must pass.
// The Docker backend runs them behind the docker build tag; the fake backend
// runs them on every push. Tests that need real isolation (limits, users,
// capabilities) live with the Docker backend.
package sandboxtest

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/ringmaster217/fctl/pkg/netpol"
	"github.com/ringmaster217/fctl/pkg/sandbox"
)

// Config describes the backend under test.
type Config struct {
	New   func(t *testing.T) sandbox.Backend
	Image string // must contain sh, cat, echo, ls and test
	// VolumeExists reports whether a volume exists, for the sweep test.
	VolumeExists func(t *testing.T, b sandbox.Backend, name string) bool
	// Egress, when set, runs the network-policy tests. DeniedCmd is a
	// command that, in a container under a policy allowing nothing but
	// api.anthropic.com, makes a request the proxy must deny (to host
	// DeniedHost) and exits non-zero.
	Egress *EgressConfig
}

// EgressConfig describes how to exercise a backend's egress proxy.
type EgressConfig struct {
	DeniedCmd  []string
	DeniedHost string
}

// Run runs every interface test.
func Run(t *testing.T, cfg Config) {
	t.Run("RunOnceExitCodeAndStreams", func(t *testing.T) { runOnce(t, cfg) })
	t.Run("RunOnceStdin", func(t *testing.T) { runOnceStdin(t, cfg) })
	t.Run("VolumeSharedBetweenContainers", func(t *testing.T) { volumes(t, cfg) })
	t.Run("ExecStreamingAndEnv", func(t *testing.T) { execStreaming(t, cfg) })
	t.Run("CopyRoundTrip", func(t *testing.T) { copyRoundTrip(t, cfg) })
	t.Run("Sweep", func(t *testing.T) { sweep(t, cfg) })
	if cfg.Egress != nil {
		t.Run("EgressEnvironment", func(t *testing.T) { egressEnv(t, cfg) })
		t.Run("EgressDecisions", func(t *testing.T) { egressDecisions(t, cfg) })
	}
}

func ctx(t *testing.T) context.Context {
	c, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	t.Cleanup(cancel)
	return c
}

// runID returns a unique run ID for a test's containers and volumes.
func runID(*testing.T) string {
	var b [6]byte
	_, _ = rand.Read(b[:])
	return "test" + hex.EncodeToString(b[:])
}

func setup(t *testing.T, cfg Config) (sandbox.Backend, string, string) {
	b := cfg.New(t)
	id := runID(t)
	vol := sandbox.VolumeName(id, "ws")
	if err := b.CreateVolume(ctx(t), sandbox.Volume{Name: vol, RunID: id}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = b.Sweep(context.Background(), id) })
	return b, id, vol
}

func runOnce(t *testing.T, cfg Config) {
	b, id, vol := setup(t, cfg)
	var out, errb bytes.Buffer
	code, err := b.RunOnce(ctx(t), sandbox.Spec{
		RunID: id, Role: sandbox.RoleUtility, Image: cfg.Image,
		Mounts: []sandbox.Mount{{Volume: vol, Target: "/workspace"}},
		Env:    map[string]string{"GREETING": "hi"},
		Cmd:    []string{"sh", "-c", `echo "$GREETING out"; echo err >&2; exit 3`},
	}, sandbox.Streams{Stdout: &out, Stderr: &errb})
	if err != nil {
		t.Fatal(err)
	}
	if code != 3 {
		t.Errorf("exit code %d, want 3", code)
	}
	if out.String() != "hi out\n" || errb.String() != "err\n" {
		t.Errorf("stdout %q stderr %q", out.String(), errb.String())
	}
}

func runOnceStdin(t *testing.T, cfg Config) {
	b, id, _ := setup(t, cfg)
	var out bytes.Buffer
	code, err := b.RunOnce(ctx(t), sandbox.Spec{RunID: id, Role: sandbox.RoleUtility, Image: cfg.Image, Cmd: []string{"cat"}},
		sandbox.Streams{Stdin: strings.NewReader("from stdin\n"), Stdout: &out})
	if err != nil || code != 0 || out.String() != "from stdin\n" {
		t.Errorf("code %d err %v out %q", code, err, out.String())
	}
}

func volumes(t *testing.T, cfg Config) {
	b, id, vol := setup(t, cfg)
	m := []sandbox.Mount{{Volume: vol, Target: "/workspace"}}
	if code, err := b.RunOnce(ctx(t), sandbox.Spec{RunID: id, Role: sandbox.RoleClone, Image: cfg.Image, Mounts: m,
		Cmd: []string{"sh", "-c", "mkdir -p /workspace/repo && echo data > /workspace/repo/f"}}, sandbox.Streams{}); err != nil || code != 0 {
		t.Fatalf("write: %d %v", code, err)
	}
	var out bytes.Buffer
	if code, err := b.RunOnce(ctx(t), sandbox.Spec{RunID: id, Role: sandbox.RoleUtility, Image: cfg.Image, Mounts: m, WorkDir: "/workspace/repo",
		Cmd: []string{"cat", "f"}}, sandbox.Streams{Stdout: &out}); err != nil || code != 0 || out.String() != "data\n" {
		t.Errorf("read: %d %v %q", code, err, out.String())
	}
}

func execStreaming(t *testing.T, cfg Config) {
	b, id, vol := setup(t, cfg)
	sb, err := b.Start(ctx(t), sandbox.Spec{RunID: id, Role: sandbox.RoleAgent, Image: cfg.Image,
		Mounts: []sandbox.Mount{{Volume: vol, Target: "/workspace"}}, Env: map[string]string{"BASE": "b"}, WorkDir: "/workspace"})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = sb.Remove(context.Background()) }()
	pr, pw := io.Pipe()
	lines := make(chan string, 10)
	go func() {
		buf := make([]byte, 256)
		for {
			n, err := pr.Read(buf)
			if n > 0 {
				lines <- string(buf[:n])
			}
			if err != nil {
				close(lines)
				return
			}
		}
	}()
	done := make(chan struct{})
	var code int
	var execErr error
	go func() {
		code, execErr = sb.Exec(ctx(t), sandbox.ExecRequest{
			Cmd:     []string{"sh", "-c", `echo "first $BASE $EXTRA"; sleep 1; echo second; touch marker; test -f /workspace/marker && echo in-workspace; exit 4`},
			Env:     map[string]string{"EXTRA": "e"},
			Streams: sandbox.Streams{Stdout: pw},
		})
		_ = pw.Close()
		close(done)
	}()
	select {
	case l := <-lines:
		if !strings.HasPrefix(l, "first b e\n") {
			t.Errorf("first chunk %q", l)
		}
	case <-time.After(30 * time.Second):
		t.Fatal("no streamed output before the command finished")
	}
	select {
	case <-done:
	case <-time.After(30 * time.Second):
		t.Fatal("exec did not finish")
	}
	var rest strings.Builder
	for l := range lines {
		rest.WriteString(l)
	}
	if execErr != nil || code != 4 {
		t.Errorf("code %d err %v", code, execErr)
	}
	if !strings.HasPrefix(rest.String(), "second\n") || !strings.HasSuffix(rest.String(), "in-workspace\n") {
		t.Errorf("rest %q", rest.String())
	}
	var out bytes.Buffer
	if code, err := sb.Exec(ctx(t), sandbox.ExecRequest{Cmd: []string{"cat"}, Streams: sandbox.Streams{Stdin: strings.NewReader("piped"), Stdout: &out}}); err != nil || code != 0 || out.String() != "piped" {
		t.Errorf("stdin exec: %d %v %q", code, err, out.String())
	}
	if code, _ := sb.Exec(ctx(t), sandbox.ExecRequest{Cmd: []string{"definitely-not-a-command-xyz"}}); code == 0 {
		t.Error("missing command exited 0")
	}
}

func copyRoundTrip(t *testing.T, cfg Config) {
	b, id, vol := setup(t, cfg)
	sb, err := b.Start(ctx(t), sandbox.Spec{RunID: id, Role: sandbox.RoleAgent, Image: cfg.Image, Mounts: []sandbox.Mount{{Volume: vol, Target: "/workspace"}}})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = sb.Remove(context.Background()) }()
	tr, err := sandbox.Tar([]sandbox.File{{Path: "dir/a.txt", Data: []byte("alpha")}, {Path: "dir/sub/b.sh", Data: []byte("#!/bin/sh\necho b\n"), Mode: 0o755}})
	if err != nil {
		t.Fatal(err)
	}
	if err := sb.CopyIn(ctx(t), "/workspace", tr); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if code, err := sb.Exec(ctx(t), sandbox.ExecRequest{Cmd: []string{"sh", "-c", "cat /workspace/dir/a.txt; /workspace/dir/sub/b.sh; test -w /workspace/dir/a.txt && echo w"}, Streams: sandbox.Streams{Stdout: &out}}); err != nil || code != 0 {
		t.Fatalf("exec: %d %v", code, err)
	}
	if out.String() != "alphab\nw\n" {
		t.Errorf("got %q", out.String())
	}
	rc, err := sb.CopyOut(ctx(t), "/workspace/dir/a.txt")
	if err != nil {
		t.Fatal(err)
	}
	data, err := sandbox.ReadTarFile(rc, "a.txt", 0)
	if err != nil || string(data) != "alpha" {
		t.Errorf("CopyOut file: %q %v", data, err)
	}
	rc, err = sb.CopyOut(ctx(t), "/workspace/dir")
	if err != nil {
		t.Fatal(err)
	}
	data, err = sandbox.ReadTarFile(rc, "dir/sub/b.sh", 0)
	if err != nil || !strings.Contains(string(data), "echo b") {
		t.Errorf("CopyOut dir: %q %v", data, err)
	}
	if _, err := sb.CopyOut(ctx(t), "/workspace/missing"); err == nil {
		t.Error("CopyOut of a missing path succeeded")
	}
	if err := sb.Remove(ctx(t)); err != nil {
		t.Fatal(err)
	}
	if err := sb.Remove(ctx(t)); err != nil {
		t.Errorf("second Remove: %v", err)
	}
}

func sweep(t *testing.T, cfg Config) {
	b, id, vol := setup(t, cfg)
	other := runID(t) + "o"
	otherVol := sandbox.VolumeName(other, "ws")
	if err := b.CreateVolume(ctx(t), sandbox.Volume{Name: otherVol, RunID: other}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = b.Sweep(context.Background(), other) })
	sb, err := b.Start(ctx(t), sandbox.Spec{RunID: id, Role: sandbox.RoleAgent, Image: cfg.Image, Mounts: []sandbox.Mount{{Volume: vol, Target: "/workspace"}}})
	if err != nil {
		t.Fatal(err)
	}
	kept := sandbox.VolumeName(id, "home-root")
	if err := b.CreateVolume(ctx(t), sandbox.Volume{Name: kept, RunID: id, Keep: true}); err != nil {
		t.Fatal(err)
	}
	if ok, err := b.VolumeExists(ctx(t), kept); err != nil || !ok {
		t.Errorf("VolumeExists(%s) = %v, %v after creating it", kept, ok, err)
	}
	// --keep-sandbox: the containers go, every volume stays.
	if err := b.Sweep(ctx(t), id, sandbox.SweepOptions{KeepVolumes: true}); err != nil {
		t.Fatal(err)
	}
	if !cfg.VolumeExists(t, b, vol) || !cfg.VolumeExists(t, b, kept) {
		t.Error("a sweep with KeepVolumes removed a volume")
	}
	if _, err := sb.Exec(ctx(t), sandbox.ExecRequest{Cmd: []string{"true"}}); err == nil {
		t.Error("exec in a sandbox swept with KeepVolumes succeeded")
	}
	if err := b.Sweep(ctx(t), id, sandbox.SweepOptions{KeepMarked: true}); err != nil {
		t.Fatal(err)
	}
	if ok, err := b.VolumeExists(ctx(t), vol); err != nil || ok {
		t.Errorf("VolumeExists(%s) = %v, %v after a sweep", vol, ok, err)
	}
	if cfg.VolumeExists(t, b, vol) {
		t.Error("swept volume still exists")
	}
	if !cfg.VolumeExists(t, b, kept) {
		t.Error("a sweep with KeepMarked removed a volume created with Keep")
	}
	if err := b.Sweep(ctx(t), id); err != nil {
		t.Fatal(err)
	}
	if cfg.VolumeExists(t, b, kept) {
		t.Error("a full sweep left a volume created with Keep")
	}
	if !cfg.VolumeExists(t, b, otherVol) {
		t.Error("sweep removed another run's volume")
	}
	if _, err := sb.Exec(ctx(t), sandbox.ExecRequest{Cmd: []string{"true"}}); err == nil {
		t.Error("exec in a swept sandbox succeeded")
	}
	if err := sb.Remove(ctx(t)); err != nil {
		t.Errorf("Remove after sweep: %v", err)
	}
	if err := b.RemoveVolume(ctx(t), "fctl-never-existed"); err != nil {
		t.Errorf("RemoveVolume of a missing volume: %v", err)
	}
}

func platformOnly(t *testing.T, tag string) *sandbox.Egress {
	t.Helper()
	pol, err := netpol.New([]string{"api.anthropic.com"}, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	return &sandbox.Egress{Policy: pol, Tag: tag}
}

// egressEnv checks that a container under a policy is pointed at the proxy
// and that its own environment cannot override that, in RunOnce and Exec.
func egressEnv(t *testing.T, cfg Config) {
	b, id, vol := setup(t, cfg)
	script := `echo "$HTTPS_PROXY|$https_proxy|$HTTP_PROXY|$ALL_PROXY|$NODE_USE_ENV_PROXY|${NO_PROXY-unset}|"`
	check := func(what, out string) {
		t.Helper()
		parts := strings.Split(strings.TrimSpace(out), "|")
		if len(parts) < 6 {
			t.Fatalf("%s: output %q", what, out)
		}
		for _, p := range parts[:4] {
			if !strings.Contains(p, "@"+sandbox.EgressAlias+":3128") {
				t.Errorf("%s: proxy variable %q does not point at the proxy", what, p)
			}
		}
		if parts[4] != "1" || parts[5] != "" {
			t.Errorf("%s: NODE_USE_ENV_PROXY=%q NO_PROXY=%q", what, parts[4], parts[5])
		}
	}
	var out bytes.Buffer
	code, err := b.RunOnce(ctx(t), sandbox.Spec{
		RunID: id, Role: sandbox.RoleUtility, Image: cfg.Image,
		Mounts: []sandbox.Mount{{Volume: vol, Target: "/workspace"}},
		Env:    map[string]string{"HTTPS_PROXY": "http://elsewhere:1", "NO_PROXY": "*"},
		Cmd:    []string{"sh", "-c", script},
		Egress: platformOnly(t, "once"),
	}, sandbox.Streams{Stdout: &out})
	if err != nil || code != 0 {
		t.Fatalf("RunOnce: %d, %v", code, err)
	}
	check("RunOnce", out.String())
	sb, err := b.Start(ctx(t), sandbox.Spec{RunID: id, Role: sandbox.RoleAgent, Image: cfg.Image,
		Mounts: []sandbox.Mount{{Volume: vol, Target: "/workspace"}}, Egress: platformOnly(t, "started")})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = sb.Remove(context.Background()) }()
	out.Reset()
	if code, err := sb.Exec(ctx(t), sandbox.ExecRequest{Cmd: []string{"sh", "-c", script}, Streams: sandbox.Streams{Stdout: &out}}); err != nil || code != 0 {
		t.Fatalf("Exec: %d, %v", code, err)
	}
	check("Exec", out.String())

	// A sweep that keeps the volumes (--keep-sandbox) still removes the
	// egress proxies and the run's networks.
	if err := b.Sweep(ctx(t), id, sandbox.SweepOptions{KeepVolumes: true}); err != nil {
		t.Fatal(err)
	}
	if !cfg.VolumeExists(t, b, vol) {
		t.Error("a sweep with KeepVolumes removed the workspace volume")
	}
	if l, ok := b.(sandbox.Lister); ok {
		res, err := l.Resources(ctx(t))
		if err != nil {
			t.Fatal(err)
		}
		for _, r := range res {
			if r.RunID == id && r.Kind != sandbox.KindVolume {
				t.Errorf("a sweep with KeepVolumes left %s %s", r.Kind, r.Name)
			}
		}
	}
}

// egressDecisions checks that a denied request is reported once, tagged
// with the container that made it.
func egressDecisions(t *testing.T, cfg Config) {
	b, id, vol := setup(t, cfg)
	code, err := b.RunOnce(ctx(t), sandbox.Spec{
		RunID: id, Role: sandbox.RoleUtility, Image: cfg.Image,
		Mounts: []sandbox.Mount{{Volume: vol, Target: "/workspace"}},
		Cmd:    cfg.Egress.DeniedCmd,
		Egress: platformOnly(t, "stage-1"),
	}, sandbox.Streams{})
	if err != nil {
		t.Fatal(err)
	}
	if code == 0 {
		t.Error("the denied request succeeded")
	}
	ds, err := b.Decisions(ctx(t), id)
	if err != nil {
		t.Fatal(err)
	}
	var found bool
	for _, d := range ds {
		if d.Host == cfg.Egress.DeniedHost && !d.Allowed {
			found = true
			if d.Tag != "stage-1" || d.Role != sandbox.RoleUtility || d.PolicyHash == "" || d.Rule != netpol.RuleNotListed {
				t.Errorf("decision %+v; want tag stage-1, role utility, rule not-listed", d)
			}
		}
	}
	if !found {
		t.Fatalf("no denial of %s in %+v", cfg.Egress.DeniedHost, ds)
	}
	if again, _ := b.Decisions(ctx(t), id); len(again) != 0 {
		t.Errorf("Decisions returned %d decisions twice", len(again))
	}
}
