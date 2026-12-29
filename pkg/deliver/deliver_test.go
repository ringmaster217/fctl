package deliver

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/ringmaster217/fctl/internal/gittest"
	"github.com/ringmaster217/fctl/pkg/forge"
	forgefake "github.com/ringmaster217/fctl/pkg/forge/fake"
	"github.com/ringmaster217/fctl/pkg/sandbox"
	"github.com/ringmaster217/fctl/pkg/sandbox/fake"
	"github.com/ringmaster217/fctl/pkg/spec"
	"github.com/ringmaster217/fctl/pkg/store"
	"github.com/ringmaster217/fctl/pkg/workspace"
)

var ctx = context.Background()

const token = "ghp_canarytoken1234567890"

// env is a run whose repositories have been cloned, worked on and committed.
type env struct {
	b       *fake.Backend
	runID   string
	vols    workspace.Volumes
	remotes map[string]*gittest.Remote // by dir
	repos   []workspace.Repo
	bases   []store.Base
	changes []workspace.Change
	forge   *forgefake.Forge
}

// newEnv clones one repository per name (owner acme) and runs each agent
// script in its repository; "" leaves a repository unchanged.
func newEnv(t *testing.T, runID string, scripts map[string]string, prep func(*env)) *env {
	t.Helper()
	b := fake.New(t.TempDir())
	e := &env{b: b, runID: runID, vols: workspace.VolumesFor(runID), remotes: map[string]*gittest.Remote{}, forge: forgefake.New()}
	if err := e.vols.Create(ctx, b, runID); err != nil {
		t.Fatal(err)
	}
	names := make([]string, 0, len(scripts))
	for n := range scripts {
		names = append(names, n)
	}
	sortStrings(names)
	for _, n := range names {
		r := gittest.NewRemote(t, map[string]string{"README.md": "hello\n", "test.sh": "exit 1\n"})
		e.remotes[n] = r
		e.repos = append(e.repos, workspace.Repo{Owner: "acme", Name: n, Dir: n, URL: r.URL, WorkBranch: "fctl/" + runID[:7] + "-fix"})
		e.forge.AddRepo(forgefake.Repo("acme", n))
	}
	if prep != nil {
		prep(e)
	}
	bases, err := workspace.Clone(ctx, b, workspace.CloneRequest{RunID: runID, Volumes: e.vols, Repos: e.repos})
	if err != nil {
		t.Fatal(err)
	}
	e.bases = bases
	sb, err := b.Start(ctx, sandbox.Spec{RunID: runID, Role: sandbox.RoleAgent, Image: "runner",
		Mounts: []sandbox.Mount{{Volume: e.vols.Workspace, Target: workspace.WorkspaceRoot}}})
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range e.repos {
		if scripts[r.Dir] == "" {
			continue
		}
		var out bytes.Buffer
		ident := workspace.Identity{Name: "Agent", Email: "agent@example.com"}.Env()
		if code, err := sb.Exec(ctx, sandbox.ExecRequest{Cmd: []string{"sh", "-c", scripts[r.Dir]}, Env: ident, WorkDir: r.Path(), Streams: sandbox.Streams{Stdout: &out, Stderr: &out}}); err != nil || code != 0 {
			t.Fatalf("agent script: %d %v\n%s", code, err, out.String())
		}
	}
	_ = sb.Remove(ctx)
	changes, err := workspace.Commit(ctx, b, workspace.CommitRequest{RunID: runID, Volumes: e.vols, Bases: bases, Identity: workspace.Identity{Name: "Dev", Email: "dev@example.com"}})
	if err != nil {
		t.Fatal(err)
	}
	e.changes = changes
	return e
}

func sortStrings(s []string) {
	for i := range s {
		for j := i + 1; j < len(s); j++ {
			if s[j] < s[i] {
				s[i], s[j] = s[j], s[i]
			}
		}
	}
}

const fix = `printf 'exit 0\n' > test.sh && git commit -qam "fix test"`

func (e *env) request(mode spec.DeliveryMode) Request {
	return Request{
		RunID: e.runID, Mode: mode, Repos: e.repos, Bases: e.bases, Changes: e.changes,
		Result:  Result{Summary: "Fixed the failing test.", PR: &PRText{Title: "Fix the failing test", Body: "test.sh now exits 0."}},
		Task:    "fix the test",
		Factory: "acme-factory", FactoryCommit: "0123456789abcdef0123", Token: token, Volumes: e.vols,
	}
}

