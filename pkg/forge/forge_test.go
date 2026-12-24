package forge

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/ringmaster217/fctl/pkg/fault"
)

type route struct {
	status int
	file   string
}

// server serves recorded responses by "METHOD /path" and records request bodies.
func server(t *testing.T, routes map[string]route) (*GitHub, *[]string) {
	t.Helper()
	var bodies []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if got := r.Header.Get("Authorization"); got != "Bearer tok" {
			t.Errorf("Authorization header %q", got)
		}
		b, _ := io.ReadAll(r.Body)
		bodies = append(bodies, r.Method+" "+r.URL.Path+" "+string(b))
		rt, ok := routes[r.Method+" "+r.URL.Path]
		if !ok {
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
			w.WriteHeader(500)
			return
		}
		data, err := os.ReadFile("testdata/" + rt.file)
		if err != nil {
			t.Fatal(err)
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(rt.status)
		_, _ = w.Write(data)
	}))
	t.Cleanup(srv.Close)
	g, err := NewGitHub("tok", GitHubOptions{BaseURL: srv.URL})
	if err != nil {
		t.Fatal(err)
	}
	return g, &bodies
}

func TestRepo(t *testing.T) {
	g, _ := server(t, map[string]route{"GET /repos/acme/widget": {200, "repo.json"}})
	r, err := g.Repo(context.Background(), "acme", "widget")
	if err != nil {
		t.Fatal(err)
	}
	want := Repo{Owner: "acme", Name: "widget", DefaultBranch: "main", Private: true, Visibility: "private",
		CloneURL: "https://github.com/acme/widget.git", Permissions: Permissions{Pull: true, Push: true}}
	if r != want {
		t.Errorf("got %+v", r)
	}
	if err := CheckAccess(r, true); err != nil {
		t.Error(err)
	}
}

func TestCheckAccess(t *testing.T) {
	g, _ := server(t, map[string]route{"GET /repos/acme/widget": {200, "repo-readonly.json"}})
	r, err := g.Repo(context.Background(), "acme", "widget")
	if err != nil {
		t.Fatal(err)
	}
	if err := CheckAccess(r, false); err != nil {
		t.Errorf("read: %v", err)
	}
	if err := CheckAccess(r, true); err == nil || !strings.Contains(err.Error(), "cannot push to acme/widget") {
		t.Errorf("push: %v", err)
	}
	if err := CheckAccess(Repo{Owner: "a", Name: "b"}, false); err == nil || !strings.Contains(err.Error(), "cannot read a/b") {
		t.Errorf("no read: %v", err)
	}
}

func TestBranchSHA(t *testing.T) {
	g, _ := server(t, map[string]route{"GET /repos/acme/widget/branches/main": {200, "branch.json"}})
	sha, err := g.BranchSHA(context.Background(), "acme", "widget", "main")
	if err != nil || sha != "7fd1a60b01f91b314f59955a4e4d4e80d8edf11d" {
		t.Errorf("%q %v", sha, err)
	}
}

func TestPullRequest(t *testing.T) {
	g, _ := server(t, map[string]route{"GET /repos/acme/widget/pulls/42": {200, "pr.json"}})
	pr, err := g.PullRequest(context.Background(), "acme", "widget", 42)
	if err != nil {
		t.Fatal(err)
	}
	if pr.Number != 42 || pr.HeadRef != "fctl/abc1234-fix" || pr.HeadOwner != "acme" || pr.HeadRepo != "widget" || pr.BaseRef != "main" || pr.State != "open" {
		t.Errorf("got %+v", pr)
	}
}

