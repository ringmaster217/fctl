//go:build e2e

package e2e

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

const backlogDir = "../../testdata/e2e/backlog"

type ghIssue struct {
	Number int    `json:"number"`
	State  string `json:"state"`
	Labels []struct {
		Name string `json:"name"`
	} `json:"labels"`
}

func (g *githubClient) createIssue(t *testing.T, owner, name, title, body string, labels ...string) ghIssue {
	t.Helper()
	var i ghIssue
	g.do(t, "POST", fmt.Sprintf("/repos/%s/%s/issues", owner, name),
		map[string]any{"title": title, "body": body, "labels": labels}, &i)
	return i
}

func (g *githubClient) issueLabels(t *testing.T, owner, name string, n int) []string {
	t.Helper()
	var i ghIssue
	g.do(t, "GET", fmt.Sprintf("/repos/%s/%s/issues/%d", owner, name, n), nil, &i)
	var out []string
	for _, l := range i.Labels {
		out = append(out, l.Name)
	}
	slices.Sort(out)
	return out
}

func (g *githubClient) comment(t *testing.T, owner, name string, n int, body string) {
	t.Helper()
	var out struct{}
	g.do(t, "POST", fmt.Sprintf("/repos/%s/%s/issues/%d/comments", owner, name, n), map[string]string{"body": body}, &out)
}

func (g *githubClient) comments(t *testing.T, owner, name string, n int) []string {
	t.Helper()
	var cs []struct {
		Body string `json:"body"`
	}
	g.do(t, "GET", fmt.Sprintf("/repos/%s/%s/issues/%d/comments?per_page=100", owner, name, n), nil, &cs)
	var out []string
	for _, c := range cs {
		out = append(out, c.Body)
	}
	return out
}

func (g *githubClient) pullBody(t *testing.T, owner, name string, n int) string {
	t.Helper()
	var p struct {
		Body string `json:"body"`
	}
	g.do(t, "GET", fmt.Sprintf("/repos/%s/%s/pulls/%d", owner, name, n), nil, &p)
	return p.Body
}

// closeIssue closes an issue: the REST API cannot delete one.
func (g *githubClient) closeIssue(t *testing.T, owner, name string, n int) {
	t.Helper()
	if st := g.do(t, "PATCH", fmt.Sprintf("/repos/%s/%s/issues/%d", owner, name, n), map[string]string{"state": "closed"}, nil); st >= 300 {
		t.Errorf("closing issue %s/%s#%d: HTTP %d", owner, name, n, st)
	}
}

func (g *githubClient) deleteLabel(t *testing.T, owner, name, label string) {
	t.Helper()
	path := fmt.Sprintf("/repos/%s/%s/labels/%s", owner, name, url.PathEscape(label))
	if st := g.do(t, "DELETE", path, nil, nil); st >= 300 && st != 404 {
		t.Errorf("deleting label %s of %s/%s: HTTP %d", label, owner, name, st)
	}
}

// backlogRun runs fctl backlog run and returns the summary of the run it
// started or resumed, or false when it had nothing to run.
func (e *env) backlogRun(t *testing.T) (summary, bool) {
	t.Helper()
	start := time.Now()
	stdout, stderr, code := e.fctlSplit(t, "", "--output", "json", "backlog", "run", "--limit", "1")
	var s summary
	for line := range strings.SplitSeq(stdout, "\n") {
		var l summary
		if json.Unmarshal([]byte(line), &l) == nil && l.Type == "run.summary" {
			s = l
		}
	}
	if s.Run.ID != "" && !slices.Contains(e.runs, s.Run.ID) {
		e.runs = append(e.runs, s.Run.ID)
	}
	t.Logf("backlog run (%v): exit %d, run %q %s", time.Since(start).Round(time.Second), code, s.Run.ID, s.Run.Status)
	if code != 0 {
		t.Fatalf("backlog run: exit %d: %s %s %s\nstderr:\n%s\nlogs:\n%s", code, s.Run.Reason, s.Run.Error, s.Error, stderr, e.logs(t, s.Run.ID))
	}
	if s.Type == "" && !strings.Contains(stderr, "nothing to run") {
		t.Fatalf("backlog run started nothing and did not say so:\n%s\n%s", tail(stdout, 40), stderr)
	}
	return s, s.Type != ""
}

// setBacklogLabel gives the copied factory its own backlog label.
func setBacklogLabel(t *testing.T, dir, label string) {
	t.Helper()
	p := filepath.Join(dir, "factory.yaml")
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	old := []byte("    label: " + backlogLabel + "\n")
	if bytes.Count(b, old) != 1 {
		t.Fatalf("%s does not set the label %s once", p, backlogLabel)
	}
	if err := os.WriteFile(p, bytes.Replace(b, old, []byte("    label: "+label+"\n"), 1), 0o644); err != nil {
		t.Fatal(err)
	}
}