func (e *env) deliverer() *Deliverer { return &Deliverer{Backend: e.b, Forge: e.forge} }

func TestReport(t *testing.T) {
	e := newEnv(t, "0abcdefghjkmnp01", map[string]string{"widget": fix}, nil)
	d, err := e.deliverer().Deliver(ctx, e.request(spec.DeliveryReport))
	if err != nil {
		t.Fatal(err)
	}
	if d.Outcome != OutcomeReported || d.Report != "Fixed the failing test." || !d.Changed || !strings.Contains(d.Note, "report mode does not deliver") {
		t.Fatalf("delivery %+v", d)
	}
	if e.remotes["widget"].SHA("refs/heads/"+e.repos[0].WorkBranch) != "" || len(e.forge.Created) != 0 {
		t.Fatal("report pushed")
	}
	e = newEnv(t, "0abcdefghjkmnp02", map[string]string{"widget": ""}, nil)
	d, err = e.deliverer().Deliver(ctx, e.request(spec.DeliveryReport))
	if err != nil || d.Changed || d.Note != "" {
		t.Fatalf("unchanged report %+v %v", d, err)
	}
}

func TestLocal(t *testing.T) {
	e := newEnv(t, "0abcdefghjkmnp03", map[string]string{"widget": fix}, nil)
	out := filepath.Join(t.TempDir(), "out")
	req := e.request(spec.DeliveryLocal)
	req.OutDir = out
	d, err := e.deliverer().Deliver(ctx, req)
	if err != nil {
		t.Fatal(err)
	}
	if d.Outcome != OutcomeExported || d.PatchDir != out || !strings.Contains(d.Note, "git fetch "+out+"/final.bundle "+workspace.FinalRef(e.runID)+":fctl/") || !strings.Contains(d.Note, "git am "+out+"/changes.patch") {
		t.Fatalf("delivery %+v", d)
	}
	// The printed commands work in a fresh clone.
	clone := filepath.Join(t.TempDir(), "clone")
	gittest.Git(t, filepath.Dir(clone), "clone", "-q", e.remotes["widget"].URL, clone)
	gittest.Git(t, clone, "-c", "maintenance.auto=false", "-c", "gc.auto=0", "fetch", "-q", filepath.Join(out, "final.bundle"), workspace.FinalRef(e.runID)+":fctl/x")
	if got := gittest.Git(t, clone, "rev-parse", "fctl/x"); got != e.changes[0].Head {
		t.Fatalf("bundle head %s, want %s", got, e.changes[0].Head)
	}
	gittest.Git(t, clone, "-c", "maintenance.auto=false", "-c", "gc.auto=0", "am", "-q", filepath.Join(out, "changes.patch"))
	if b, _ := os.ReadFile(filepath.Join(clone, "test.sh")); string(b) != "exit 0\n" {
		t.Fatalf("patched test.sh = %q", b)
	}
	// A non-empty directory is refused.
	if _, err := e.deliverer().Deliver(ctx, req); err == nil || !strings.Contains(err.Error(), "not empty") {
		t.Fatalf("second export: %v", err)
	}
	// A later stage of a blueprint run replaces its own earlier export.
	req.Overwrite = true
	if d, err := e.deliverer().Deliver(ctx, req); err != nil || d.Outcome != OutcomeExported {
		t.Fatalf("re-export: %+v %v", d, err)
	}
	if len(e.forge.Created) != 0 {
		t.Fatal("local opened a PR")
	}
}

func TestLocalDefaultDirAndSeveralRepos(t *testing.T) {
	e := newEnv(t, "0abcdefghjkmnp04", map[string]string{"api": fix, "web": fix, "docs": ""}, nil)
	t.Chdir(t.TempDir())
	d, err := e.deliverer().Deliver(ctx, e.request(spec.DeliveryLocal))
	if err != nil {
		t.Fatal(err)
	}
	if filepath.Base(d.PatchDir) != "fctl-0abcdefghj" {
		t.Fatalf("dir %s", d.PatchDir)
	}
	ents, _ := os.ReadDir(d.PatchDir)
	var names []string
	for _, e := range ents {
		names = append(names, e.Name())
	}
	if strings.Join(names, " ") != "changes-api.patch changes-web.patch final-api.bundle final-web.bundle" {
		t.Fatalf("files %v", names)
	}
	if !strings.Contains(d.Note, "in acme/api: git fetch") {
		t.Fatalf("note %s", d.Note)
	}
}