func TestCreatePullRequestAndEdit(t *testing.T) {
	g, bodies := server(t, map[string]route{
		"POST /repos/acme/widget/pulls":     {201, "pr-created.json"},
		"PATCH /repos/acme/widget/pulls/44": {200, "pr-created.json"},
	})
	pr, err := g.CreatePullRequest(context.Background(), NewPR{Owner: "acme", Name: "widget", Head: "fctl/abc1234-fix", Base: "main", Title: "Fix", Body: "B", Draft: true})
	if err != nil {
		t.Fatal(err)
	}
	if pr.Number != 44 || !pr.Draft || pr.URL != "https://github.com/acme/widget/pull/44" {
		t.Errorf("got %+v", pr)
	}
	_, req, _ := strings.Cut((*bodies)[0], "/pulls ")
	var sent map[string]any
	if err := json.Unmarshal([]byte(req), &sent); err != nil {
		t.Fatal(err)
	}
	if sent["head"] != "fctl/abc1234-fix" || sent["base"] != "main" || sent["draft"] != true || sent["title"] != "Fix" || sent["body"] != "B" {
		t.Errorf("request %v", sent)
	}
	if err := g.EditPullRequestBody(context.Background(), "acme", "widget", 44, "new body"); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains((*bodies)[1], `"body":"new body"`) {
		t.Errorf("edit request %s", (*bodies)[1])
	}
}

func TestOpenPullRequestFor(t *testing.T) {
	g, _ := server(t, map[string]route{"GET /repos/acme/widget/pulls": {200, "pr-list.json"}})
	pr, ok, err := g.OpenPullRequestFor(context.Background(), "acme", "widget", "fctl/abc1234-fix")
	if err != nil || !ok || pr.Number != 44 || pr.HeadRef != "fctl/abc1234-fix" {
		t.Fatalf("%+v %v %v", pr, ok, err)
	}
	g, _ = server(t, map[string]route{"GET /repos/acme/widget/pulls": {200, "pr-list-empty.json"}})
	if _, ok, err := g.OpenPullRequestFor(context.Background(), "acme", "widget", "x"); ok || err != nil {
		t.Fatalf("%v %v", ok, err)
	}
}

func TestCommentOnPullRequest(t *testing.T) {
	g, bodies := server(t, map[string]route{
		"POST /repos/acme/widget/issues/44/comments": {201, "comment-created.json"},
		"POST /repos/acme/widget/issues/45/comments": {403, "error-403.json"},
	})
	if err := g.CommentOnPullRequest(context.Background(), "acme", "widget", 44, "Stage `review` pushed."); err != nil {
		t.Fatal(err)
	}
	if !strings.HasSuffix((*bodies)[0], `{"body":"Stage `+"`review`"+` pushed."}`+"\n") {
		t.Errorf("request %s", (*bodies)[0])
	}
	err := g.CommentOnPullRequest(context.Background(), "acme", "widget", 45, "x")
	if err == nil || !strings.Contains(withHint(err), "Pull requests: write") {
		t.Fatalf("err = %v", err)
	}
}

func TestErrorMessages(t *testing.T) {
	for _, tc := range []struct {
		status int
		file   string
		want   []string
	}{
		{401, "error-401.json", []string{"rejected the token", "acme/widget", "fctl auth github"}},
		{403, "error-403.json", []string{"403", "acme/widget", "Pull requests: write"}},
		{404, "error-404.json", []string{"404", "acme/widget", "cannot see it"}},
		{422, "error-422.json", []string{"422", "already exists"}},
	} {
		g, _ := server(t, map[string]route{"POST /repos/acme/widget/pulls": {tc.status, tc.file}})
		_, err := g.CreatePullRequest(context.Background(), NewPR{Owner: "acme", Name: "widget", Head: "x", Base: "main"})
		if err == nil {
			t.Fatalf("%d: no error", tc.status)
		}
		for _, w := range tc.want {
			if !strings.Contains(withHint(err), w) {
				t.Errorf("%d: %q lacks %q", tc.status, err, w)
			}
		}
	}
	g, _ := server(t, map[string]route{"GET /repos/acme/widget": {404, "error-404.json"}})
	_, err := g.Repo(context.Background(), "acme", "widget")
	if f, ok := fault.Of(err); !ok || f.Code != fault.GitHubNotFound || !strings.Contains(f.Hint, "Contents: read") {
		t.Errorf("repo 404: %v", err)
	}
	codes := map[int]string{401: fault.GitHubTokenInvalid, 403: fault.GitHubForbidden, 404: fault.GitHubNotFound}
	for status, code := range codes {
		g, _ := server(t, map[string]route{"POST /repos/acme/widget/pulls": {status, fmt.Sprintf("error-%d.json", status)}})
		_, err := g.CreatePullRequest(context.Background(), NewPR{Owner: "acme", Name: "widget", Head: "x", Base: "main"})
		if f, ok := fault.Of(err); !ok || f.Code != code {
			t.Errorf("%d: %v, want code %s", status, err, code)
		}
	}
}

