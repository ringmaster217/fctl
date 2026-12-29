package workspace

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ringmaster217/fctl/internal/gittest"
	"github.com/ringmaster217/fctl/pkg/resolve"
	"github.com/ringmaster217/fctl/pkg/sandbox"
	"github.com/ringmaster217/fctl/pkg/sandbox/fake"
	"github.com/ringmaster217/fctl/pkg/store"
)

var ctx = context.Background()

type env struct {
	b      *fake.Backend
	runID  string
	vols   Volumes
	remote *gittest.Remote
	repo   Repo
}

func newEnv(t *testing.T, runID string) *env {
	t.Helper()
	b := fake.New(t.TempDir())
	vols := VolumesFor(runID)
	if err := vols.Create(ctx, b, runID); err != nil {
		t.Fatal(err)
	}
	r := gittest.NewRemote(t, map[string]string{"README.md": "hello\n", "test.sh": "exit 1\n"})
	return &env{b: b, runID: runID, vols: vols, remote: r,
		repo: Repo{Owner: "acme", Name: "widget", Dir: "widget", URL: r.URL, WorkBranch: "fctl/" + runID[:7] + "-fix"}}
}

func (e *env) ws(p string) string { return filepath.Join(e.b.VolumePath(e.vols.Workspace), p) }

func (e *env) git(t *testing.T, args ...string) string {
	t.Helper()
	return gittest.Git(t, e.ws(e.repo.Dir), args...)
}

func (e *env) start(t *testing.T) sandbox.Sandbox {
	t.Helper()
	sb, err := e.b.Start(ctx, sandbox.Spec{RunID: e.runID, Role: sandbox.RoleAgent, Image: "runner",
		Mounts: []sandbox.Mount{{Volume: e.vols.Workspace, Target: WorkspaceRoot}, {Volume: e.vols.State, Target: StateRoot}, {Volume: e.vols.Home, Target: sandbox.Home}}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = sb.Remove(ctx) })
	return sb
}

func TestClone(t *testing.T) {
	e := newEnv(t, "0abcdefghjkmnpqr")
	var log bytes.Buffer
	bases, err := Clone(ctx, e.b, CloneRequest{RunID: e.runID, Volumes: e.vols, Repos: []Repo{e.repo}, Token: "ghp_canarytoken1234567890", Log: &log})
	if err != nil {
		t.Fatalf("%v\n%s", err, log.String())
	}
	if len(bases) != 1 {
		t.Fatalf("bases %v", bases)
	}
	b := bases[0]
	if b.Repo != "acme/widget" || b.Branch != "main" || b.SHA != e.remote.SHA("main") || b.Work != e.repo.WorkBranch {
		t.Errorf("base %+v", b)
	}
	if got := e.git(t, "symbolic-ref", "--short", "HEAD"); got != e.repo.WorkBranch {
		t.Errorf("checked out %q", got)
	}
	if got := e.git(t, "remote", "get-url", "origin"); got != e.remote.URL {
		t.Errorf("origin %q", got)
	}
	if out := e.git(t, "config", "--list", "--local"); strings.Contains(out, "extraheader") || strings.Contains(out, "canary") {
		t.Errorf("credential in config:\n%s", out)
	}
	calls := e.b.Calls()
	var clone fake.Call
	for _, c := range calls {
		if c.Op == "RunOnce" {
			clone = c
		}
	}
	if clone.Spec.Image != HelperImage || clone.Spec.Role != sandbox.RoleClone || clone.Spec.Env["FCTL_TOKEN"] != "ghp_canarytoken1234567890" {
		t.Errorf("clone spec %+v", clone.Spec)
	}
	if strings.Contains(strings.Join(clone.Cmd, " "), "canary") {
		t.Error("token in the clone command line")
	}
}

func TestCloneUpdatePRBranch(t *testing.T) {
	e := newEnv(t, "0abcdefghjkmnpq2")
	head := e.remote.Branch("feature", map[string]string{"f.txt": "x"})
	e.repo.Branch, e.repo.WorkBranch = "feature", ""
	bases, err := Clone(ctx, e.b, CloneRequest{RunID: e.runID, Volumes: e.vols, Repos: []Repo{e.repo}})
	if err != nil {
		t.Fatal(err)
	}
	if bases[0].Branch != "feature" || bases[0].SHA != head || bases[0].Work != "feature" {
		t.Errorf("base %+v", bases[0])
	}
}

