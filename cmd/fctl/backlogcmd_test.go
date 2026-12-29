package main

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ringmaster217/fctl/internal/gittest"
	"github.com/ringmaster217/fctl/pkg/engine"
	"github.com/ringmaster217/fctl/pkg/events"
	"github.com/ringmaster217/fctl/pkg/fault"
	"github.com/ringmaster217/fctl/pkg/forge"
	forgefake "github.com/ringmaster217/fctl/pkg/forge/fake"
	"github.com/ringmaster217/fctl/pkg/harness"
	hfake "github.com/ringmaster217/fctl/pkg/harness/fake"
	"github.com/ringmaster217/fctl/pkg/llm"
	"github.com/ringmaster217/fctl/pkg/router"
	"github.com/ringmaster217/fctl/pkg/sandbox/fake"
	"github.com/ringmaster217/fctl/pkg/secrets"
	"github.com/ringmaster217/fctl/pkg/store/sqlite"
	"github.com/ringmaster217/fctl/pkg/workspace"
)

const backlogFactory = `schemaVersion: "0.2.0"
name: backlog factory
codeForges:
  - github
repositories:
  - owner: acme
    name: widget
workerDefaults:
  harness:
    type: claude-code
    model: claude-sonnet-5-5
  runner: linux
blueprint:
  worker: foreman
  start:
    to: implement
  stages:
    implement:
      worker: foreman
      prompt: Implement the change.
      gates:
        signoff:
          prompt: Approve the change.
          outputs: approve or reject
      to: end
`

type okModel struct{}

func (okModel) Complete(context.Context, llm.Request) (llm.Response, error) {
	return llm.Response{Text: "ok"}, nil
}

// backlogEnv is a factory, a fake GitHub and an engine on the fake backend
// behind the fctl commands.
type backlogEnv struct {
	t              *testing.T
	state, factory string
	forge          *forgefake.Forge
	harness        *hfake.Harness
}