// withHint is an error's message and its hint, as the CLI shows them.
func withHint(err error) string {
	if f, ok := fault.Of(err); ok {
		return err.Error() + " " + f.Hint
	}
	return err.Error()
}

func TestGuardRails(t *testing.T) {
	repo := Repo{Owner: "acme", Name: "widget", DefaultBranch: "main"}
	for _, b := range []string{"main", "refs/heads/main", "", "+fctl/x", "refs/heads/x", "a..b", "x/", "-x", "has space", "x.lock"} {
		if err := CheckPushBranch(repo, b); !errors.Is(err, ErrGuard) {
			t.Errorf("branch %q accepted", b)
		}
	}
	if err := CheckPushBranch(Repo{Owner: "a", Name: "b"}, "fctl/x"); !errors.Is(err, ErrGuard) {
		t.Error("unknown default branch accepted")
	}
	if err := CheckPushBranch(repo, "fctl/abc1234-fix-the-test"); err != nil {
		t.Error(err)
	}
	rs, err := Refspec(repo, "refs/fctl/runs/abc/final", "fctl/abc")
	if err != nil || rs != "refs/fctl/runs/abc/final:refs/heads/fctl/abc" || strings.HasPrefix(rs, "+") {
		t.Errorf("refspec %q %v", rs, err)
	}
	for _, src := range []string{"+HEAD", "", "a:b"} {
		if _, err := Refspec(repo, src, "fctl/abc"); !errors.Is(err, ErrGuard) {
			t.Errorf("source %q accepted", src)
		}
	}
	if _, err := Refspec(repo, "HEAD", "main"); !errors.Is(err, ErrGuard) {
		t.Error("refspec to default branch accepted")
	}
}

func TestCheckUpdatePR(t *testing.T) {
	repo := Repo{Owner: "acme", Name: "widget", DefaultBranch: "main"}
	g, _ := server(t, map[string]route{
		"GET /repos/acme/widget/pulls/42": {200, "pr.json"},
		"GET /repos/acme/widget/pulls/43": {200, "pr-fork.json"},
	})
	ok, _ := g.PullRequest(context.Background(), "acme", "widget", 42)
	if err := CheckUpdatePR(repo, ok); err != nil {
		t.Errorf("same-repo PR refused: %v", err)
	}
	fork, _ := g.PullRequest(context.Background(), "acme", "widget", 43)
	if err := CheckUpdatePR(repo, fork); !errors.Is(err, ErrGuard) || !strings.Contains(err.Error(), "someone/widget") {
		t.Errorf("fork PR: %v", err)
	}
	closed := ok
	closed.State = "closed"
	if err := CheckUpdatePR(repo, closed); !errors.Is(err, ErrGuard) || !strings.Contains(err.Error(), "closed") {
		t.Errorf("closed PR: %v", err)
	}
	gone := ok
	gone.HeadOwner, gone.HeadRepo = "", ""
	if err := CheckUpdatePR(repo, gone); !errors.Is(err, ErrGuard) || !strings.Contains(err.Error(), "deleted") {
		t.Errorf("deleted head: %v", err)
	}
	onDefault := ok
	onDefault.HeadRef = "main"
	if err := CheckUpdatePR(repo, onDefault); !errors.Is(err, ErrGuard) {
		t.Error("PR whose head is the default branch accepted")
	}
}
