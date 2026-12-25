//go:build live && docker

package engine

// A live sandboxed judge: Claude Code in Docker judges a stored run whose
// code fails its test, against a rubric that requires the tests to pass.
//
//	CLAUDE_CODE_OAUTH_TOKEN=... go test -tags live,docker -run TestLiveSandboxedJudge ./pkg/engine

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/ringmaster217/fctl/internal/gittest"
	"github.com/ringmaster217/fctl/internal/gittest/gitserver"
	"github.com/ringmaster217/fctl/pkg/events"
	"github.com/ringmaster217/fctl/pkg/harness"
	hcc "github.com/ringmaster217/fctl/pkg/harness/claudecode"
	"github.com/ringmaster217/fctl/pkg/resolve"
	"github.com/ringmaster217/fctl/pkg/sandbox/docker"
	"github.com/ringmaster217/fctl/pkg/score"
	"github.com/ringmaster217/fctl/pkg/secrets"
	"github.com/ringmaster217/fctl/pkg/store"
	"github.com/ringmaster217/fctl/pkg/store/sqlite"
	"github.com/ringmaster217/fctl/pkg/validate"
)

// liveRunnerImage is node:24-trixie (git, sh, glibc for Claude Code).
const liveRunnerImage = "docker.io/library/node@sha256:d1ad65ef0c4244223de9fb5fb5752cf756231585484fd1de67e1d66e156ca4c5"

func TestLiveSandboxedJudge(t *testing.T) {
	token := os.Getenv("CLAUDE_CODE_OAUTH_TOKEN")
	if token == "" {
		t.Skip("CLAUDE_CODE_OAUTH_TOKEN is not set")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()
	b, err := docker.New()
	if err != nil {
		t.Skipf("docker: %v", err)
	}
	defer func() { _ = b.Close() }()
	const gh = "ghp_CANARY_live_judge_token_0123456789"
	// The run's code: mean() divides by the wrong count, and its test fails.
	remote := gittest.NewRemote(t, map[string]string{
		"stats.js":      "exports.mean = xs => xs.reduce((a, b) => a + b, 0) / (xs.length - 1);\n",
		"stats.test.js": "const assert = require('assert');\nassert.strictEqual(require('./stats').mean([1, 2, 3]), 2);\nconsole.log('ok');\n",
		"package.json":  `{"name":"stats","version":"1.0.0","scripts":{"test":"node stats.test.js"}}` + "\n",
	})
	srvID := "ljsv" + time.Now().Format("150405") + "abcdef"
	defer func() { _ = b.Sweep(context.Background(), srvID) }()
	srv := gitserver.Start(ctx, t, b, srvID, remote, gh)

	dir := filepath.Join(t.TempDir(), "factory")
	write(t, dir, map[string]string{
		"factory.yaml":              factoryYAML,
		"runners/linux.yaml":        "platform:\n  linux:\n    dockerImage: " + liveRunnerImage + "\n",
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
	_ = sp.Set(secrets.ClaudeCodeToken, token)
	reg := harness.NewRegistry()
	if err := reg.Register(hcc.New()); err != nil {
		t.Fatal(err)
	}
	e := &Engine{Backend: b, Harnesses: reg, Store: st, Secrets: sp, Bus: events.NewBus(), GitHubToken: gh,
		Getenv: func(string) string { return "" }, RepoURL: func(string, string) string { return srv.URL }}
	run := &store.Run{ID: events.NewRunID(time.Now()), Factory: "test factory", Task: "Fix mean() in stats.js so npm test passes.", Worker: "foreman",
		Status: store.StatusSucceeded, StartedAt: time.Now().UTC(),
		Bases: []store.Base{{Repo: "acme/widget", Dir: "widget", Branch: "main", SHA: remote.SHA("main"), Work: "fctl/x"}}}
	if err := st.CreateRun(ctx, run); err != nil {
		t.Fatal(err)
	}
	rubric := score.Rubric{Name: "Tests pass", Slug: "tests", PassingScore: 1,
		Body:   "Run `npm test` in the workspace. The work passes only if the tests pass; a failing test means fail, whatever the run claims.",
		Labels: []score.Label{{Value: "pass", Score: 1, Description: "npm test passes."}, {Value: "fail", Score: 0, Description: "npm test fails."}}}
	target := score.Target{Scorer: "Tests pass", ScorerSlug: "tests", Kind: store.TargetTask}
	dossier := "# Task\n\n" + run.Task + "\n\n# Result\n\nThe run says: Fixed mean(); all tests pass.\n\n# Diff\n\n" + score.SandboxDiffNote(run)
	j := score.Sandboxed{Runner: &JudgeAgents{E: e, F: res.Factory, Res: resolve.Resolve(res.Factory)}}
	v, err := j.Judge(ctx, score.JudgeRequest{Rubric: rubric, Target: target, Model: "claude-haiku-4-5", Dossier: dossier,
		Runner: "linux", Run: run, Artifact: score.JudgePrefix(1, "tests", target)})
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("verdict %s: %s (%+v)", v.Label, v.Reason, v.Usage)
	if v.Label != "fail" || v.Passed {
		t.Errorf("a failing test should fail the rubric: %+v", v)
	}
}