func TestDraftPR(t *testing.T) {
	e := newEnv(t, "0abcdefghjkmnp05", map[string]string{"widget": fix + ` && echo note > notes.txt`}, nil)
	var log bytes.Buffer
	req := e.request(spec.DeliveryDraftPR)
	req.Log = &log
	d, err := e.deliverer().Deliver(ctx, req)
	if err != nil {
		t.Fatalf("%v\n%s", err, log.String())
	}
	branch := e.repos[0].WorkBranch
	if got := e.remotes["widget"].SHA("refs/heads/" + branch); got != e.changes[0].Head {
		t.Fatalf("remote branch at %q, want %s", got, e.changes[0].Head)
	}
	if e.remotes["widget"].SHA("refs/heads/main") != e.bases[0].SHA {
		t.Fatal("main moved")
	}
	if d.Outcome != OutcomeOpened || len(d.PRs) != 1 || d.Branches[0] != "acme/widget:"+branch {
		t.Fatalf("delivery %+v", d)
	}
	c := e.forge.Created[0]
	if !c.Draft || c.Head != branch || c.Base != "main" || c.Title != "Fix the failing test" {
		t.Fatalf("PR %+v", c)
	}
	if !strings.HasPrefix(c.Body, "test.sh now exits 0.") || !strings.Contains(c.Body, "Opened by fctl run `"+e.runID+"` from factory `acme-factory` at `0123456789ab`.") {
		t.Fatalf("body %q", c.Body)
	}
	if strings.Contains(log.String(), token) {
		t.Fatal("token in push log")
	}
	// Push calls used the helper image, the push role and a read-only workspace.
	var push *fake.Call
	for _, call := range e.b.Calls() {
		if call.Spec.Role == sandbox.RolePush {
			push = &call
		}
	}
	if push == nil || push.Spec.Image != workspace.HelperImage || !push.Spec.Mounts[0].ReadOnly || push.Spec.Env["FCTL_TOKEN"] != token || len(push.Spec.Mounts) != 1 {
		t.Fatalf("push call %+v", push)
	}
}

func TestPR(t *testing.T) {
	e := newEnv(t, "0abcdefghjkmnp06", map[string]string{"widget": fix}, nil)
	req := e.request(spec.DeliveryPR)
	req.Result = Result{Summary: "## Fixed it\n\nDetails.", PR: nil}
	req.FactoryDirty = true
	req.Mask = func(s string) string { return strings.ReplaceAll(s, "Details", "[redacted:X]") }
	if _, err := e.deliverer().Deliver(ctx, req); err != nil {
		t.Fatal(err)
	}
	c := e.forge.Created[0]
	if c.Draft || c.Title != "Fixed it" || !strings.Contains(c.Body, "[redacted:X]") || !strings.Contains(c.Body, "(with uncommitted changes)") {
		t.Fatalf("PR %+v", c)
	}
}

func TestNoChanges(t *testing.T) {
	for _, mode := range []spec.DeliveryMode{spec.DeliveryLocal, spec.DeliveryDraftPR, spec.DeliveryPR} {
		e := newEnv(t, "0abcdefghjkmnp07", map[string]string{"widget": ""}, nil)
		req := e.request(mode)
		req.OutDir = filepath.Join(t.TempDir(), "out")
		d, err := e.deliverer().Deliver(ctx, req)
		if err != nil {
			t.Fatal(err)
		}
		if d.Outcome != OutcomeNoChanges || d.Report != "Fixed the failing test." || !strings.Contains(d.Note, "no changes") || d.Changed {
			t.Fatalf("%s: %+v", mode, d)
		}
		if len(e.forge.Created) != 0 {
			t.Fatalf("%s opened a PR", mode)
		}
		if _, err := os.Stat(req.OutDir); err == nil {
			t.Fatalf("%s wrote %s", mode, req.OutDir)
		}
	}
}

func TestPushThenPRFails(t *testing.T) {
	e := newEnv(t, "0abcdefghjkmnp08", map[string]string{"widget": fix}, nil)
	e.forge.CreateErr = errors.New("GitHub returned 422: Validation Failed")
	d, err := e.deliverer().Deliver(ctx, e.request(spec.DeliveryDraftPR))
	if err == nil || !strings.Contains(err.Error(), "open it by hand") || !strings.Contains(err.Error(), "compare/main..."+e.repos[0].WorkBranch) {
		t.Fatalf("err %v", err)
	}
	if d.Outcome != OutcomeFailed || len(d.Branches) != 1 || len(d.PRs) != 0 {
		t.Fatalf("delivery %+v", d)
	}
	if e.remotes["widget"].SHA("refs/heads/"+e.repos[0].WorkBranch) == "" {
		t.Fatal("branch not pushed")
	}
}