func TestCloneFailsClosedOnToken(t *testing.T) {
	e := newEnv(t, "0abcdefghjkmnpq3")
	const tok = "ghp_planted_token_value_xyz"
	e.remote.Commit("oops", map[string]string{"leak.txt": "token=" + tok})
	_, err := Clone(ctx, e.b, CloneRequest{RunID: e.runID, Volumes: e.vols, Repos: []Repo{e.repo}, Token: tok})
	if err == nil || !strings.Contains(err.Error(), "token was found") {
		t.Errorf("err = %v", err)
	}
}

func TestCloneFailure(t *testing.T) {
	e := newEnv(t, "0abcdefghjkmnpq4")
	e.repo.URL = "file:///nonexistent/repo.git"
	_, err := Clone(ctx, e.b, CloneRequest{RunID: e.runID, Volumes: e.vols, Repos: []Repo{e.repo}})
	if err == nil || !strings.Contains(err.Error(), "cloning acme/widget") {
		t.Errorf("err = %v", err)
	}
}

func TestSetupOncePerVolume(t *testing.T) {
	e := newEnv(t, "0abcdefghjkmnpq5")
	if _, err := Clone(ctx, e.b, CloneRequest{RunID: e.runID, Volumes: e.vols, Repos: []Repo{e.repo}}); err != nil {
		t.Fatal(err)
	}
	cmds := []SetupCommand{{Index: 0, Command: "echo run >> /fctl/state/count; echo out; echo err >&2"}, {Index: 2, Command: "test -f README.md && echo $SECRET_X"}}
	var log bytes.Buffer
	var lines []string
	req := SetupRequest{Sandbox: e.start(t), Commands: cmds, WorkDir: e.repo.Path(), Env: map[string]string{"SECRET_X": "sx"}, Log: &log,
		OnLine: func(_ SetupCommand, stream, line string) { lines = append(lines, stream+":"+line) }}
	skipped, err := RunSetup(ctx, req)
	if err != nil || skipped {
		t.Fatalf("first: %v %v", skipped, err)
	}
	if got := strings.Join(lines, ","); !strings.Contains(got, "stdout:out") || !strings.Contains(got, "stderr:err") || !strings.Contains(got, "stdout:sx") {
		t.Errorf("lines %s", got)
	}
	if !strings.Contains(log.String(), "$ echo run") || !strings.Contains(log.String(), "[3 stdout] sx") {
		t.Errorf("log:\n%s", log.String())
	}
	req.Sandbox = e.start(t) // a new container on the same volumes
	skipped, err = RunSetup(ctx, req)
	if err != nil || !skipped {
		t.Fatalf("second: %v %v", skipped, err)
	}
	b, _ := os.ReadFile(filepath.Join(e.b.VolumePath(e.vols.State), "count"))
	if string(b) != "run\n" {
		t.Errorf("setup ran %q times", b)
	}
	if _, err := os.Stat(filepath.Join(e.b.VolumePath(e.vols.State), "setup-done")); err != nil {
		t.Error("no marker")
	}
	if out := e.git(t, "status", "--porcelain"); out != "" {
		t.Errorf("setup left files in the git tree: %s", out)
	}
}

func TestSetupFailure(t *testing.T) {
	e := newEnv(t, "0abcdefghjkmnpq6")
	cmds := []SetupCommand{{Index: 0, Command: "true"}, {Index: 1, Command: "for i in 1 2 3; do echo line$i; done; exit 7"}, {Index: 2, Command: "echo never > /fctl/state/never"}}
	_, err := RunSetup(ctx, SetupRequest{Sandbox: e.start(t), Commands: cmds, WorkDir: WorkspaceRoot})
	var se *SetupError
	if !errors.As(err, &se) || se.Code != 7 || se.Command.Index != 1 || !strings.Contains(se.Tail, "line3") {
		t.Fatalf("err = %#v", err)
	}
	if !strings.Contains(err.Error(), "setup command 2") || !strings.Contains(err.Error(), "exited 7") {
		t.Errorf("message %q", err)
	}
	if _, err := os.Stat(filepath.Join(e.b.VolumePath(e.vols.State), "never")); err == nil {
		t.Error("a command after the failure ran")
	}
	if _, err := os.Stat(filepath.Join(e.b.VolumePath(e.vols.State), "setup-done")); err == nil {
		t.Error("marker written after a failure")
	}
}

