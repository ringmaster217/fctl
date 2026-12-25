//go:build live

package claudecode

// Live tests run the pinned Claude Code binary in a real Docker sandbox
// against the API. They need Docker and a Claude Code setup-token:
//
//	CLAUDE_CODE_OAUTH_TOKEN=... go test -tags live ./pkg/harness/claudecode
//
// (FCTL_SECRET_FCTL_CLAUDE_CODE_TOKEN works too). They skip without one.
// FCTL_LIVE_IMAGE overrides the runner image and FCTL_LIVE_MODEL the model.

import (
	"context"
	"os"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/ringmaster217/fctl/pkg/events"
	"github.com/ringmaster217/fctl/pkg/harness"
	"github.com/ringmaster217/fctl/pkg/sandbox"
	"github.com/ringmaster217/fctl/pkg/sandbox/docker"
)

const liveImage = "docker.io/library/node@sha256:d1ad65ef0c4244223de9fb5fb5752cf756231585484fd1de67e1d66e156ca4c5"

type live struct {
	ctx   context.Context
	b     *docker.Backend
	runID string
	inst  harness.Install
	image string
	token string
	model string
}

func liveSetup(t *testing.T) live {
	t.Helper()
	token := os.Getenv("CLAUDE_CODE_OAUTH_TOKEN")
	if token == "" {
		token = os.Getenv("FCTL_SECRET_FCTL_CLAUDE_CODE_TOKEN")
	}
	if token == "" {
		t.Skip("set CLAUDE_CODE_OAUTH_TOKEN to run live tests")
	}
	image := liveImage
	if v := os.Getenv("FCTL_LIVE_IMAGE"); v != "" {
		image = v
	}
	model := os.Getenv("FCTL_LIVE_MODEL")
	if model == "" {
		model = "haiku"
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	t.Cleanup(cancel)
	b, err := docker.New()
	if err != nil {
		t.Skipf("docker: %v", err)
	}
	t.Cleanup(func() { _ = b.Close() })
	plat, err := sandbox.PlatformFor(runtime.GOARCH)
	if err != nil {
		t.Fatal(err)
	}
	if err := b.EnsureImage(ctx, sandbox.Image{Ref: image, Platform: plat}); err != nil {
		t.Fatal(err)
	}
	inst, err := New().Prepare(ctx, b, plat)
	if err != nil {
		t.Fatal(err)
	}
	runID := events.NewRunID(time.Now())
	t.Cleanup(func() { _ = b.Sweep(context.Background(), runID) })
	return live{ctx: ctx, b: b, runID: runID, inst: inst, image: image, token: token, model: model}
}

func liveBox(t *testing.T, l live) sandbox.Sandbox {
	t.Helper()
	ctx, b, runID, image, inst := l.ctx, l.b, l.runID, l.image, l.inst
	home := sandbox.VolumeName(runID, "home")
	ws := sandbox.VolumeName(runID, "workspace")
	for _, v := range []string{home, ws} {
		if err := b.CreateVolume(ctx, sandbox.Volume{Name: v, RunID: runID}); err != nil {
			t.Fatal(err)
		}
	}
	mounts := append([]sandbox.Mount{{Volume: home, Target: sandbox.Home}, {Volume: ws, Target: "/workspace"}}, inst.Mounts...)
	sb, err := b.Start(ctx, sandbox.Spec{RunID: runID, Role: sandbox.RoleAgent, Image: image, Mounts: mounts, Env: inst.Env, WorkDir: "/workspace"})
	if err != nil {
		t.Fatal(err)
	}
	return sb
}

func TestLiveHeadlessAndResume(t *testing.T) {
	l := liveSetup(t)
	ctx, token, model := l.ctx, l.token, l.model

	sb := liveBox(t, l)
	s, err := New().Start(ctx, sb, harness.SessionRequest{
		SystemPrompt: "Answer in one word.",
		Prompt:       "Remember the word 'pelican'. Reply with just: ok",
		Model:        model,
		WorkDir:      "/workspace",
		Credential:   token,
	})
	if err != nil {
		t.Fatal(err)
	}
	sawInit := false
	for e := range s.Events() {
		if e.Kind == harness.EventInit {
			sawInit = true
		}
	}
	res, err := s.Wait()
	if err != nil {
		t.Fatal(err)
	}
	if !sawInit || res.SessionID == "" || res.Usage.Total() == 0 {
		t.Fatalf("result = %+v (init %v)", res, sawInit)
	}
	// Restart: a new container on the same volumes resumes the session.
	if err := sb.Remove(ctx); err != nil {
		t.Fatal(err)
	}
	sb = liveBox(t, l)
	s, err = New().Start(ctx, sb, harness.SessionRequest{
		Prompt:     "What word did I ask you to remember? Reply with just the word.",
		Model:      model,
		WorkDir:    "/workspace",
		Credential: token,
		ResumeID:   res.SessionID,
	})
	if err != nil {
		t.Fatal(err)
	}
	for range s.Events() {
	}
	res2, err := s.Wait()
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(strings.ToLower(res2.FinalMessage), "pelican") {
		t.Fatalf("resumed answer = %q", res2.FinalMessage)
	}
	_ = sb.Remove(ctx)
}

// TestLiveResumeNewWorkspace is what M2's inline stages do: the session is
// resumed in a new container whose workspace volume is new (cloned again from
// a bundle) but mounted at the same path, with a file changed by another
// stage in between. The home volume, which holds the session, is kept.
func TestLiveResumeNewWorkspace(t *testing.T) {
	l := liveSetup(t)
	ctx, b, token, model := l.ctx, l.b, l.token, l.model

	sb := liveBox(t, l)
	write := func(sb sandbox.Sandbox, content string) {
		t.Helper()
		code, err := sb.Exec(ctx, sandbox.ExecRequest{Cmd: []string{"sh", "-c", "printf '%s\\n' \"$1\" > /workspace/note.txt", "sh", content}})
		if err != nil || code != 0 {
			t.Fatalf("writing note.txt: %d %v", code, err)
		}
	}
	write(sb, "first")
	s, err := New().Start(ctx, sb, harness.SessionRequest{
		SystemPrompt: "Answer in one word.",
		Prompt:       "Remember the word 'heron'. Reply with just: ok",
		Model:        model,
		WorkDir:      "/workspace",
		Credential:   token,
	})
	if err != nil {
		t.Fatal(err)
	}
	for range s.Events() {
	}
	res, err := s.Wait()
	if err != nil {
		t.Fatal(err)
	}
	if err := sb.Remove(ctx); err != nil {
		t.Fatal(err)
	}
	// A new workspace volume at the same path, with the file changed.
	ws := sandbox.VolumeName(l.runID, "workspace")
	if err := b.RemoveVolume(ctx, ws); err != nil {
		t.Fatal(err)
	}
	sb = liveBox(t, l)
	write(sb, "second")
	s, err = New().Start(ctx, sb, harness.SessionRequest{
		Prompt:     "Reply with the word I asked you to remember, then a space, then the contents of /workspace/note.txt.",
		Model:      model,
		WorkDir:    "/workspace",
		Credential: token,
		ResumeID:   res.SessionID,
	})
	if err != nil {
		t.Fatal(err)
	}
	for range s.Events() {
	}
	res2, err := s.Wait()
	if err != nil {
		t.Fatal(err)
	}
	if res2.SessionID == "" || res2.SessionID == res.SessionID {
		t.Errorf("--fork-session: resumed session ID %q, original %q", res2.SessionID, res.SessionID)
	}
	got := strings.ToLower(res2.FinalMessage)
	if !strings.Contains(got, "heron") || !strings.Contains(got, "second") {
		t.Fatalf("resumed answer = %q", res2.FinalMessage)
	}
	_ = sb.Remove(ctx)
}

func TestLiveBadToken(t *testing.T) {
	l := liveSetup(t)
	ctx, model := l.ctx, l.model
	sb := liveBox(t, l)
	defer func() { _ = sb.Remove(context.Background()) }()
	s, err := New().Start(ctx, sb, harness.SessionRequest{Prompt: "hi", Model: model, WorkDir: "/workspace", Credential: "sk-ant-oat01-invalid"})
	if err != nil {
		t.Fatal(err)
	}
	for range s.Events() {
	}
	if _, err := s.Wait(); err == nil || !strings.Contains(err.Error(), "sign in") {
		t.Fatalf("err = %v", err)
	}
}
