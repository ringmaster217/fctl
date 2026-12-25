//go:build e2e

package e2e

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"
)

const benchDir = "../../testdata/e2e/bench"

// benchTrial is one trial in fctl bench run --output json.
type benchTrial struct {
	Configuration string `json:"configuration"`
	Task          string `json:"task"`
	Trial         int    `json:"trial"`
	RunID         string `json:"runId"`
	Status        string `json:"status"`
	Error         string `json:"error"`
}

// trialRun is the part of fctl runs show --output json the bench test reads.
type trialRun struct {
	Run struct {
		ID     string `json:"id"`
		Status string `json:"status"`
		Bases  []struct {
			Repo     string `json:"repo"`
			SHA      string `json:"sha"`
			Unpinned bool   `json:"unpinned"`
		} `json:"bases"`
		Delivery struct {
			Outcome  string   `json:"outcome"`
			PRs      []string `json:"prs"`
			Branches []string `json:"branches"`
		} `json:"delivery"`
		Bench *struct {
			BenchID string `json:"benchId"`
		} `json:"bench"`
	} `json:"run"`
	Passes []struct {
		N       int    `json:"n"`
		Trigger string `json:"trigger"`
		Status  string `json:"status"`
		Error   string `json:"error"`
	} `json:"passes"`
	Scores []scoreOf `json:"scores"`
}

// benchReport is the part of fctl bench report --output json the test reads.
type benchReport struct {
	Configurations []struct {
		Configuration string   `json:"configuration"`
		Trials        int      `json:"trials"`
		Passed        int      `json:"passed"`
		Errored       int      `json:"errored"`
		PassRate      *float64 `json:"passRate"`
		Correctness   *struct {
			N    int     `json:"n"`
			Mean float64 `json:"mean"`
		} `json:"correctness"`
		Scorers       []reportScorer `json:"scorers"`
		MedianSeconds float64        `json:"medianSeconds"`
		MeanTokens    float64        `json:"meanTokens"`
		MeanCostUSD   float64        `json:"meanCostUsd"`
		TotalCostUSD  float64        `json:"totalCostUsd"`
	} `json:"configurations"`
}