func cloneAndWork(t *testing.T, e *env, script string) []Change {
	t.Helper()
	bases, err := Clone(ctx, e.b, CloneRequest{RunID: e.runID, Volumes: e.vols, Repos: []Repo{e.repo}})
	if err != nil {
		t.Fatal(err)
	}
	if script != "" {
		sb := e.start(t)
		var out bytes.Buffer
		ident := Identity{Name: "Agent", Email: "agent@example.com"}.Env()
		if code, err := sb.Exec(ctx, sandbox.ExecRequest{Cmd: []string{"sh", "-c", script}, Env: ident, WorkDir: e.repo.Path(), Streams: sandbox.Streams{Stdout: &out, Stderr: &out}}); err != nil || code != 0 {
			t.Fatalf("agent script: %d %v\n%s", code, err, out.String())
		}
		_ = sb.Remove(ctx)
	}
	changes, err := Commit(ctx, e.b, CommitRequest{RunID: e.runID, Volumes: e.vols, Bases: bases, Identity: Identity{Name: "Dev Person", Email: "dev@example.com"}})
	if err != nil {
		t.Fatal(err)
	}
	return changes
}

func TestCommitUncommittedWork(t *testing.T) {
	e := newEnv(t, "0abcdefghjkmnpq7")
	changes := cloneAndWork(t, e, `printf 'exit 0\n' > test.sh && git add test.sh && git commit -q -m "fix test" && echo new > new.txt`)
	c := changes[0]
	if !c.Changed || c.Commits != 2 || c.Branch != e.repo.WorkBranch || c.Base != e.remote.SHA("main") || len(c.Bundle) == 0 || len(c.Patch) == 0 {
		t.Fatalf("change %+v", c)
	}
	if got := e.git(t, "log", "-1", "--format=%an <%ae>%n%B"); !strings.Contains(got, "Dev Person <dev@example.com>") || !strings.Contains(got, "fctl-run: "+e.runID) {
		t.Errorf("last commit:\n%s", got)
	}
	if got := e.git(t, "log", "-1", "--skip=1", "--format=%an"); got != "Agent" {
		t.Errorf("agent's commit author %q", got)
	}
	if got := e.git(t, "rev-parse", FinalRef(e.runID)); got != c.Head {
		t.Errorf("final ref %s, head %s", got, c.Head)
	}
	if out := e.git(t, "status", "--porcelain"); out != "" {
		t.Errorf("left uncommitted: %s", out)
	}
	if !bytes.Contains(c.Patch, []byte("Subject: [PATCH 1/2] fix test")) {
		t.Errorf("patch:\n%s", c.Patch)
	}
}

// TestCommitDiffFrom checks Change.Diff: the attempt's own changes, from
// the commit it started at (CommitRequest.From) rather than the base.
func TestCommitDiffFrom(t *testing.T) {
	e := newEnv(t, "0abcdefghjkmnpqa")
	first := cloneAndWork(t, e, `echo one > one.txt && git add one.txt && git commit -qm one`)[0]
	if !bytes.Contains(first.Diff, []byte("+one")) {
		t.Fatalf("first diff (from the base):\n%s", first.Diff)
	}
	sb := e.start(t)
	ident := Identity{Name: "Agent", Email: "agent@example.com"}.Env()
	if code, err := sb.Exec(ctx, sandbox.ExecRequest{Cmd: []string{"sh", "-c", "echo two > two.txt"}, Env: ident, WorkDir: e.repo.Path()}); err != nil || code != 0 {
		t.Fatalf("agent: %d %v", code, err)
	}
	_ = sb.Remove(ctx)
	bases := []store.Base{{Repo: e.repo.FullName(), Dir: e.repo.Dir, SHA: first.Base}}
	changes, err := Commit(ctx, e.b, CommitRequest{RunID: e.runID, Volumes: e.vols, Bases: bases, Identity: Identity{Name: "Dev", Email: "d@example.com"},
		From: map[string]string{e.repo.Dir: first.Head}})
	if err != nil {
		t.Fatal(err)
	}
	c := changes[0]
	if !bytes.Contains(c.Diff, []byte("+two")) || bytes.Contains(c.Diff, []byte("+one")) || !bytes.Contains(c.Patch, []byte("one.txt")) {
		t.Errorf("second diff should hold two.txt only:\n%s\npatch:\n%s", c.Diff, c.Patch)
	}
	// An attempt that changed nothing since its start has no diff.
	again, err := Commit(ctx, e.b, CommitRequest{RunID: e.runID, Volumes: e.vols, Bases: bases, Identity: Identity{Name: "Dev", Email: "d@example.com"},
		From: map[string]string{e.repo.Dir: c.Head}})
	if err != nil || len(again[0].Diff) != 0 || !again[0].Changed {
		t.Errorf("unchanged attempt: %+v %v", again[0], err)
	}
}

