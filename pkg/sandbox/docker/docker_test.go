//go:build docker

package docker

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/moby/moby/client"

	"github.com/ringmaster217/fctl/pkg/sandbox"
	"github.com/ringmaster217/fctl/pkg/sandbox/sandboxtest"
)

// testImage is busybox 1.37, pinned by digest (docs/dependencies.md).
const testImage = "docker.io/library/busybox@sha256:5b0da975d434fb4475a57a353c505122dffbe8b066b7414a3a4391e20bc41028"

func backend(t *testing.T) *Backend {
	t.Helper()
	b, err := New()
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	if err := b.Ping(ctx); err != nil {
		t.Fatal(err)
	}
	if err := b.EnsureImage(ctx, sandbox.Image{Ref: testImage}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = b.Close() })
	return b
}

func TestInterface(t *testing.T) {
	sandboxtest.Run(t, sandboxtest.Config{
		New: func(t *testing.T) sandbox.Backend {
			b := backend(t)
			b.egressImage = func() (string, error) { return egressTestImage(t), nil }
			return b
		},
		Image: testImage,
		VolumeExists: func(t *testing.T, b sandbox.Backend, name string) bool {
			ok, err := b.(*Backend).VolumeExists(context.Background(), name)
			if err != nil {
				t.Fatal(err)
			}
			return ok
		},
		// BusyBox wget uses http_proxy for http:// URLs.
		Egress: &sandboxtest.EgressConfig{DeniedCmd: []string{"wget", "-q", "-T", "10", "-O", "-", "http://denied.example/"}, DeniedHost: "denied.example"},
	})
}

func start(t *testing.T, b *Backend, spec sandbox.Spec) (sandbox.Sandbox, string) {
	t.Helper()
	runID := "dockertest" + time.Now().Format("150405000")
	spec.RunID, spec.Role, spec.Image = runID, sandbox.RoleAgent, testImage
	vol := sandbox.VolumeName(runID, "ws")
	ctx := context.Background()
	if err := b.CreateVolume(ctx, sandbox.Volume{Name: vol, RunID: runID}); err != nil {
		t.Fatal(err)
	}
	spec.Mounts = append(spec.Mounts, sandbox.Mount{Volume: vol, Target: "/workspace"})
	t.Cleanup(func() { _ = b.Sweep(context.Background(), runID) })
	sb, err := b.Start(ctx, spec)
	if err != nil {
		t.Fatal(err)
	}
	return sb, runID
}

func execOut(t *testing.T, sb sandbox.Sandbox, script string) (string, int) {
	t.Helper()
	var out bytes.Buffer
	code, err := sb.Exec(context.Background(), sandbox.ExecRequest{Cmd: []string{"sh", "-c", script}, Streams: sandbox.Streams{Stdout: &out, Stderr: &out}})
	if err != nil {
		t.Fatal(err)
	}
	return out.String(), code
}

func TestHardening(t *testing.T) {
	b := backend(t)
	sb, _ := start(t, b, sandbox.Spec{Limits: sandbox.LimitsFor(1, 1)})
	defer func() { _ = sb.Remove(context.Background()) }()

	if out, _ := execOut(t, sb, "id -u; id -g"); out != "1000\n1000\n" {
		t.Errorf("user: %q", out)
	}
	if out, _ := execOut(t, sb, "echo $HOME"); out != "/fctl/home\n" {
		t.Errorf("HOME: %q", out)
	}
	out, _ := execOut(t, sb, "grep -E '^(CapEff|CapBnd|NoNewPrivs):' /proc/self/status")
	for _, want := range []string{"CapEff:\t0000000000000000", "CapBnd:\t0000000000000000", "NoNewPrivs:\t1"} {
		if !strings.Contains(out, want) {
			t.Errorf("status lacks %q:\n%s", want, out)
		}
	}
	if out, code := execOut(t, sb, "touch /workspace/f && echo ok"); code != 0 || out != "ok\n" {
		t.Errorf("workspace not writable by the sandbox user: %q", out)
	}
	if out, _ := execOut(t, sb, "cat /proc/mounts"); strings.Contains(out, "docker.sock") || strings.Contains(out, "/home/") {
		t.Errorf("unexpected host mount:\n%s", out)
	}

	cli := b.cli
	ins, err := cli.ContainerInspect(context.Background(), sb.ID(), client.ContainerInspectOptions{})
	if err != nil {
		t.Fatal(err)
	}
	hc := ins.Container.HostConfig
	if hc.NanoCPUs != 1e9 || hc.Memory != 1<<30 || hc.PidsLimit == nil || *hc.PidsLimit != 1024 {
		t.Errorf("limits: cpus %d memory %d pids %v", hc.NanoCPUs, hc.Memory, hc.PidsLimit)
	}
	if len(hc.Binds) != 0 {
		t.Errorf("binds: %v", hc.Binds)
	}
	for _, m := range ins.Container.Mounts {
		if m.Type != "volume" {
			t.Errorf("non-volume mount %+v", m)
		}
	}
	if string(hc.NetworkMode) != "bridge" {
		t.Errorf("network %q", hc.NetworkMode)
	}
	if ins.Container.Config.Labels[sandbox.LabelRole] != sandbox.RoleAgent || ins.Container.Config.Labels[sandbox.LabelRun] == "" {
		t.Errorf("labels %v", ins.Container.Config.Labels)
	}
	raw, _ := json.Marshal(hc.CapDrop)
	if string(raw) != `["ALL"]` {
		t.Errorf("capdrop %s", raw)
	}
}