func newBacklogEnv(t *testing.T) *backlogEnv {
	t.Helper()
	e := &backlogEnv{t: t, state: t.TempDir(), factory: filepath.Join(t.TempDir(), "factory"),
		forge: forgefake.New(forgefake.Repo("acme", "widget")), harness: &hfake.Harness{}}
	for p, c := range map[string]string{
		"factory.yaml":              backlogFactory,
		"runners/linux.yaml":        "description: test\nplatform:\n  os: linux\n  linux:\n    dockerImage: runner:test\n",
		"workers/foreman/worker.md": "---\nworkerRole: foreman\n---\nYou are the foreman.\n",
	} {
		full := filepath.Join(e.factory, p)
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(c), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	for _, env := range []string{"GH_TOKEN", "GITHUB_TOKEN", "CLAUDE_CODE_OAUTH_TOKEN"} {
		t.Setenv(env, "")
	}
	sp := secrets.FileProvider{Path: filepath.Join(e.state, "secrets.yaml")}
	for name, v := range map[string]string{secrets.ClaudeCodeToken: "sk-ant-oat01-testtoken", secrets.GitHubToken: "ghp_testtoken"} {
		if err := sp.Set(name, v); err != nil {
			t.Fatal(err)
		}
	}
	e.harness.Script = hfake.Script{
		Commands:   []string{`echo "work done" > work.txt`},
		ResultJSON: `{"summary":"Fixed it."}`,
		Result:     harness.Result{SessionID: "s1"},
	}
	remote := gittest.NewRemote(t, map[string]string{"README.md": "hi\n"})
	backend := fake.New(t.TempDir())

	oldForge, oldRunner := newForge, newTaskRunner
	t.Cleanup(func() { newForge, newTaskRunner = oldForge, oldRunner })
	newForge = func(string) (forge.Forge, error) { return e.forge, nil }
	newTaskRunner = func(ctx context.Context, gf *globalFlags, bus *events.Bus, _ io.Writer, gates engine.GateResponder) (taskRunner, func(), error) {
		st, err := sqlite.Open(ctx, e.state)
		if err != nil {
			return nil, nil, err
		}
		reg := harness.NewRegistry()
		if err := reg.Register(e.harness); err != nil {
			return nil, nil, err
		}
		chain, _ := secretsChain(gf)
		return &engine.Engine{Backend: backend, Harnesses: reg, Store: st, Secrets: chain, Bus: bus, Forge: e.forge, GitHubToken: "ghp_testtoken", Gates: gates,
			Model:  func(context.Context, engine.ModelRequest) (llm.Completer, error) { return okModel{}, nil },
			Router: func(llm.Completer, router.Config) router.Router { return &router.Fake{} },
			Identity: func(context.Context) (workspace.Identity, error) {
				return workspace.Identity{Name: "Dev", Email: "dev@example.com"}, nil
			},
			Getenv:  func(string) string { return "" },
			RepoURL: func(string, string) string { return remote.URL },
		}, func() { _ = st.Close() }, nil
	}
	return e
}

func (e *backlogEnv) fctl(args ...string) (int, string) {
	e.t.Helper()
	code, out, errs := runIn(e.t, "", append([]string{"--state-dir", e.state, "--factory", e.factory}, args...)...)
	return code, out + errs
}

func (e *backlogEnv) labels(n int) []string {
	e.t.Helper()
	i, err := e.forge.Issue(context.Background(), "acme", "widget", n)
	if err != nil {
		e.t.Fatal(err)
	}
	return i.Labels
}

// TestBacklogEndToEnd labels an issue, runs the backlog, answers the gate
// with a /fctl comment and runs it again.
func TestBacklogEndToEnd(t *testing.T) {
	e := newBacklogEnv(t)
	e.forge.AddIssue("acme", "widget", forge.Issue{Title: "Fix \x1b[31mthe test", Labels: []string{"fctl"}})

	code, out := e.fctl("backlog", "list")
	if code != 0 || !strings.Contains(out, "acme/widget#1  ready") || strings.Contains(out, "\x1b") {
		t.Fatalf("list: %d\n%q", code, out)
	}
	code, out = e.fctl("backlog", "run")
	if code != 0 || !slices.Equal(e.labels(1), []string{"fctl", "fctl:waiting"}) {
		t.Fatalf("run: %d %v\n%s", code, e.labels(1), out)
	}
	// With no reply, the waiting run stays where it is.
	code, out = e.fctl("backlog", "run")
	if code != 0 || !strings.Contains(out, "nothing to run") {
		t.Fatalf("run without a reply: %d\n%s", code, out)
	}
	code, out = e.fctl("run", "--issue", "1")
	if code != 1 || !strings.Contains(out, "is waiting") {
		t.Fatalf("run --issue on a waiting issue: %d\n%s", code, out)
	}

	e.forge.AddComment("acme", "widget", 1, forgefake.Login, "/fctl approve")
	code, out = e.fctl("backlog", "run")
	if code != 0 || !slices.Equal(e.labels(1), []string{"fctl", "fctl:done"}) {
		t.Fatalf("run with a reply: %d %v\n%s", code, e.labels(1), out)
	}
	if len(e.forge.Created) != 1 || !strings.Contains(e.forge.Created[0].Body, "Closes acme/widget#1") {
		t.Fatalf("pull requests %+v", e.forge.Created)
	}
	cs, _ := e.forge.IssueComments(context.Background(), "acme", "widget", 1)
	if last := cs[len(cs)-1].Body; !strings.Contains(last, "succeeded") || !strings.Contains(last, "/pull/") {
		t.Errorf("last comment:\n%s", last)
	}
	code, out = e.fctl("backlog", "list")
	if code != 0 || !strings.Contains(out, "no issues to list") {
		t.Fatalf("list afterwards: %d\n%s", code, out)
	}
}

func TestBacklogFailuresAndLimit(t *testing.T) {
	e := newBacklogEnv(t)
	for range 3 {
		e.forge.AddIssue("acme", "widget", forge.Issue{Title: "Fix it", Labels: []string{"fctl"}})
	}
	e.forge.CreateErr = context.DeadlineExceeded
	// A failed run does not stop the loop; --limit stops it after two.
	code, out := e.fctl("backlog", "run", "--limit", "2")
	if code != 1 || !slices.Contains(e.labels(1), "fctl:failed") || !slices.Contains(e.labels(2), "fctl:failed") || !slices.Equal(e.labels(3), []string{"fctl"}) {
		t.Fatalf("limit: %d %v %v %v\n%s", code, e.labels(1), e.labels(2), e.labels(3), out)
	}
}

// onWait replaces the wait between checks: step is called with the number of
// the wait, from 1, and the watch is interrupted when it returns false.
func onWait(t *testing.T, step func(n int) bool) {
	t.Helper()
	old := pollWait
	t.Cleanup(func() { pollWait = old })
	n := 0
	pollWait = func(context.Context, time.Duration) error {
		n++
		if step(n) {
			return nil
		}
		return context.Canceled
	}
}

func TestBacklogWatch(t *testing.T) {
	e := newBacklogEnv(t)
	waits := 0
	onWait(t, func(n int) bool {
		waits = n
		if n == 2 {
			e.forge.AddIssue("acme", "widget", forge.Issue{Title: "Fix it", Labels: []string{"fctl"}})
		}
		return n < 4
	})
	code, out := e.fctl("backlog", "run", "--watch")
	if code != 130 || waits != 4 || !slices.Contains(e.labels(1), "fctl:waiting") {
		t.Fatalf("watch: %d after %d waits, %v\n%s", code, waits, e.labels(1), out)
	}
	// Once at the start and once after the run.
	if n := strings.Count(out, "waiting for issues (checking every 5m)"); n != 2 || strings.Contains(out, "nothing to run") {
		t.Errorf("%d waiting messages:\n%s", n, out)
	}
}

func TestBacklogWatchErrors(t *testing.T) {
	e := newBacklogEnv(t)
	e.forge.IssueErr = errors.New("connection reset")
	onWait(t, func(n int) bool {
		if n == 2 {
			e.forge.IssueErr = fault.New(fault.GitHubTokenInvalid, "", errors.New("GitHub rejected the token"))
		}
		return n < 5
	})
	code, out := e.fctl("backlog", "run", "--watch")
	if code != 1 || strings.Count(out, "trying again in 5m") != 2 || !strings.Contains(out, "rejected the token") {
		t.Fatalf("watch: %d\n%s", code, out)
	}
	// Without --watch any error ends the command.
	e.forge.IssueErr = errors.New("connection reset")
	if code, out := e.fctl("backlog", "run"); code != 1 || strings.Contains(out, "trying again") {
		t.Fatalf("run: %d\n%s", code, out)
	}
}

func TestBacklogWatchLimit(t *testing.T) {
	e := newBacklogEnv(t)
	onWait(t, func(n int) bool {
		e.forge.AddIssue("acme", "widget", forge.Issue{Title: "Fix it", Labels: []string{"fctl"}})
		return n < 5
	})
	code, out := e.fctl("backlog", "run", "--watch", "--interval", "10s", "--limit", "2")
	if code != 0 || !slices.Contains(e.labels(2), "fctl:waiting") {
		t.Fatalf("watch: %d\n%s", code, out)
	}
}

func TestBacklogWatchUsage(t *testing.T) {
	e := newBacklogEnv(t)
	for _, args := range [][]string{{"--interval", "1m"}, {"--watch", "--interval", "9s"}} {
		if code, out := e.fctl(append([]string{"backlog", "run"}, args...)...); code != 2 {
			t.Errorf("%v: exit %d\n%s", args, code, out)
		}
	}
}

func TestBacklogBlocked(t *testing.T) {
	e := newBacklogEnv(t)
	e.forge.AddIssue("acme", "widget", forge.Issue{Title: "Fix it", Labels: []string{"fctl"}, BlockedBy: 1})

	code, out := e.fctl("backlog", "list")
	if code != 0 || !strings.Contains(out, "blocked") {
		t.Fatalf("list: %d\n%s", code, out)
	}
	code, out = e.fctl("backlog", "run")
	if code != 0 || !strings.Contains(out, "nothing to run") || !slices.Equal(e.labels(1), []string{"fctl"}) {
		t.Fatalf("blocked: %d %v\n%s", code, e.labels(1), out)
	}
	e.forge.SetBlockedBy("acme", "widget", 1, 0)
	code, out = e.fctl("backlog", "run")
	if code != 0 || !slices.Contains(e.labels(1), "fctl:waiting") {
		t.Fatalf("unblocked: %d %v\n%s", code, e.labels(1), out)
	}
}

func TestRunIssueUsage(t *testing.T) {
	e := newBacklogEnv(t)
	for _, args := range [][]string{{"run", "--issue", "1", "task"}, {"run", "--issue", "x"}, {"run", "--issue", "other/repo#1"}} {
		if code, out := e.fctl(args...); code != 2 {
			t.Errorf("%v: exit %d\n%s", args, code, out)
		}
	}
}