func TestCommitNoChange(t *testing.T) {
	e := newEnv(t, "0abcdefghjkmnpq8")
	changes := cloneAndWork(t, e, "")
	c := changes[0]
	if c.Changed || c.Commits != 0 || c.Bundle != nil || c.Head != c.Base || AnyChanged(changes) {
		t.Errorf("change %+v", c)
	}
}

func TestBundleRoundTrip(t *testing.T) {
	e := newEnv(t, "0abcdefghjkmnpq9")
	changes := cloneAndWork(t, e, `echo fixed > test.sh && git commit -qam "fix"`)
	c := changes[0]

	// The bundle applies to a plain clone of the base, as a user would.
	dir := t.TempDir()
	gittest.Git(t, dir, "clone", "-q", e.remote.URL, "w")
	bundle := filepath.Join(dir, "final.bundle")
	if err := os.WriteFile(bundle, c.Bundle, 0o644); err != nil {
		t.Fatal(err)
	}
	gittest.Git(t, filepath.Join(dir, "w"), "fetch", "-q", bundle, FinalRef(e.runID)+":refs/heads/result")
	if got := gittest.Git(t, filepath.Join(dir, "w"), "rev-parse", "result"); got != c.Head {
		t.Errorf("fetched %s, want %s", got, c.Head)
	}
	patch := filepath.Join(dir, "changes.patch")
	_ = os.WriteFile(patch, c.Patch, 0o644)
	gittest.Git(t, filepath.Join(dir, "w"), "am", "-q", patch)
	if b, _ := os.ReadFile(filepath.Join(dir, "w", "test.sh")); string(b) != "fixed\n" {
		t.Errorf("after git am: %q", b)
	}

	// A new run starts from the bundle on top of the base (M2's child runs).
	e2 := newEnv(t, "1abcdefghjkmnpqr")
	e2.remote, e2.repo.URL = e.remote, e.remote.URL
	bases, err := Clone(ctx, e2.b, CloneRequest{RunID: e2.runID, Volumes: e2.vols, Repos: []Repo{e2.repo},
		Restore: map[string]Restore{e2.repo.Dir: {Bundle: c.Bundle, Base: c.Base}}})
	if err != nil {
		t.Fatal(err)
	}
	if bases[0].SHA != c.Head {
		t.Errorf("restored base %s, want %s", bases[0].SHA, c.Head)
	}
	if got := gittest.Git(t, e2.ws("widget"), "symbolic-ref", "--short", "HEAD"); got != e2.repo.WorkBranch {
		t.Errorf("restored branch %q", got)
	}
	if _, err := os.Stat(filepath.Join(e2.b.VolumePath(e2.vols.State), "restore")); err == nil {
		t.Error("restore directory left behind")
	}

	// A complete bundle needs no remote at all.
	full := filepath.Join(dir, "full.bundle")
	gittest.Git(t, e.ws("widget"), "bundle", "create", "-q", full, FinalRef(e.runID))
	fb, _ := os.ReadFile(full)
	e3 := newEnv(t, "2abcdefghjkmnpqr")
	e3.repo.URL = "file:///nonexistent.git"
	bases, err = Clone(ctx, e3.b, CloneRequest{RunID: e3.runID, Volumes: e3.vols, Repos: []Repo{e3.repo}, Restore: map[string]Restore{"widget": {Bundle: fb}}})
	if err != nil {
		t.Fatal(err)
	}
	if bases[0].SHA != c.Head {
		t.Errorf("full-bundle base %s, want %s", bases[0].SHA, c.Head)
	}
}