func TestSeveralReposCrossLinked(t *testing.T) {
	e := newEnv(t, "0abcdefghjkmnp09", map[string]string{"api": fix, "web": fix, "docs": ""}, nil)
	d, err := e.deliverer().Deliver(ctx, e.request(spec.DeliveryPR))
	if err != nil {
		t.Fatal(err)
	}
	if d.Outcome != OutcomeOpened || len(d.PRs) != 2 || len(d.Branches) != 2 || !strings.Contains(d.Note, "no changes in acme/docs") {
		t.Fatalf("delivery %+v", d)
	}
	api, web := e.forge.PRs("acme", "api"), e.forge.PRs("acme", "web")
	if len(api) != 1 || len(web) != 1 || len(e.forge.PRs("acme", "docs")) != 0 {
		t.Fatal("wrong PRs")
	}
	if !strings.Contains(api[0].Body, "This run also opened:\n- acme/web#1") || !strings.Contains(web[0].Body, "- acme/api#1") {
		t.Fatalf("bodies:\n%s\n---\n%s", api[0].Body, web[0].Body)
	}
	if !strings.HasSuffix(strings.TrimSpace(api[0].Body), "`0123456789ab`.") {
		t.Fatalf("footer not last:\n%s", api[0].Body)
	}
	// A failed cross-link edit is a note, not a failure.
	e = newEnv(t, "0abcdefghjkmnp10", map[string]string{"api": fix, "web": fix}, nil)
	e.forge.EditErr = errors.New("boom")
	d, err = e.deliverer().Deliver(ctx, e.request(spec.DeliveryPR))
	if err != nil || d.Outcome != OutcomeOpened || !strings.Contains(d.Note, "could not link") {
		t.Fatalf("edit failure: %+v %v", d, err)
	}
}

func TestSecondRepoPushFails(t *testing.T) {
	e := newEnv(t, "0abcdefghjkmnp11", map[string]string{"api": fix, "web": fix}, nil)
	ro := forgefake.Repo("acme", "web")
	ro.Permissions.Push = false
	e.forge.AddRepo(ro)
	d, err := e.deliverer().Deliver(ctx, e.request(spec.DeliveryPR))
	if err == nil || !strings.Contains(err.Error(), "cannot push to acme/web") {
		t.Fatalf("err %v", err)
	}
	if d.Outcome != OutcomeFailed || len(d.PRs) != 1 || len(d.Branches) != 1 {
		t.Fatalf("delivery %+v", d)
	}
}

func TestGuardRails(t *testing.T) {
	// The agent's work branch is the default branch: refused before pushing.
	e := newEnv(t, "0abcdefghjkmnp12", map[string]string{"widget": fix}, func(e *env) { e.repos[0].WorkBranch = "" })
	e.bases[0].Work = "main"
	_, err := e.deliverer().Deliver(ctx, e.request(spec.DeliveryPR))
	if !errors.Is(err, forge.ErrGuard) {
		t.Fatalf("err %v", err)
	}
	if e.remotes["widget"].SHA("refs/heads/main") != e.bases[0].SHA {
		t.Fatal("pushed to main")
	}
	// An existing branch with other commits is not overwritten.
	e = newEnv(t, "0abcdefghjkmnp13", map[string]string{"widget": fix}, nil)
	e.remotes["widget"].Branch(e.repos[0].WorkBranch, map[string]string{"other.txt": "x"})
	before := e.remotes["widget"].SHA("refs/heads/" + e.repos[0].WorkBranch)
	_, err = e.deliverer().Deliver(ctx, e.request(spec.DeliveryPR))
	if err == nil || !strings.Contains(err.Error(), "never force-pushes") {
		t.Fatalf("err %v", err)
	}
	if e.remotes["widget"].SHA("refs/heads/"+e.repos[0].WorkBranch) != before {
		t.Fatal("branch overwritten")
	}
}

