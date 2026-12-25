//go:build docker

package engine

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/ringmaster217/fctl/internal/gittest"
	"github.com/ringmaster217/fctl/internal/gittest/gitserver"
	"github.com/ringmaster217/fctl/pkg/events"
	"github.com/ringmaster217/fctl/pkg/harness"
	hfake "github.com/ringmaster217/fctl/pkg/harness/fake"
	"github.com/ringmaster217/fctl/pkg/resolve"
	"github.com/ringmaster217/fctl/pkg/sandbox"
	"github.com/ringmaster217/fctl/pkg/sandbox/docker"
	"github.com/ringmaster217/fctl/pkg/score"
	"github.com/ringmaster217/fctl/pkg/secrets"
	"github.com/ringmaster217/fctl/pkg/store"
	"github.com/ringmaster217/fctl/pkg/store/sqlite"
	"github.com/ringmaster217/fctl/pkg/validate"
	"github.com/ringmaster217/fctl/pkg/workspace"
)

// TestDockerSandboxedJudge runs a judge session (the fake harness, in a
// real container) on a stored run and checks its sandbox: the workspace at
// the target's commit, the scorer's secret present, no GitHub token.
func TestDockerSandboxedJudge(t *testing.T) {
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
	const token = "ghp_CANARY_docker_judge_token_0123456789"
	remote := gittest.NewRemote(t, map[string]string{"README.md": "judged\n"})
	pin := remote.SHA("main")
	remote.Commit("later", map[string]string{"README.md": "later\n"})
	srvID := "djsv" + time.Now().Format("150405") + "abcdef"
	defer func() { _ = b.Sweep(context.Background(), srvID) }()
	srv := gitserver.Start(ctx, t, b, srvID, remote, token)

	dir := filepath.Join(t.TempDir(), "factory")
	write(t, dir, map[string]string{
		"factory.yaml":              factoryYAML,
		"runners/linux.yaml":        "platform:\n  linux:\n    dockerImage: " + workspace.HelperImage + "\n",
		"workers/foreman/worker.md": workerMD,
	})
	res, err := validate.Run(dir)
	if err != nil || res.Summary.Errors > 0 {
		t.Fatalf("factory: %v %+v", err, res)
	}
	st, err := sqlite.Open(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = st.Close() }()
	sp := secrets.FileProvider{Path: filepath.Join(t.TempDir(), "secrets.yaml")}
	_ = sp.Set(secrets.ClaudeCodeToken, "sk-ant-oat01-testtoken")
	_ = sp.Set("JUDGE_SECRET", "judge-secret-value")
	h := &hfake.Harness{TypeName: "claude-code", Script: hfake.Script{
		Commands: []string{
			`test "$(git rev-parse HEAD)" = ` + pin,
			`grep -qx judged README.md`,
			`test "$JUDGE_SECRET" = judge-secret-value`,
			`! env | grep -q ` + token,
			`! grep -rqsF ` + token + ` /workspace /fctl/state "$HOME"`,
		},
		ResultJSON: `{"label":"pass","reason":"checked the sandbox"}`,
		Result:     harness.Result{SessionID: "j1", Usage: events.Usage{OutputTokens: 9}},
	}}
	reg := harness.NewRegistry()
	if err := reg.Register(h); err != nil {
		t.Fatal(err)
	}
	e := &Engine{Backend: b, Harnesses: reg, Store: st, Secrets: sp, Bus: events.NewBus(), GitHubToken: token,
		Getenv: func(string) string { return "" }, RepoURL: func(string, string) string { return srv.URL }}

	run := &store.Run{ID: events.NewRunID(time.Now()), Factory: "test factory", Task: "Judge me", Worker: "foreman", Status: store.StatusSucceeded,
		StartedAt: time.Now().UTC(), Bases: []store.Base{{Repo: "acme/widget", Dir: "widget", Branch: "main", SHA: pin, Work: "fctl/x"}}}
	if err := st.CreateRun(ctx, run); err != nil {
		t.Fatal(err)
	}
	j := score.Sandboxed{Runner: &JudgeAgents{E: e, F: res.Factory, Res: resolve.Resolve(res.Factory)}}
	target := score.Target{Scorer: "Quality", ScorerSlug: "quality", Kind: store.TargetTask}
	v, err := j.Judge(ctx, score.JudgeRequest{Rubric: judgeRubric(), Target: target, Model: "claude-haiku-4-5", Dossier: "# Target\n",
		Runner: "linux", Run: run, Secrets: []string{"JUDGE_SECRET"}, Artifact: score.JudgePrefix(1, "quality", target)})
	if err != nil {
		t.Fatal(err)
	}
	if v.Label != "pass" || v.Judge != store.JudgeSandboxed {
		t.Fatalf("%+v", v)
	}
}