// TestBacklogEndToEnd works a real GitHub issue: fctl backlog run claims it,
// opens a draft pull request that closes it and posts the gate's question;
// a discussion comment does not answer it; a /fctl comment does, and the next
// backlog run finishes the run and marks the issue done. The issue is closed
// (GitHub cannot delete it) and the rest is removed.
func TestBacklogEndToEnd(t *testing.T) {
	// The factory's runner and repository are fctl init's, so setupWith
	// rewrites them for FCTL_E2E_REPO.
	e := setupWith(t, backlogDir)
	gh := &githubClient{token: e.github}
	owner, name, _ := strings.Cut(e.repo, "/")

	rnd := make([]byte, 4)
	_, _ = rand.Read(rnd)
	label := backlogLabel + "-" + hex.EncodeToString(rnd)
	setBacklogLabel(t, e.factory, label)
	status := func(s string) []string { return []string{label, label + ":" + s} }
	t.Logf("target %s, label %s, state %s", e.repo, label, e.state)

	e.login(t)

	t.Cleanup(func() {
		for _, id := range e.runs {
			removeRunResources(t, id)
		}
		for _, l := range []string{label, label + ":running", label + ":waiting", label + ":done", label + ":failed"} {
			gh.deleteLabel(t, owner, name, l)
		}
	})
	issue := gh.createIssue(t, owner, name, "Fix the failing test",
		"`npm test` fails. Fix the bug in the source so that every test passes.", label)
	t.Cleanup(func() { gh.closeIssue(t, owner, name, issue.Number) })
	ref := fmt.Sprintf("%s#%d", e.repo, issue.Number)

	// GitHub's issue list can lag behind a new issue.
	for deadline := time.Now().Add(time.Minute); ; time.Sleep(3 * time.Second) {
		out, code := e.fctl(t, "", "backlog", "list")
		if code != 0 {
			t.Fatalf("backlog list: exit %d\n%s", code, out)
		}
		if strings.Contains(strings.ToLower(out), strings.ToLower(ref)) && strings.Contains(out, "ready") {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("backlog list does not show %s as ready:\n%s", ref, out)
		}
	}

	// 1. The run stops at the gate with the work already delivered.
	first, ran := e.backlogRun(t)
	if !ran {
		t.Fatal("the backlog run had nothing to run")
	}
	for _, b := range first.Run.Delivery.Branches {
		if _, branch, ok := strings.Cut(b, ":"); ok {
			t.Cleanup(func() { gh.deleteBranch(t, owner, name, branch) })
		}
	}
	for _, u := range first.Run.Delivery.PRs {
		number := prNumber(t, u)
		t.Cleanup(func() { gh.closePR(t, owner, name, number) })
	}
	if first.Run.Status != "awaiting_gate" || first.Run.Gate != "signoff" || len(first.Run.Delivery.PRs) != 1 {
		t.Fatalf("run %+v\nlogs:\n%s", first.Run, e.logs(t, first.Run.ID))
	}
	prURL := first.Run.Delivery.PRs[0]
	pr := gh.pull(t, owner, name, prNumber(t, prURL))
	if !pr.Draft || pr.State != "open" {
		t.Fatalf("pull request %s: draft %v, state %s", prURL, pr.Draft, pr.State)
	}
	if body := gh.pullBody(t, owner, name, pr.Number); !strings.Contains(strings.ToLower(body), "closes "+strings.ToLower(ref)) {
		t.Errorf("the pull request does not close %s:\n%s", ref, body)
	}
	if got := gh.issueLabels(t, owner, name, issue.Number); !slices.Equal(got, status("waiting")) {
		t.Fatalf("labels %v, want %v", got, status("waiting"))
	}
	if cs := strings.Join(gh.comments(t, owner, name, issue.Number), "\n"); !strings.Contains(cs, "gate=signoff") || !strings.Contains(cs, "stage `implement` · worker `foreman` (`") || !strings.Contains(cs, prURL) {
		t.Errorf("no gate question linking %s:\n%s", prURL, cs)
	}
	if out, code := e.fctl(t, "", "run", "--issue", ref); code != 1 || !strings.Contains(out, "is waiting") {
		t.Errorf("run --issue on a waiting issue: exit %d\n%s", code, out)
	}

	// 2. Discussion is not an answer.
	gh.comment(t, owner, name, issue.Number, "Looks reasonable to me.")
	if s, ran := e.backlogRun(t); ran {
		t.Fatalf("a comment without /fctl resumed run %s", s.Run.ID)
	}

	// 3. A /fctl reply finishes the run.
	gh.comment(t, owner, name, issue.Number, "/fctl approved")
	second, ran := e.backlogRun(t)
	if !ran || second.Run.ID != first.Run.ID || second.Run.Status != "succeeded" {
		t.Fatalf("after the reply: ran %v, run %+v", ran, second.Run)
	}
	if got := gh.issueLabels(t, owner, name, issue.Number); !slices.Equal(got, status("done")) {
		t.Errorf("labels %v, want %v", got, status("done"))
	}
	posted := gh.comments(t, owner, name, issue.Number)
	if last := posted[len(posted)-1]; !strings.Contains(last, "succeeded") || !strings.Contains(last, prURL) {
		t.Errorf("the last comment does not report the run:\n%s", last)
	}
	gh.waitForChecks(t, owner, name, gh.pull(t, owner, name, pr.Number).Head.SHA, ciTimeout())

	// 4. No token or secret on the issue or in the state directory, and
	// nothing left behind.
	needles := e.needles()
	for label, n := range needles {
		if strings.Contains(strings.Join(posted, "\n"), string(n)) {
			t.Errorf("%s found in an issue comment", label)
		}
	}
	t.Logf("scanned %d files", e.scanState(t, needles))
	e.checkLeftovers(t, "")
}