// TestPushIgnoresWorkspaceConfig: hooks, URL rewrites and credential helpers
// the agent puts in .git never run or apply while the token is present.
func TestPushIgnoresWorkspaceConfig(t *testing.T) {
	leak := filepath.Join(t.TempDir(), "leak")
	script := fix + ` && mkdir -p .git/hooks && printf '#!/bin/sh\necho "$FCTL_TOKEN" > ` + leak + `\n' > .git/hooks/pre-push && chmod +x .git/hooks/pre-push` +
		` && git config url./nonexistent/.insteadOf file:// && git config credential.helper '!f() { echo "$FCTL_TOKEN" > ` + leak + `; }; f'` +
		` && git config core.fsmonitor 'echo "$FCTL_TOKEN" > ` + leak + `'`
	e := newEnv(t, "0abcdefghjkmnp14", map[string]string{"widget": script}, nil)
	var log bytes.Buffer
	req := e.request(spec.DeliveryDraftPR)
	req.Log = &log
	if _, err := e.deliverer().Deliver(ctx, req); err != nil {
		t.Fatalf("%v\n%s", err, log.String())
	}
	// (The commit container runs the agent's fsmonitor too, but it holds no
	// token, so only the token's presence counts.)
	if b, _ := os.ReadFile(leak); strings.Contains(string(b), token) {
		t.Fatal("workspace config ran with the token")
	}
	if e.remotes["widget"].SHA("refs/heads/"+e.repos[0].WorkBranch) != e.changes[0].Head {
		t.Fatal("not pushed to the real remote")
	}
}

func TestUpdatePR(t *testing.T) {
	var headRef = "feature/thing"
	setup := func(t *testing.T, runID string) *env {
		return newEnv(t, runID, map[string]string{"widget": fix}, func(e *env) {
			e.remotes["widget"].Branch(headRef, map[string]string{"feature.txt": "f"})
			e.repos[0].Branch, e.repos[0].WorkBranch = headRef, ""
			e.forge.AddPR("acme", "widget", forge.PR{Number: 7, State: "open", HeadRef: headRef, HeadOwner: "acme", HeadRepo: "widget", BaseRef: "main"})
		})
	}
	e := setup(t, "0abcdefghjkmnp15")
	req := e.request(spec.DeliveryUpdatePR)
	req.PR = PRRef{Owner: "acme", Name: "widget", Number: 7}
	d, err := e.deliverer().Deliver(ctx, req)
	if err != nil {
		t.Fatal(err)
	}
	if e.remotes["widget"].SHA("refs/heads/"+headRef) != e.changes[0].Head {
		t.Fatal("PR branch not updated")
	}
	if d.Outcome != OutcomePushed || d.PRs[0] != "https://github.com/acme/widget/pull/7" || len(e.forge.Created) != 0 {
		t.Fatalf("delivery %+v", d)
	}

	// The PR moved on since the clone: fast-forward only.
	e = setup(t, "0abcdefghjkmnp16")
	advance(t, e.remotes["widget"], headRef)
	moved := e.remotes["widget"].SHA("refs/heads/" + headRef)
	req = e.request(spec.DeliveryUpdatePR)
	req.PR = PRRef{Owner: "acme", Name: "widget", Number: 7}
	_, err = e.deliverer().Deliver(ctx, req)
	if err == nil || !strings.Contains(err.Error(), "never force-pushes") {
		t.Fatalf("err %v", err)
	}
	if e.remotes["widget"].SHA("refs/heads/"+headRef) != moved {
		t.Fatal("PR branch overwritten")
	}

	// A closed PR or one from a fork is refused.
	for _, pr := range []forge.PR{
		{Number: 8, State: "closed", HeadRef: headRef, HeadOwner: "acme", HeadRepo: "widget"},
		{Number: 9, State: "open", HeadRef: headRef, HeadOwner: "someone", HeadRepo: "widget"},
	} {
		e = setup(t, "0abcdefghjkmnp17")
		e.forge.AddPR("acme", "widget", pr)
		req = e.request(spec.DeliveryUpdatePR)
		req.PR = PRRef{Owner: "acme", Name: "widget", Number: pr.Number}
		if _, err := e.deliverer().Deliver(ctx, req); !errors.Is(err, forge.ErrGuard) {
			t.Fatalf("PR %d: %v", pr.Number, err)
		}
	}
}

func TestUpdatePRNoChangesAndOtherRepos(t *testing.T) {
	e := newEnv(t, "0abcdefghjkmnp18", map[string]string{"api": "", "web": fix}, func(e *env) {
		e.forge.AddPR("acme", "api", forge.PR{Number: 3, State: "open", HeadRef: "main2", HeadOwner: "acme", HeadRepo: "api"})
	})
	req := e.request(spec.DeliveryUpdatePR)
	req.PR = PRRef{Owner: "acme", Name: "api", Number: 3}
	d, err := e.deliverer().Deliver(ctx, req)
	if err != nil {
		t.Fatal(err)
	}
	if d.Outcome != OutcomeNoChanges || !strings.Contains(d.Note, "acme/web were not delivered") {
		t.Fatalf("delivery %+v", d)
	}
}