// TestBenchEndToEnd is M3's exit condition: the stats-bench suite runs its
// three tasks in both configurations from the pinned commit without pushing
// anything, every trial is judged by the built-in correctness scorer (in a
// sandbox that can run the tests) and the foreman scorer, and fctl bench
// report compares the configurations on quality, time, tokens and cost.
func TestBenchEndToEnd(t *testing.T) {
	e := setupWith(t, benchDir)
	gh := &githubClient{token: e.github}
	owner, name, _ := strings.Cut(e.repo, "/")
	pin := targetPin
	if e.repo != defaultRepo {
		pin = firstCommit(t, gh, owner, name)
		setPins(t, e.factory, e.repo, pin)
	}
	if m := firstEnv("FCTL_E2E_MODEL"); m != "" {
		setDefaultConfiguration(t, e.factory, m)
	}
	t.Logf("target %s at %s, state %s", e.repo, pin, e.state)
	e.login(t)
	t.Cleanup(func() {
		for _, id := range e.runs {
			removeRunResources(t, id)
		}
	})

	// Each step builds on the trials of the first: once one fails, the
	// rest skip instead of failing again on the same trials.
	ok := true
	step := func(name string, f func(t *testing.T)) {
		t.Run(name, func(t *testing.T) {
			if !ok {
				t.Skip("an earlier step failed")
			}
			defer func() { ok = !t.Failed() }() // also after t.Fatal
			f(t)
		})
	}

	var trials []benchTrial
	runs := map[string]trialRun{} // by run ID
	before := fctlResources(t)

	// 1. Six trials from the pin, pushing nothing.
	step("run", func(t *testing.T) {
		branches := gh.branches(t, owner, name)
		start := time.Now()
		stdout, stderr, code := e.fctlSplit(t, "", "--output", "json", "bench", "run", "stats-bench", "--yes", "--trials", "1", "--jobs", "2")
		t.Logf("bench run (%v): exit %d", time.Since(start).Round(time.Second), code)
		var out struct {
			Bench struct {
				ID     string `json:"id"`
				Status string `json:"status"`
			} `json:"bench"`
			Trials []benchTrial `json:"trials"`
		}
		if err := json.Unmarshal([]byte(stdout), &out); err != nil {
			t.Fatalf("bench run: exit %d, unreadable output (%v)\nstdout:\n%s\nstderr:\n%s", code, err, tail(stdout, 40), tail(stderr, 40))
		}
		trials = out.Trials
		for _, tr := range trials {
			if tr.RunID != "" {
				e.runs = append(e.runs, tr.RunID)
			}
			t.Logf("trial %s/%s #%d: %s, run %s %s", tr.Configuration, tr.Task, tr.Trial, tr.Status, tr.RunID, tr.Error)
		}
		if code != 0 || out.Bench.Status != "finished" {
			t.Fatalf("bench run: exit %d, status %s\nstderr:\n%s", code, out.Bench.Status, tail(stderr, 40))
		}
		if len(trials) != 6 {
			t.Fatalf("%d trials, want 6 (3 tasks × 2 configurations × 1 trial)", len(trials))
		}
		for _, tr := range trials {
			if tr.Status != "passed" && tr.Status != "failed" {
				t.Errorf("trial %s/%s is %s, want passed or failed: %s", tr.Configuration, tr.Task, tr.Status, tr.Error)
				continue
			}
			r := e.showTrial(t, tr.RunID)
			runs[tr.RunID] = r
			if r.Run.Bench == nil || r.Run.Bench.BenchID != out.Bench.ID {
				t.Errorf("run %s does not name bench run %s", tr.RunID, out.Bench.ID)
			}
			if len(r.Run.Bases) != 1 || !strings.EqualFold(r.Run.Bases[0].Repo, e.repo) || r.Run.Bases[0].SHA != pin || r.Run.Bases[0].Unpinned {
				t.Errorf("run %s started from %+v, want %s at %s", tr.RunID, r.Run.Bases, e.repo, pin)
			}
			if len(r.Run.Delivery.PRs) != 0 || len(r.Run.Delivery.Branches) != 0 {
				t.Errorf("run %s delivered %v %v (outcome %q), want nothing pushed", tr.RunID, r.Run.Delivery.PRs, r.Run.Delivery.Branches, r.Run.Delivery.Outcome)
			}
		}
		if after := gh.branches(t, owner, name); !slices.Equal(after, branches) {
			t.Errorf("the target's branches changed from %v to %v", branches, after)
		}
		for _, p := range gh.recentPulls(t, owner, name) {
			if p.CreatedAt.After(start) {
				t.Errorf("pull request %s was opened during the bench run", p.HTMLURL)
			}
		}
	})

	// 2. Every trial has a correctness verdict and a Focus verdict, and at
	// least one correctness judge ran the tests.
	step("judged", func(t *testing.T) {
		ranTests := false
		for _, tr := range trials {
			r := runs[tr.RunID]
			for _, slug := range []string{"correctness", "focus"} {
				i := slices.IndexFunc(r.Scores, func(s scoreOf) bool { return s.ScorerSlug == slug })
				switch {
				case i < 0:
					t.Errorf("trial %s/%s (run %s) has no %s score", tr.Configuration, tr.Task, tr.RunID, slug)
				case r.Scores[i].Error != "" || r.Scores[i].Label == "":
					t.Errorf("trial %s/%s (run %s): %s judge failed: %s", tr.Configuration, tr.Task, tr.RunID, slug, r.Scores[i].Error)
				}
			}
			if !ranTests {
				out, code := e.fctl(t, "", "runs", "logs", tr.RunID, "--judge", "correctness")
				if code != 0 {
					t.Errorf("runs logs %s --judge correctness: exit %d\n%s", tr.RunID, code, tail(out, 20))
				}
				ranTests = strings.Contains(out, "npm test")
			}
		}
		if !ranTests {
			t.Error("no correctness judge transcript ran npm test")
		}
		// A configuration that fails every trial is most likely a weak model,
		// but a broken judge looks the same: print every reason. When no
		// trial passes at all, the judge is the likelier culprit.
		passed := 0
		for _, c := range []string{"default", "haiku"} {
			n := 0
			for _, tr := range trials {
				if tr.Configuration == c && tr.Status == "passed" {
					n++
				}
			}
			passed += n
			if n == 0 {
				t.Logf("configuration %s failed every trial:\n%s", c, correctnessReasons(trials, runs, c))
			}
		}
		if passed == 0 {
			t.Errorf("no trial passed; the correctness judge may be broken (reasons above)")
		}
	})

	// 3. The report: the exit condition.
	step("report", func(t *testing.T) {
		out, code := e.fctl(t, "", "bench", "report", "stats-bench")
		t.Logf("bench report:\n%s", out)
		if code != 0 {
			t.Fatalf("bench report: exit %d", code)
		}
		for _, want := range []string{"CONFIGURATION", "PASS RATE", "CORRECTNESS", "FOCUS", "MEDIAN", "TOKENS", "COST (MEAN)", "\ndefault ", "\nhaiku "} {
			if !strings.Contains(out, want) {
				t.Errorf("text report lacks %q", want)
			}
		}
		stdout, stderr, code := e.fctlSplit(t, "", "--output", "json", "bench", "report", "stats-bench")
		if code != 0 {
			t.Fatalf("bench report --output json: exit %d\n%s", code, stderr)
		}
		var rep benchReport
		if err := json.Unmarshal([]byte(stdout), &rep); err != nil {
			t.Fatal(err)
		}
		var names []string
		for _, c := range rep.Configurations {
			names = append(names, c.Configuration)
			focus := slices.IndexFunc(c.Scorers, func(s reportScorer) bool { return s.Scorer == "Focus" })
			switch {
			case c.Trials != 3:
				t.Errorf("%s: %d trials, want 3", c.Configuration, c.Trials)
			case c.PassRate == nil:
				t.Errorf("%s: no pass rate", c.Configuration)
			case c.Correctness == nil || c.Correctness.N != 3:
				t.Errorf("%s: correctness %+v, want a mean of 3 scores", c.Configuration, c.Correctness)
			case focus < 0 || c.Scorers[focus].Score == nil || c.Scorers[focus].Score.N != 3:
				t.Errorf("%s: scorers %+v, want Focus with a mean of 3 scores", c.Configuration, c.Scorers)
			case c.MedianSeconds <= 0 || c.MeanTokens <= 0 || c.MeanCostUSD <= 0 || c.TotalCostUSD <= 0:
				t.Errorf("%s: median %gs, %g tokens, $%g mean, $%g total; want all above zero", c.Configuration, c.MedianSeconds, c.MeanTokens, c.MeanCostUSD, c.TotalCostUSD)
			}
		}
		if !slices.Equal(names, []string{"default", "haiku"}) {
			t.Errorf("configurations %v, want [default haiku]", names)
		}
	})

	// 4. Re-scoring a trial adds a second pass, and runs show has both.
	trial := ""
	for _, tr := range trials {
		if tr.Task == "fix-mean" && tr.Configuration == "default" {
			trial = tr.RunID
		}
	}
	step("rescore", func(t *testing.T) {
		if out, code := e.fctl(t, "", "score", trial); code != 0 {
			t.Fatalf("score %s: exit %d\n%s", trial, code, out)
		}
		r := e.showTrial(t, trial, "--all-passes")
		var triggers []string
		for _, p := range r.Passes {
			triggers = append(triggers, p.Trigger)
		}
		if !slices.Equal(triggers, []string{"bench", "fctl score"}) {
			t.Errorf("passes %v, want [bench, fctl score]", triggers)
		}
		out, code := e.fctl(t, "", "runs", "show", trial, "--all-passes")
		if code != 0 || strings.Count(out, "\nScores (") != 2 {
			t.Errorf("runs show --all-passes: exit %d, want both passes\n%s", code, out)
		}
	})

	// 5. A trial becomes a new task that validates.
	step("add", func(t *testing.T) {
		out, code := e.fctl(t, "", "bench", "add", "stats-bench", "--from-run", trial, "--slug", "fix-mean-again",
			"--criteria", "mean returns the arithmetic mean and npm test passes.")
		if code != 0 {
			t.Fatalf("bench add: exit %d\n%s", code, out)
		}
		task := filepath.Join(e.factory, "benchmarks", "stats-bench", "tasks", "fix-mean-again.yaml")
		b, err := os.ReadFile(task)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(b), pin) {
			t.Errorf("%s does not pin %s:\n%s", task, pin, b)
		}
		if out, code := e.fctl(t, "", "validate", "--strict"); code != 0 {
			t.Errorf("validate after bench add: exit %d\n%s", code, out)
		}
	})

	// 6. No token in the state directory, and nothing left in Docker: the
	// trials' sandboxes and volumes, and the judges', are all gone.
	t.Run("leftovers", func(t *testing.T) {
		if n := e.scanState(t, e.needles()); n == 0 {
			t.Error("the state directory is empty")
		}
		e.checkLeftovers(t, "")
		for _, r := range fctlResources(t) {
			if !slices.Contains(before, r) {
				t.Errorf("%s is left behind", r)
			}
		}
	})
}