func TestDefaultLimits(t *testing.T) {
	b := backend(t)
	sb, _ := start(t, b, sandbox.Spec{})
	defer func() { _ = sb.Remove(context.Background()) }()
	ins, err := b.cli.ContainerInspect(context.Background(), sb.ID(), client.ContainerInspectOptions{})
	if err != nil {
		t.Fatal(err)
	}
	hc := ins.Container.HostConfig
	if hc.NanoCPUs != 2e9 || hc.Memory != 4<<30 {
		t.Errorf("defaults: cpus %d memory %d", hc.NanoCPUs, hc.Memory)
	}
}

func TestProcessLimitEnforced(t *testing.T) {
	b := backend(t)
	sb, _ := start(t, b, sandbox.Spec{Limits: sandbox.Limits{NanoCPUs: 1e9, MemoryBytes: 256 << 20, PIDs: 20}})
	defer func() { _ = sb.Remove(context.Background()) }()
	out, _ := execOut(t, sb, "for i in $(seq 1 40); do sleep 5 & done 2>&1; echo done")
	if !strings.Contains(out, "can't fork") && !strings.Contains(out, "Resource temporarily unavailable") {
		t.Errorf("40 processes started under a limit of 20:\n%s", out)
	}
}

func TestReadOnlyMount(t *testing.T) {
	b := backend(t)
	ctx := context.Background()
	vol := "fctl-test-ro-" + time.Now().Format("150405000")
	if err := b.CreateVolume(ctx, sandbox.Volume{Name: vol}); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = b.RemoveVolume(ctx, vol) }()
	sb, _ := start(t, b, sandbox.Spec{Mounts: []sandbox.Mount{{Volume: vol, Target: "/opt/fctl/bin", ReadOnly: true}}})
	defer func() { _ = sb.Remove(ctx) }()
	if _, code := execOut(t, sb, "touch /opt/fctl/bin/x"); code == 0 {
		t.Error("wrote to a read-only mount")
	}
}

// TestExecCancelKills checks that a cancelled exec stops its process and the
// process's children, not only the attach stream.
func TestExecCancelKills(t *testing.T) {
	b := backend(t)
	sb, _ := start(t, b, sandbox.Spec{})
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		_, err := sb.Exec(ctx, sandbox.ExecRequest{Cmd: []string{"sh", "-c", "sleep 597 & sleep 598; wait"}})
		done <- err
	}()
	running := func() string {
		out, _ := execOut(t, sb, `for p in /proc/[0-9]*; do tr '\0' ' ' < "$p/cmdline" 2>/dev/null; echo; done`)
		var hits []string
		for _, l := range strings.Split(out, "\n") {
			if strings.Contains(l, "sleep 597") || strings.Contains(l, "sleep 598") {
				hits = append(hits, strings.TrimSpace(l))
			}
		}
		return strings.Join(hits, "; ")
	}
	deadline := time.Now().Add(10 * time.Second)
	for running() == "" {
		if time.Now().After(deadline) {
			t.Fatal("the exec never started")
		}
		time.Sleep(100 * time.Millisecond)
	}
	cancel()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v", err)
	}
	if left := running(); left != "" {
		t.Fatalf("left running after cancel: %s", left)
	}
}

func TestInfo(t *testing.T) {
	b := backend(t)
	h, err := b.Info(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if h.Version == "" || h.OS != "linux" || h.Arch == "" || h.Endpoint == "" {
		t.Fatalf("%+v", h)
	}
	p, err := b.DefaultPlatform(context.Background())
	if err != nil || (p != "linux/amd64" && p != "linux/arm64") {
		t.Fatalf("default platform %q %v", p, err)
	}
}