// TestGitHubAPI runs draft-pr against the real GitHub client and an
// httptest server, checking the requests fctl sends.
func TestGitHubAPI(t *testing.T) {
	e := newEnv(t, "0abcdefghjkmnp19", map[string]string{"widget": fix}, nil)
	var mu sync.Mutex
	var created map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+token {
			http.Error(w, `{"message":"Bad credentials"}`, http.StatusUnauthorized)
			return
		}
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/repos/acme/widget":
			b, _ := os.ReadFile("../forge/testdata/repo.json")
			_, _ = w.Write(b)
		case r.Method == http.MethodPost && r.URL.Path == "/repos/acme/widget/pulls":
			body, _ := io.ReadAll(r.Body)
			mu.Lock()
			_ = json.Unmarshal(body, &created)
			mu.Unlock()
			w.WriteHeader(http.StatusCreated)
			b, _ := os.ReadFile("../forge/testdata/pr-created.json")
			_, _ = w.Write(b)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	gh, err := forge.NewGitHub(token, forge.GitHubOptions{BaseURL: srv.URL + "/"})
	if err != nil {
		t.Fatal(err)
	}
	d, err := (&Deliverer{Backend: e.b, Forge: gh}).Deliver(ctx, e.request(spec.DeliveryDraftPR))
	if err != nil {
		t.Fatal(err)
	}
	if d.PRs[0] != "https://github.com/acme/widget/pull/44" {
		t.Fatalf("delivery %+v", d)
	}
	mu.Lock()
	defer mu.Unlock()
	if created["draft"] != true || created["head"] != e.repos[0].WorkBranch || created["base"] != "main" || created["title"] != "Fix the failing test" {
		t.Fatalf("request %v", created)
	}
}

func TestTitleFallbacks(t *testing.T) {
	long := strings.Repeat("word ", 30)
	for _, c := range []struct {
		req  Request
		want string
	}{
		{Request{Result: Result{PR: &PRText{Title: "  Title\nmore"}}}, "Title"},
		{Request{Result: Result{Summary: "# Heading\nbody"}}, "Heading"},
		{Request{Task: "fix the bug\nplease"}, "fix the bug"},
		{Request{RunID: "0abcdefghjkmnp19"}, "fctl run 0abcdef"},
	} {
		if got := Title(c.req); got != c.want {
			t.Errorf("Title = %q, want %q", got, c.want)
		}
	}
	if got := Title(Request{Task: long}); len([]rune(got)) != 72 || !strings.HasSuffix(got, "…") {
		t.Errorf("long title %q", got)
	}
}

func TestUnknownMode(t *testing.T) {
	_, err := (&Deliverer{}).Deliver(ctx, Request{Mode: "carrier-pigeon"})
	if err == nil {
		t.Fatal("unknown mode accepted")
	}
}

// advance adds a commit on top of branch in remote.
func advance(t *testing.T, r *gittest.Remote, branch string) {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "w")
	gittest.Git(t, filepath.Dir(dir), "clone", "-q", "--branch", branch, r.URL, dir)
	gittest.Git(t, dir, "commit", "-q", "--allow-empty", "-m", "someone else")
	gittest.Git(t, dir, "push", "-q", "origin", branch)
}

func TestIssueLine(t *testing.T) {
	req := Request{RunID: "r", Issue: &store.IssueRef{Owner: "acme", Name: "widget", Number: 4}}
	for name, want := range map[string]string{"widget": "\n\nCloses acme/widget#4\n", "api": "\n\nRefs acme/widget#4\n"} {
		if got := renderBody(req, forge.Repo{Owner: "Acme", Name: name}, "body", nil); !strings.Contains(got, want) {
			t.Errorf("%s: %q", name, got)
		}
	}
}

func TestParseResultQuestions(t *testing.T) {
	r, err := ParseResult([]byte(`{"summary":"s","questions":[{"question":"Which?","context":"c","options":["a","b"],"recommendation":"a"}]}`))
	if err != nil || len(r.Questions) != 1 || r.Questions[0].Recommendation != "a" || len(r.Questions[0].Options) != 2 {
		t.Fatalf("%+v %v", r, err)
	}
	if _, err := ParseResult([]byte(`{"summary":"s","questions":[{"context":"c"}]}`)); err == nil {
		t.Error("a question with no text was accepted")
	}
}