// reportScorer is one scorer's column in benchReport.
type reportScorer struct {
	Scorer string `json:"scorer"`
	Score  *struct {
		N    int     `json:"n"`
		Mean float64 `json:"mean"`
	} `json:"score"`
}

// scoreOf is one score in trialRun.
type scoreOf struct {
	Scorer     string  `json:"scorer"`
	ScorerSlug string  `json:"scorerSlug"`
	Label      string  `json:"label"`
	Score      float64 `json:"score"`
	Passed     bool    `json:"passed"`
	Reason     string  `json:"reason"`
	Error      string  `json:"error"`
	Skip       string  `json:"skip"`
	SampledOut bool    `json:"sampledOut"`
}

func (e *env) showTrial(t *testing.T, id string, args ...string) trialRun {
	t.Helper()
	stdout, stderr, code := e.fctlSplit(t, "", append([]string{"--output", "json", "runs", "show", id}, args...)...)
	if code != 0 {
		t.Fatalf("runs show %s: exit %d\n%s", id, code, stderr)
	}
	var r trialRun
	if err := json.Unmarshal([]byte(stdout), &r); err != nil {
		t.Fatal(err)
	}
	return r
}

// correctnessReasons lists each trial of a configuration with its
// correctness verdict and reason.
func correctnessReasons(trials []benchTrial, runs map[string]trialRun, config string) string {
	var b strings.Builder
	for _, tr := range trials {
		if tr.Configuration != config {
			continue
		}
		fmt.Fprintf(&b, "  %s (run %s): %s", tr.Task, tr.RunID, tr.Status)
		for _, s := range runs[tr.RunID].Scores {
			if s.ScorerSlug == "correctness" {
				fmt.Fprintf(&b, ", %s: %s%s", s.Label, s.Reason, s.Error)
			}
		}
		b.WriteString("\n")
	}
	return b.String()
}

