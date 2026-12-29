package main

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ringmaster217/fctl/internal/golden"
	"github.com/ringmaster217/fctl/pkg/forge"
	forgefake "github.com/ringmaster217/fctl/pkg/forge/fake"
	"github.com/ringmaster217/fctl/pkg/sandbox"
	"github.com/ringmaster217/fctl/pkg/sandbox/docker"
	egressimg "github.com/ringmaster217/fctl/pkg/sandbox/egress"
	"github.com/ringmaster217/fctl/pkg/sandbox/fake"
	"github.com/ringmaster217/fctl/pkg/workspace"
)

// fakeHost is a doctorHost on the fake backend.
type fakeHost struct {
	*fake.Backend
	pingErr  error
	info     docker.HostInfo
	imageErr map[string]error
}

func (h *fakeHost) Ping(context.Context) error { return h.pingErr }

func (h *fakeHost) Info(context.Context) (docker.HostInfo, error) { return h.info, nil }

func (h *fakeHost) EnsureImage(ctx context.Context, img sandbox.Image) error {
	if err := h.imageErr[img.Ref]; err != nil {
		return err
	}
	return h.Backend.EnsureImage(ctx, img)
}

var healthyInfo = docker.HostInfo{
	Version: "29.1.2", Product: "Docker Engine - Community", OperatingSystem: "Ubuntu 24.04.1 LTS",
	OS: "linux", Arch: "x86_64", CgroupVersion: "2", MemoryLimit: true, CPULimit: true,
}

const egressTestID = "sha256:5c0ffee1d00d5c0ffee1d00d5c0ffee1d00d5c0ffee1d00d5c0ffee1d00d1234"

// doctorEnv sets up a healthy machine: a reachable daemon on the fake
// backend with 50 GiB free, a git identity, a working Claude Code token and
// a GitHub token with push access to acme/widget. It returns the host for a
// test to break.
// amd64Daemon makes the fake backend agree with healthyInfo's architecture,
// so the tools are installed where doctor looks on any test host.
type amd64Daemon struct{ *fake.Backend }

func (amd64Daemon) DefaultPlatform(context.Context) (string, error) { return "linux/amd64", nil }

func doctorEnv(t *testing.T, state string) *fakeHost {
	t.Helper()
	clearTokenEnv(t)
	useClock(t, time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC))
	if code, _, _ := runIn(t, "sk-ant-oat01-abc\n", "--state-dir", state, "auth", "login"); code != 0 {
		t.Fatal("login")
	}
	t.Setenv("GH_TOKEN", "ghp_x")
	t.Setenv(egressimg.EnvImage, egressTestID)
	fakeClaude(t, "plain")
	b0, _ := newBackend()
	b := b0.(*fake.Backend)
	// fakeClaude's cleanup restores newBackend.
	newBackend = func() (sandbox.Backend, error) { return amd64Daemon{b}, nil }
	claude := b.BeforeRun
	b.BeforeRun = func(spec sandbox.Spec, cmd []string, s sandbox.Streams) (bool, int, error) {
		if len(cmd) > 0 && cmd[0] == "df" {
			_, _ = s.Stdout.Write([]byte("Filesystem     1024-blocks      Used Available Capacity Mounted on\n/dev/sda1       103081248  50000000  52428800      49% /probe\n"))
			return true, 0, nil
		}
		return claude(spec, cmd, s)
	}
	h := &fakeHost{Backend: b, info: healthyInfo, imageErr: map[string]error{}}
	oldHost, oldID := newDoctorHost, hostIdentity
	newDoctorHost = func() (doctorHost, error) { return h, nil }
	hostIdentity = func(context.Context) (workspace.Identity, error) {
		return workspace.Identity{Name: "Ada Lovelace", Email: "ada@example.com"}, nil
	}
	t.Cleanup(func() { newDoctorHost, hostIdentity = oldHost, oldID })
	useForge(t, forgefake.New(forgefake.Repo("acme", "widget")))
	return h
}

// doctorGolden runs fctl doctor in dir (a factory, or not) and compares its
// text and JSON output with the goldens.
func doctorGolden(t *testing.T, name, dir, state string, wantCode int) {
	t.Helper()
	wd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	t.Chdir(dir)
	defer t.Chdir(wd)
	for _, ext := range []string{".txt", ".json"} {
		args := []string{"--state-dir", state, "doctor"}
		if ext == ".json" {
			args = append([]string{"--output", "json"}, args...)
		}
		code, out, errs := runIn(t, "", args...)
		if code != wantCode {
			t.Fatalf("%s%s: exit %d, want %d\n%s%s", name, ext, code, wantCode, out, errs)
		}
		out = strings.ReplaceAll(strings.ReplaceAll(out, dir, "<factory>"), state, "<state>")
		golden.Assert(t, filepath.Join(wd, "testdata", "doctor", name+ext), []byte(out))
	}
}

func TestDoctorHealthy(t *testing.T) {
	state := t.TempDir()
	doctorEnv(t, state)
	doctorGolden(t, "healthy", initFactory(t, nil), state, 0)
}

func TestDoctorUnreachableDaemon(t *testing.T) {
	state := t.TempDir()
	h := doctorEnv(t, state)
	h.pingErr = docker.Classify(errors.New("Cannot connect to the Docker daemon at unix:///var/run/docker.sock. Is the docker daemon running?"))
	doctorGolden(t, "unreachable", initFactory(t, nil), state, 1)
}

func TestDoctorMissingImage(t *testing.T) {
	state := t.TempDir()
	h := doctorEnv(t, state)
	h.imageErr[workspace.HelperImage] = docker.ClassifyPull(errors.New("pulling image "+workspace.HelperImage+": manifest unknown"), workspace.HelperImage, "")
	doctorGolden(t, "missing-image", initFactory(t, nil), state, 1)
}

func TestDoctorExpiredToken(t *testing.T) {
	state := t.TempDir()
	doctorEnv(t, state)
	useClock(t, time.Date(2028, 3, 1, 0, 0, 0, 0, time.UTC))
	doctorGolden(t, "expired-token", initFactory(t, nil), state, 1)
}

func TestDoctorRepositoryWithoutAccess(t *testing.T) {
	state := t.TempDir()
	doctorEnv(t, state)
	r := forgefake.Repo("acme", "widget")
	r.Permissions = forge.Permissions{Pull: true}
	useForge(t, forgefake.New(r))
	doctorGolden(t, "no-push-access", initFactory(t, nil), state, 1)
}

func TestDoctorOutsideFactory(t *testing.T) {
	state := t.TempDir()
	h := doctorEnv(t, state)
	h.info.Podman, h.info.Product = true, "Podman Engine"
	h.info.MemoryLimit = false
	doctorGolden(t, "outside-factory", t.TempDir(), state, 0)
}