func TestPreflightImage(t *testing.T) {
	e := newEnv(t, "0abcdefghjkmnpqa")
	sb := e.start(t)
	if err := PreflightImage(ctx, sb, "img", "", ""); err != nil {
		t.Errorf("preflight: %v", err)
	}
	if err := PreflightImage(ctx, sb, "img", "Claude Code", "/nonexistent/claude"); err == nil || !strings.Contains(err.Error(), "glibc") {
		t.Errorf("missing claude: %v", err)
	}
	e.b.BeforeRun = func(sandbox.Spec, []string, sandbox.Streams) (bool, int, error) {
		return true, 10, nil
	}
	if err := PreflightImage(ctx, sb, "img", "", ""); err == nil || !strings.Contains(err.Error(), "no git") {
		t.Errorf("no git: %v", err)
	}
}

func TestLayoutAndNames(t *testing.T) {
	repos := Layout([]resolve.Repository{
		{Owner: "a", Name: "api"}, {Owner: "b", Name: "api"}, {Owner: "a", Name: "web"},
		{Owner: "a", Name: "big", Deferred: true},
		{Owner: "a", Name: "wanted", Deferred: true, RequiredBy: []resolve.Source{{Level: resolve.LevelWorker}}},
	})
	var dirs []string
	for _, r := range repos {
		dirs = append(dirs, r.Dir)
	}
	if got := strings.Join(dirs, ","); got != "a-api,b-api,web,wanted" {
		t.Errorf("dirs %s", got)
	}
	if repos[2].URL != "https://github.com/a/web.git" {
		t.Errorf("url %s", repos[2].URL)
	}
	if WorkDir(repos) != "/workspace" || WorkDir(repos[:1]) != "/workspace/a-api" {
		t.Error("WorkDir")
	}
	for in, want := range map[string]string{
		"Fix the failing test!":   "fctl/abc1234-fix-the-failing-test",
		"":                        "fctl/abc1234",
		"Ünïcode & stuff":         "fctl/abc1234-n-code-stuff",
		strings.Repeat("ab ", 30): "fctl/abc1234-ab-ab-ab-ab-ab-ab-ab-ab-ab-ab-ab-ab-ab",
	} {
		if got := BranchName("abc1234", in); got != want {
			t.Errorf("BranchName(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestHostIdentity(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	t.Setenv("GIT_CONFIG_GLOBAL", filepath.Join(home, "gc"))
	if _, err := HostIdentity(ctx); !errors.Is(err, ErrNoIdentity) {
		t.Errorf("unset: %v", err)
	}
	for _, kv := range [][2]string{{"user.name", "Dev"}, {"user.email", "dev@example.com"}} {
		if err := exec.Command("git", "config", "--global", kv[0], kv[1]).Run(); err != nil {
			t.Fatal(err)
		}
	}
	id, err := HostIdentity(ctx)
	if err != nil || id.Name != "Dev" || id.Email != "dev@example.com" {
		t.Errorf("%+v %v", id, err)
	}
	if id.Env()["GIT_COMMITTER_EMAIL"] != "dev@example.com" {
		t.Error("Env")
	}
}

func TestRunnerFor(t *testing.T) {
	if _, err := RunnerFor(nil); err == nil {
		t.Fatal("nil runner accepted")
	}
}

func TestPickRepos(t *testing.T) {
	all := []resolve.Repository{{Owner: "acme", Name: "widget"}, {Owner: "acme", Name: "docs", Deferred: true}}
	got, err := PickRepos(all, []string{"ACME/docs"})
	if err != nil || len(got) != 1 || got[0].Name != "docs" || got[0].Deferred {
		t.Fatalf("%+v %v", got, err)
	}
	for _, bad := range []string{"widget", "acme/", "acme/x/y", "acme/other"} {
		if _, err := PickRepos(all, []string{bad}); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
	if FactoryRepos(nil) != nil {
		t.Error("nil manifest")
	}
}