// fctlResources lists every container and volume labelled with a run ID,
// fctl's or a judge's.
func fctlResources(t *testing.T) []string {
	t.Helper()
	var out []string
	for _, kind := range [][]string{{"ps", "-aq"}, {"volume", "ls", "-q"}} {
		b, err := exec.Command("docker", append(kind, "--filter", "label=fctl.run")...).Output()
		if err != nil {
			t.Fatalf("docker %v: %v", kind, err)
		}
		for _, id := range strings.Fields(string(b)) {
			out = append(out, kind[0]+" "+id)
		}
	}
	return out
}

// pinRE matches a stats-bench task's pin.
var pinRE = regexp.MustCompile(`(?m)^  - github\.com:\S+@[0-9a-f]{40}$`)

// setPins points every task of the copied suite at repo's commit sha.
func setPins(t *testing.T, dir, repo, sha string) {
	t.Helper()
	tasks, err := filepath.Glob(filepath.Join(dir, "benchmarks", "stats-bench", "tasks", "*.yaml"))
	if err != nil || len(tasks) == 0 {
		t.Fatalf("no stats-bench tasks in %s: %v", dir, err)
	}
	for _, p := range tasks {
		b, err := os.ReadFile(p)
		if err != nil {
			t.Fatal(err)
		}
		if n := len(pinRE.FindAll(b, -1)); n != 1 {
			t.Fatalf("%s has %d pins, want 1", p, n)
		}
		b = pinRE.ReplaceAll(b, []byte("  - github.com:"+repo+"@"+sha))
		if err := os.WriteFile(p, b, 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

// defaultModelRE matches the model of stats-bench's default configuration.
var defaultModelRE = regexp.MustCompile(`(  - name: default\n    workers:\n      - worker: foreman\n        model: )\S+`)

// setDefaultConfiguration runs the copied suite's default configuration on
// model, as FCTL_E2E_MODEL does for the factory.
func setDefaultConfiguration(t *testing.T, dir, model string) {
	t.Helper()
	p := filepath.Join(dir, "benchmarks", "stats-bench", "suite.yaml")
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	if !defaultModelRE.Match(b) {
		t.Fatalf("%s has no default configuration for the foreman", p)
	}
	b = defaultModelRE.ReplaceAll(b, []byte("${1}"+model))
	if err := os.WriteFile(p, b, 0o644); err != nil {
		t.Fatal(err)
	}
}

// firstCommit is the oldest commit on a repository's default branch, which
// for a target made by create-target.sh is its only commit with the failing
// test.
func firstCommit(t *testing.T, g *githubClient, owner, name string) string {
	t.Helper()
	var commits []struct {
		SHA string `json:"sha"`
	}
	g.do(t, "GET", fmt.Sprintf("/repos/%s/%s/commits?sha=%s&per_page=100", owner, name, g.defaultBranch(t, owner, name)), nil, &commits)
	if len(commits) == 0 || len(commits) == 100 {
		t.Fatalf("%s/%s has %d commits on its default branch; the bench test needs the target's first commit within the first 100", owner, name, len(commits))
	}
	return commits[len(commits)-1].SHA
}

func (g *githubClient) branches(t *testing.T, owner, name string) []string {
	t.Helper()
	var bs []struct {
		Name string `json:"name"`
	}
	g.do(t, "GET", fmt.Sprintf("/repos/%s/%s/branches?per_page=100", owner, name), nil, &bs)
	var out []string
	for _, b := range bs {
		out = append(out, b.Name)
	}
	slices.Sort(out)
	return out
}

type ghRecentPull struct {
	HTMLURL   string    `json:"html_url"`
	CreatedAt time.Time `json:"created_at"`
}

func (g *githubClient) recentPulls(t *testing.T, owner, name string) []ghRecentPull {
	t.Helper()
	var ps []ghRecentPull
	g.do(t, "GET", fmt.Sprintf("/repos/%s/%s/pulls?state=all&sort=created&direction=desc&per_page=20", owner, name), nil, &ps)
	return ps
}
