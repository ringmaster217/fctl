//go:build e2e

package e2e

import (
	"strings"
	"testing"

	"github.com/ringmaster217/fctl/pkg/workspace"
)

const (
	copilotDir = "../../testdata/e2e/copilot"
	mixedDir   = "../../testdata/e2e/mixed"
)

// draftPR runs task in the factory's default mode and checks that it opens a
// draft pull request whose CI passes, that no token reaches the state
// directory or a sandbox volume, and that only the kept sandbox is left. It
// removes everything it created.
func draftPR(t *testing.T, e *env, task string) summary {
	t.Helper()
	gh := &githubClient{token: e.github}
	owner, name, _ := strings.Cut(e.repo, "/")
	e.login(t)

	s := e.run(t, task, "--keep-sandbox")
	t.Cleanup(func() { removeRunResources(t, s.Run.ID) })
	for _, b := range s.Run.Delivery.Branches {
		if _, branch, ok := strings.Cut(b, ":"); ok {
			t.Cleanup(func() { gh.deleteBranch(t, owner, name, branch) })
		}
	}
	for _, url := range s.Run.Delivery.PRs {
		number := prNumber(t, url)
		t.Cleanup(func() { gh.closePR(t, owner, name, number) })
	}
	// A blueprint's last delivery is "pushed" when a later stage added commits
	// to the pull request an earlier stage opened.
	outcome := s.Run.Delivery.Outcome
	if (outcome != "opened" && outcome != "pushed") || len(s.Run.Delivery.PRs) != 1 {
		t.Fatalf("delivery %+v", s.Run.Delivery)
	}
	url := s.Run.Delivery.PRs[0]
	number := prNumber(t, url)
	pr := gh.pull(t, owner, name, number)
	if !pr.Draft || pr.State != "open" || pr.Base.Ref != gh.defaultBranch(t, owner, name) {
		t.Fatalf("pull request %s: draft %v, state %s, base %s", url, pr.Draft, pr.State, pr.Base.Ref)
	}
	gh.waitForChecks(t, owner, name, pr.Head.SHA, ciTimeout())

	needles := e.needles()
	scanned := e.scanState(t, needles)
	for _, vol := range workspace.VolumesFor(s.Run.ID).All() {
		scanned += scanVolume(t, vol, needles)
	}
	t.Logf("pull request %s is a draft and its checks passed; scanned %d files", url, scanned)
	e.checkLeftovers(t, s.Run.ID)
	return s
}

// TestCopilotEndToEnd: with only a Copilot seat, fctl init's factory, its
// harness switched to Copilot CLI, turns a task into a draft pull request.
// It needs no Claude Code token.
func TestCopilotEndToEnd(t *testing.T) {
	e := newEnv(t)
	e.copilot = copilotToken()
	if e.copilot == "" || e.github == "" {
		t.Fatal("the Copilot pass needs a fine-grained token with the Copilot Requests permission (FCTL_E2E_COPILOT_TOKEN " +
			"or COPILOT_GITHUB_TOKEN) and a GitHub token for the target repository; see testdata/e2e/README.md")
	}
	e.build(t)
	e.factory = e.copyFactory(t, copilotDir)
	draftPR(t, e, "Fix the failing test")
}

// TestMixedHarnessEndToEnd: a blueprint with a Copilot CLI builder and a
// Claude Code reviewer.
func TestMixedHarnessEndToEnd(t *testing.T) {
	e := newEnv(t)
	e.claude, e.copilot = claudeToken(), copilotToken()
	if e.claude == "" || e.copilot == "" || e.github == "" {
		t.Fatal("the two-harness pass needs a Claude Code setup-token, a Copilot token and a GitHub token; see testdata/e2e/README.md")
	}
	e.build(t)
	e.factory = e.copyFactory(t, mixedDir)
	s := draftPR(t, e, "Fix the failing test")

	show, code := e.fctl(t, "", "runs", "show", s.Run.ID)
	if code != 0 {
		t.Fatalf("runs show: exit %d\n%s", code, show)
	}
	for _, want := range []string{"implement", "builder", "review", "foreman"} {
		if !strings.Contains(show, want) {
			t.Errorf("runs show does not mention %s:\n%s", want, show)
		}
	}
}
