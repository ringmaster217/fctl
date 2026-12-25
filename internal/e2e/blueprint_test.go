//go:build e2e

package e2e

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os/exec"
	"slices"
	"strings"
	"testing"
	"time"
)

const (
	blueprintDir = "../../testdata/e2e/blueprint"
	xfctlDir     = "../../testdata/e2e/xfctl"
	// bpTimeout bounds a whole blueprint walk; resume continues with what
	// is left of it.
	bpTimeout = "75m"
)

// The task for the README blueprint. It asks for a spec and an exported API
// change, so triage should route to spec and schema_signoff should open,
// and it fixes the target's failing test so the pull request's CI passes.
const bpTask = "Add an exported function median(xs) to src/stats.js, with tests. " +
	"It changes the package's public API, so write a short spec for it first and have it signed off before you implement it. " +
	"Also fix the failing test, so that npm test passes."

// pathStage is one attempt in fctl runs show --output json's path.
type pathStage struct {
	Attempt int    `json:"attempt"`
	Stage   string `json:"stage"`
	Scope   string `json:"scope"`
	Kind    string `json:"kind"`
	Worker  string `json:"worker"`
	Visit   int    `json:"visit"`
	Job     bool   `json:"job"`
	Status  string `json:"status"`
	Reason  string `json:"reason"`
	Error   string `json:"error"`
	Summary string `json:"summary"`
	Changed bool   `json:"changed"`
	// Discarded is set when a read-only stage's changes were thrown away.
	Discarded bool `json:"discarded"`
	Session   *struct {
		Resumed string `json:"resumed"`
		Handoff string `json:"handoff"`
	} `json:"session"`
	Script *struct {
		ExitCode int  `json:"exitCode"`
		TimedOut bool `json:"timedOut"`
	} `json:"script"`
	Gates []struct {
		Name    string `json:"name"`
		Opens   *bool  `json:"opens"`
		Reason  string `json:"reason"`
		Answer  string `json:"answer"`
		Waiting bool   `json:"waiting"`
		Script  *struct {
			ExitCode int `json:"exitCode"`
		} `json:"script"`
	} `json:"gates"`
	Route *struct {
		Target   string `json:"target"`
		Reason   string `json:"reason"`
		ExitCode *int   `json:"exitCode"`
	} `json:"route"`
	Deliveries []struct {
		Mode    string   `json:"mode"`
		Outcome string   `json:"outcome"`
		PRs     []string `json:"prs"`
	} `json:"deliveries"`
}

// command runs fctl --output json with args and returns the summary line,
// the exit code and stderr. Unlike run, it does not fail on a non-zero exit.
func (e *env) command(t *testing.T, args ...string) (summary, int, string) {
	t.Helper()
	start := time.Now()
	stdout, stderr, code := e.fctlSplit(t, "", append([]string{"--output", "json"}, args...)...)
	lines := strings.Split(strings.TrimSpace(stdout), "\n")
	var s summary
	if err := json.Unmarshal([]byte(lines[len(lines)-1]), &s); err != nil || s.Type != "run.summary" {
		t.Fatalf("fctl %v: exit %d, no summary line (%v)\nstdout:\n%s\nstderr:\n%s", args, code, err, tail(stdout, 40), stderr)
	}
	if s.Run.ID != "" && !slices.Contains(e.runs, s.Run.ID) {
		e.runs = append(e.runs, s.Run.ID)
	}
	t.Logf("fctl %s run %s (%v): exit %d, %s", args[0]+" "+args[1], s.Run.ID, time.Since(start).Round(time.Second), code, s.Run.Status)
	return s, code, stderr
}

// path reads a blueprint run's path.
func (e *env) path(t *testing.T, id string) []pathStage {
	t.Helper()
	out, errs, code := e.fctlSplit(t, "", "--output", "json", "runs", "show", id)
	if code != 0 {
		t.Fatalf("runs show %s: exit %d\n%s", id, code, errs)
	}
	var v struct {
		Path *struct {
			Stages []pathStage `json:"stages"`
		} `json:"path"`
	}
	if err := json.Unmarshal([]byte(out), &v); err != nil {
		t.Fatalf("runs show %s: %v", id, err)
	}
	if v.Path == nil {
		t.Fatalf("runs show %s has no path", id)
	}
	return v.Path.Stages
}

// decisions prints the run's path as fctl runs show does: every route and
// gate with the router's reason, so a router that takes another path is
// easy to tell apart from an engine bug.
func (e *env) decisions(t *testing.T, id string) string {
	t.Helper()
	out, _ := e.fctl(t, "", "runs", "show", id)
	return out
}

// finished lists the finished attempts in scope, in order, as stage names.
func finished(path []pathStage, scope string) []string {
	var out []string
	for _, s := range path {
		if s.Scope == scope && s.Status == "finished" {
			out = append(out, s.Stage)
		}
	}
	return out
}

func attempts(path []pathStage, stage string) []pathStage {
	var out []pathStage
	for _, s := range path {
		if s.Stage == stage && s.Status == "finished" {
			out = append(out, s)
		}
	}
	return out
}

// tracker registers cleanups for every pull request and branch a run
// reports, once each, on the whole test.
type tracker struct {
	top         *testing.T
	gh          *githubClient
	owner, name string
	seen        map[string]bool
}

func (k *tracker) track(t *testing.T, s summary) {
	t.Helper()
	for _, b := range s.Run.Delivery.Branches {
		if _, branch, ok := strings.Cut(b, ":"); ok && !k.seen["branch "+branch] {
			k.seen["branch "+branch] = true
			k.top.Cleanup(func() { k.gh.deleteBranch(k.top, k.owner, k.name, branch) })
		}
	}
	for _, url := range s.Run.Delivery.PRs {
		if !k.seen[url] {
			k.seen[url] = true
			n := prNumber(t, url)
			k.top.Cleanup(func() { k.gh.closePR(k.top, k.owner, k.name, n) })
		}
	}
}

// resumeAndKill resumes run id with args and SIGKILLs fctl as soon as the
// JSON stream shows stage starting, the way a crash would stop it.
func (e *env) resumeAndKill(t *testing.T, id, stage string, args ...string) {
	t.Helper()
	cmd := exec.Command(e.bin, append([]string{"--state-dir", e.state, "--factory", e.factory, "--output", "json", "runs", "resume", id}, args...)...)
	cmd.Env = e.childEnv
	cmd.Stdin = strings.NewReader("")
	var errb bytes.Buffer
	cmd.Stderr = &errb
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	killed := false
	var last []string
	sc := bufio.NewScanner(stdout)
	sc.Buffer(make([]byte, 0, 1<<20), 16<<20)
	for sc.Scan() {
		line := sc.Text()
		last = append(last, line)
		if len(last) > 40 {
			last = last[1:]
		}
		var ev struct {
			Type string `json:"type"`
			Data struct {
				Stage string `json:"stage"`
			} `json:"data"`
		}
		if json.Unmarshal([]byte(line), &ev) == nil && ev.Type == "stage.started" && ev.Data.Stage == stage {
			if err := cmd.Process.Kill(); err != nil {
				t.Fatalf("killing fctl: %v", err)
			}
			killed = true
			break
		}
	}
	_, _ = io.Copy(io.Discard, stdout)
	_ = cmd.Wait()
	if !killed {
		t.Fatalf("fctl runs resume %s %v ended before stage %s started\nlast events:\n%s\nstderr:\n%s\npath:\n%s",
			id, args, stage, strings.Join(last, "\n"), errb.String(), e.decisions(t, id))
	}
	t.Logf("killed fctl when stage %s started", stage)
}

// TestBlueprintEndToEnd is M2's exit condition: the README blueprint pauses
// at its gate without a terminal, takes a revise and an approval through
// fctl runs resume, survives a SIGKILL mid-stage, and opens a draft pull
// request whose checks pass; the x-fctl factory runs a parallel scope and
// routes on a script gate's exit codes; and nothing is left behind.
func TestBlueprintEndToEnd(t *testing.T) {
	e := setupWith(t, blueprintDir)
	gh := &githubClient{token: e.github}
	owner, name, _ := strings.Cut(e.repo, "/")
	t.Logf("target %s, state %s", e.repo, e.state)
	e.login(t)
	k := &tracker{top: t, gh: gh, owner: owner, name: name, seen: map[string]bool{}}
	t.Cleanup(func() {
		for _, id := range e.runs {
			removeRunResources(t, id)
		}
	})

	// Each README step builds on the one before: once one fails, the rest
	// skip instead of failing again on the same run. The xfctl run goes on.
	var id string
	ok := true
	step := func(name string, f func(t *testing.T)) {
		t.Run(name, func(t *testing.T) {
			if !ok {
				t.Skip("an earlier README step failed")
			}
			defer func() { ok = !t.Failed() }() // also after t.Fatal
			f(t)
		})
	}

	// 1. No terminal: the run stops at schema_signoff and exits 3.
	step("pause", func(t *testing.T) {
		s, code, stderr := e.command(t, "run", "--timeout", bpTimeout, bpTask)
		id = s.Run.ID
		k.track(t, s)
		if code != 3 || s.Run.Status != "awaiting_gate" || s.Run.Gate != "schema_signoff" || s.Run.Stage != "spec" {
			t.Fatalf("exit %d, status %s, waiting at %q of %q (%s %s), want exit 3 at schema_signoff of spec\nstderr:\n%s\npath and decisions:\n%s",
				code, s.Run.Status, s.Run.Gate, s.Run.Stage, s.Run.Reason, s.Run.Error, tail(stderr, 20), e.decisions(t, id))
		}
	})

	// 2. A revise answer sends the run back to spec, which pauses again.
	step("revise", func(t *testing.T) {
		s, code, stderr := e.command(t, "runs", "resume", id, "--answer",
			"revise: say in the spec what median returns for an empty list")
		k.track(t, s)
		if code != 3 || s.Run.Status != "awaiting_gate" || s.Run.Gate != "schema_signoff" {
			t.Fatalf("exit %d, status %s, gate %q, want exit 3 at schema_signoff again\nstderr:\n%s\npath and decisions:\n%s",
				code, s.Run.Status, s.Run.Gate, tail(stderr, 20), e.decisions(t, id))
		}
		if got := len(attempts(e.path(t, id), "spec")); got != 2 {
			t.Fatalf("spec ran %d times, want 2 (the revise answer should route back to it)\n%s", got, e.decisions(t, id))
		}
	})

	// 3. Approve, kill fctl as implement starts, and resume after the crash.
	step("crash", func(t *testing.T) {
		e.resumeAndKill(t, id, "implement", "--answer", "approved")
		s, code, stderr := e.command(t, "runs", "resume", id)
		k.track(t, s)
		if code != 0 || s.Run.Status != "succeeded" {
			t.Fatalf("resume after the crash: exit %d, status %s (%s %s %s)\nstderr:\n%s\npath and decisions:\n%s",
				code, s.Run.Status, s.Run.Reason, s.Run.Error, s.Error, tail(stderr, 20), e.decisions(t, id))
		}
	})

	// 4. The path, the draft pull request and its checks, and the handoff
	// report linking it.
	step("path", func(t *testing.T) {
		path := e.path(t, id)
		want := []string{"triage", "spec", "spec", "implement", "handoff"}
		if got := finished(path, ""); !slices.Equal(got, want) {
			t.Fatalf("path %v, want %v\n%s", got, want, e.decisions(t, id))
		}
		for _, s := range path {
			if s.Status != "finished" {
				t.Logf("attempt %d (%s) is %s: %s", s.Attempt, s.Stage, s.Status, s.Reason)
			}
		}
	})
	step("pull-request", func(t *testing.T) {
		out, errs, code := e.fctlSplit(t, "", "--output", "json", "runs", "show", id)
		if code != 0 {
			t.Fatalf("runs show: exit %d\n%s", code, errs)
		}
		var v struct {
			Run struct {
				Delivery struct {
					PRs []string `json:"prs"`
				} `json:"delivery"`
			} `json:"run"`
		}
		if err := json.Unmarshal([]byte(out), &v); err != nil {
			t.Fatal(err)
		}
		if len(v.Run.Delivery.PRs) != 1 {
			t.Fatalf("pull requests %v, want one\n%s", v.Run.Delivery.PRs, e.decisions(t, id))
		}
		url := v.Run.Delivery.PRs[0]
		n := prNumber(t, url)
		pr := gh.pull(t, owner, name, n)
		if !pr.Draft || pr.State != "open" {
			t.Fatalf("pull request %s: draft %v, state %s", url, pr.Draft, pr.State)
		}
		gh.waitForChecks(t, owner, name, pr.Head.SHA, ciTimeout())
		handoff := attempts(e.path(t, id), "handoff")
		if len(handoff) != 1 {
			t.Fatalf("handoff ran %d times", len(handoff))
		}
		if h := handoff[0].Summary; !strings.Contains(h, url) && !strings.Contains(h, fmt.Sprintf("#%d", n)) {
			t.Errorf("the handoff report does not link %s:\n%s", url, h)
		}
		t.Logf("pull request %s is a draft, its checks passed and the handoff links it", url)
	})

	// 5. The x-fctl factory: a script gate that fails, a parallel scope with
	// one writer and one read-only reviewer, then the gate passes. assess
	// runs inline on the foreman twice, around the child runs, so its second
	// visit resumes the session and sees the fix.
	t.Run("xfctl", func(t *testing.T) {
		e.factory = e.copyFactory(t, xfctlDir)
		if out, code := e.fctl(t, "", "validate", "--strict"); code != 0 {
			t.Fatalf("validate: exit %d\n%s", code, out)
		}
		s, code, stderr := e.command(t, "run", "--timeout", bpTimeout, "Make the tests pass.")
		k.track(t, s)
		xid := s.Run.ID
		if code != 0 || s.Run.Status != "succeeded" {
			t.Fatalf("exit %d, status %s (%s %s %s)\nstderr:\n%s\npath and decisions:\n%s",
				code, s.Run.Status, s.Run.Reason, s.Run.Error, s.Error, tail(stderr, 20), e.decisions(t, xid))
		}
		path := e.path(t, xid)
		if got, want := finished(path, ""), []string{"assess", "work", "assess"}; !slices.Equal(got, want) {
			t.Fatalf("path %v, want %v\n%s", got, want, e.decisions(t, xid))
		}
		assess := attempts(path, "assess")
		codes := []int{}
		for _, a := range assess {
			for _, g := range a.Gates {
				if g.Name == "tests" && g.Script != nil {
					codes = append(codes, g.Script.ExitCode)
				}
			}
		}
		if len(codes) != 2 || codes[0] == 0 || codes[1] != 0 {
			t.Errorf("the tests gate exited %v, want a failure and then 0\n%s", codes, e.decisions(t, xid))
		}
		if r := assess[0].Route; r == nil || r.Target != "work" || r.ExitCode == nil {
			t.Errorf("the first assess routed %+v, want work on the exit code", r)
		}
		if r := assess[1].Route; r == nil || r.Target != "end" || r.ExitCode == nil || *r.ExitCode != 0 {
			t.Errorf("the second assess routed %+v, want end on exit code 0", r)
		}
		// The T47 check: the second inline visit resumed the foreman's
		// session and sees the child run's change.
		if a := assess[1]; a.Kind != "inline" || a.Session == nil || a.Session.Resumed == "" {
			t.Errorf("the second assess did not resume the foreman's session: kind %s, session %+v", a.Kind, a.Session)
		}
		if !strings.Contains(assess[0].Summary, "length - 1") {
			t.Logf("the first assess quoted %q; expected the buggy divisor", assess[0].Summary)
		}
		if strings.Contains(assess[1].Summary, "length - 1") || strings.TrimSpace(assess[1].Summary) == "" {
			t.Errorf("the second assess does not see the fix; it quoted %q", assess[1].Summary)
		}
		jobs := map[string]pathStage{}
		for _, s := range path {
			if s.Scope == "work" && s.Job {
				jobs[s.Stage] = s
			}
		}
		if f, r := jobs["fix"], jobs["review"]; f.Status != "finished" || r.Status != "finished" || !f.Changed || f.Discarded || (r.Changed && !r.Discarded) {
			t.Errorf("jobs: fix %s changed %v discarded %v; review %s changed %v discarded %v",
				f.Status, f.Changed, f.Discarded, r.Status, r.Changed, r.Discarded)
		}
		if len(s.Run.Delivery.PRs) != 1 {
			t.Fatalf("pull requests %v, want one", s.Run.Delivery.PRs)
		}
		pr := gh.pull(t, owner, name, prNumber(t, s.Run.Delivery.PRs[0]))
		if !pr.Draft || pr.State != "open" {
			t.Fatalf("pull request %s: draft %v, state %s", pr.HTMLURL, pr.Draft, pr.State)
		}
		gh.waitForChecks(t, owner, name, pr.Head.SHA, ciTimeout())
	})

	// 6. No token in the state directory, no containers or volumes left.
	// The pull requests are closed and their branches deleted by the
	// cleanups, whether or not the steps passed.
	t.Run("canary", func(t *testing.T) {
		t.Logf("scanned %d files", e.scanState(t, e.needles()))
	})
	t.Run("leftovers", func(t *testing.T) { e.checkLeftovers(t, "") })
}
