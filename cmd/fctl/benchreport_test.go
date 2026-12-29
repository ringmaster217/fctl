package main

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ringmaster217/fctl/internal/golden"
	"github.com/ringmaster217/fctl/pkg/events"
	"github.com/ringmaster217/fctl/pkg/score"
	"github.com/ringmaster217/fctl/pkg/store"
	"github.com/ringmaster217/fctl/pkg/store/sqlite"
)

// seedTrial is one stored trial: its status, correctness score (-1: none),
// Care score (-1: none), and its run's cost (-1: none reported), duration
// and tokens.
type seedTrial struct {
	config, task string
	n            int
	status       string
	corr, care   float64
	cost         float64
	secs         int
	tokens       int64
	unpinned     bool
}

var runSeq int

// seedBench stores a bench run of the trio suite and its trials.
func seedBench(t *testing.T, st store.Store, id, hash, commit string, dirty bool, at time.Time, trials []seedTrial) {
	t.Helper()
	ctx := context.Background()
	b := &store.BenchRun{ID: id, Suite: "trio", SuiteName: "Trio", Factory: "trio", FactoryDir: "/src/trio", FactoryCommit: commit, FactoryDirty: dirty, FactoryHash: hash,
		Tasks: []string{"alpha", "beta"}, Deliver: "report", Status: store.BenchFinished, StartedAt: at, EndedAt: at.Add(20 * time.Minute)}
	for _, tr := range trials {
		b.Trials = max(b.Trials, tr.n)
		if !slices.Contains(b.Configurations, tr.config) {
			b.Configurations = append(b.Configurations, tr.config)
		}
	}
	if err := st.CreateBenchRun(ctx, b); err != nil {
		t.Fatal(err)
	}
	for _, tr := range trials {
		bt := &store.BenchTrial{BenchID: id, Configuration: tr.config, Task: tr.task, Trial: tr.n, Status: tr.status, StartedAt: at, EndedAt: at.Add(time.Duration(tr.secs) * time.Second)}
		if tr.status != store.TrialPending && !(tr.status == store.TrialErrored && tr.cost == 0) {
			runSeq++
			rid := fmt.Sprintf("0r%02d000000000000", runSeq)
			r := &store.Run{ID: rid, Factory: "trio", Task: "Do " + tr.task + ".", Status: store.StatusSucceeded, StartedAt: at, EndedAt: at.Add(time.Duration(tr.secs) * time.Second),
				Usage: events.Usage{InputTokens: tr.tokens, CostUSD: max(0, tr.cost), CostUnknown: tr.cost < 0}, Bench: &store.BenchRef{BenchID: id, Suite: "trio", Configuration: tr.config, Task: tr.task, Trial: tr.n},
				Bases: []store.Base{{Repo: "acme/widget", Dir: "widget", Branch: "main", SHA: benchPin}}}
			if tr.unpinned {
				r.Bases = append(r.Bases, store.Base{Repo: "acme/docs", Dir: "docs", Branch: "main", SHA: benchPin, Unpinned: true})
			}
			if tr.status == store.TrialIncomplete {
				r.Status = store.StatusCancelled
			}
			if err := st.CreateRun(ctx, r); err != nil {
				t.Fatal(err)
			}
			bt.RunID = rid
			if tr.corr >= 0 || tr.status == store.TrialErrored {
				p := &store.ScoringPass{RunID: rid, Trigger: store.TriggerBench, Status: store.PassDone, StartedAt: at, EndedAt: at, Usage: events.Usage{CostUSD: 0.05}}
				if err := st.BeginScoringPass(ctx, p); err != nil {
					t.Fatal(err)
				}
				bt.PassID = p.ID
				c := &store.Score{PassID: p.ID, RunID: rid, Scorer: score.CorrectnessName, ScorerSlug: score.CorrectnessSlug, Target: store.TargetTask, Judge: store.JudgeSandboxed, CreatedAt: at}
				if tr.corr >= 0 {
					c.Score, c.Passed, c.Label = tr.corr, tr.corr == 1, map[float64]string{1: "pass", 0.5: "partial", 0: "fail"}[tr.corr]
				} else {
					c.Error = "the sandbox would not start"
				}
				if err := st.AddScore(ctx, c); err != nil {
					t.Fatal(err)
				}
				if tr.care >= 0 {
					s := &store.Score{PassID: p.ID, RunID: rid, Scorer: "Care", ScorerSlug: "care", Target: store.TargetWorkers, Stage: "implementer", Attempt: 1, Worker: "implementer",
						Judge: store.JudgeClassification, Score: tr.care, Passed: tr.care == 1, Label: "good", CreatedAt: at}
					if err := st.AddScore(ctx, s); err != nil {
						t.Fatal(err)
					}
				}
			}
		}
		if err := st.AddBenchTrial(ctx, bt); err != nil {
			t.Fatal(err)
		}
	}
}

// reportState holds three bench runs of trio: one trial each (0bench01),
// three trials each with an incomplete and an errored trial (0b03), and
// one more run on a changed factory (0b0c).
func reportState(t *testing.T) string {
	t.Helper()
	old := displayLoc
	displayLoc = time.UTC
	t.Cleanup(func() { displayLoc = old })
	runSeq = 0
	dir := t.TempDir()
	st, err := sqlite.Open(context.Background(), dir)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = st.Close() }()
	at := time.Date(2026, 12, 22, 9, 0, 0, 0, time.UTC)
	seedBench(t, st, "0b01000000000000", "hash-a", "0123456789abcdef", false, at, []seedTrial{
		{"sonnet", "alpha", 1, store.TrialPassed, 1, 1, 0.20, 60, 10_000, false},
		{"opus", "alpha", 1, store.TrialPassed, 1, 1, 0.90, 90, 12_000, false},
		{"sonnet", "beta", 1, store.TrialFailed, 0.5, 0, 0.30, 120, 20_000, false},
		{"opus", "beta", 1, store.TrialPassed, 1, -1, 1.10, 100, 25_000, false},
	})
	seedBench(t, st, "0b03000000000000", "hash-a", "0123456789abcdef", true, at.Add(time.Hour), []seedTrial{
		{"sonnet", "alpha", 1, store.TrialPassed, 1, 1, 0.20, 60, 10_000, true},
		{"opus", "alpha", 1, store.TrialPassed, 1, 1, 0.80, 80, 11_000, false},
		{"sonnet", "beta", 1, store.TrialFailed, 0, 0, 0.25, 130, 21_000, false},
		{"opus", "beta", 1, store.TrialPassed, 1, 1, 1.00, 95, 24_000, false},
		{"sonnet", "alpha", 2, store.TrialFailed, 0.5, 1, 0.22, 70, 10_500, false},
		{"opus", "alpha", 2, store.TrialPassed, 1, 1, 0.85, 85, 11_500, false},
		{"sonnet", "beta", 2, store.TrialIncomplete, -1, -1, 0.10, 40, 5_000, false},
		{"opus", "beta", 2, store.TrialErrored, -1, -1, 0.95, 90, 23_000, false},
		{"sonnet", "alpha", 3, store.TrialPassed, 1, 0, 0.21, 65, 10_200, false},
		{"opus", "alpha", 3, store.TrialPassed, 1, 1, 0.82, 82, 11_200, false},
		{"sonnet", "beta", 3, store.TrialPassed, 1, 1, 0.28, 125, 20_500, false},
		{"opus", "beta", 3, store.TrialErrored, -1, -1, 0, 0, 0, false},
	})
	seedBench(t, st, "0b0c000000000000", "hash-b", "fedcba9876543210", false, at.Add(2*time.Hour), []seedTrial{
		{"sonnet", "alpha", 1, store.TrialPassed, 1, 1, 0.19, 58, 9_800, false},
		{"opus", "alpha", 1, store.TrialFailed, 0, 0, 0.88, 88, 11_800, false},
		{"sonnet", "beta", 1, store.TrialPassed, 1, 1, 0.31, 118, 19_800, false},
		{"opus", "beta", 1, store.TrialPassed, 1, 1, 1.05, 99, 24_800, false},
	})
	return dir
}

func TestBenchReportGolden(t *testing.T) {
	state := reportState(t)
	for _, c := range []struct {
		name string
		args []string
	}{
		{"one", []string{"--run", "0b01"}},
		{"three", []string{"--run", "0b03"}},
		{"three-by-task", []string{"--run", "0b03", "--by-task"}},
		{"combined", []string{"--run", "0b01", "--run", "0b0c"}},
		{"latest", nil},
	} {
		for _, format := range []string{"text", "markdown", "json"} {
			t.Run(c.name+"-"+format, func(t *testing.T) {
				args := []string{"--state-dir", state, "--factory", t.TempDir(), "bench", "report", "trio"}
				ext := ".txt"
				switch format {
				case "markdown":
					args, ext = append(args, "--format", "markdown"), ".md"
				case "json":
					args, ext = append([]string{"--output", "json"}, args...), ".json"
				}
				code, out, errs := runIn(t, "", append(args, c.args...)...)
				if code != 0 {
					t.Fatalf("exit %d: %s", code, errs)
				}
				golden.Assert(t, filepath.Join("testdata", "bench", "report-"+c.name+ext), []byte(out))
			})
		}
	}
}

// TestBenchReportHarnesses compares a Claude Code and a Copilot CLI
// configuration, where one Copilot run reported no cost: its cost shows as
// unknown, not as a sum that leaves that run out.
func TestBenchReportHarnesses(t *testing.T) {
	old := displayLoc
	displayLoc = time.UTC
	t.Cleanup(func() { displayLoc = old })
	runSeq = 0
	state := t.TempDir()
	st, err := sqlite.Open(context.Background(), state)
	if err != nil {
		t.Fatal(err)
	}
	seedBench(t, st, "0c01000000000000", "hash-a", "0123456789abcdef", false, time.Date(2026, 12, 28, 9, 0, 0, 0, time.UTC), []seedTrial{
		{"claude", "alpha", 1, store.TrialPassed, 1, 1, 0.40, 60, 10_000, false},
		{"copilot", "alpha", 1, store.TrialPassed, 1, 1, 0.12, 70, 11_000, false},
		{"claude", "beta", 1, store.TrialFailed, 0.5, 0, 0.30, 120, 20_000, false},
		{"copilot", "beta", 1, store.TrialPassed, 1, 1, -1, 100, 25_000, false},
	})
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}
	for _, format := range []string{"text", "markdown", "json", "list"} {
		args := []string{"--state-dir", state, "--factory", t.TempDir(), "bench", "report", "trio"}
		ext := ".txt"
		switch format {
		case "markdown":
			args, ext = append(args, "--format", "markdown"), ".md"
		case "json":
			args, ext = append([]string{"--output", "json"}, args...), ".json"
		case "list":
			args, ext = []string{"--state-dir", state, "bench", "list", "trio"}, "-list.txt"
		}
		code, out, errs := runIn(t, "", args...)
		if code != 0 {
			t.Fatalf("%s: exit %d: %s", format, code, errs)
		}
		golden.Assert(t, filepath.Join("testdata", "bench", "report-harnesses"+ext), []byte(out))
	}
}

func TestBenchList(t *testing.T) {
	state := reportState(t)
	for _, format := range []string{"text", "json"} {
		code, out, errs := runIn(t, "", "--state-dir", state, "--output", format, "bench", "list", "trio")
		if code != 0 {
			t.Fatalf("exit %d: %s", code, errs)
		}
		ext := map[string]string{"text": ".txt", "json": ".json"}[format]
		golden.Assert(t, filepath.Join("testdata", "bench", "list"+ext), []byte(out))
	}
	if code, out, _ := runIn(t, "", "--state-dir", state, "bench", "list", "other"); code != 0 || out != "no bench runs\n" {
		t.Errorf("other suite: %d %q", code, out)
	}
}

func TestBenchReportErrors(t *testing.T) {
	state := reportState(t)
	for _, c := range []struct {
		args []string
		code int
		err  string
	}{
		{[]string{"bench", "report", "other"}, 1, "suite other has not been run (fctl bench run other)"},
		{[]string{"bench", "report", "other", "--run", "0b01"}, 1, "bench run 0b01000 is of suite trio, not other"},
		{[]string{"bench", "report", "trio", "--format", "html"}, 2, "use text or markdown"},
		{[]string{"bench", "report"}, 2, "name a suite, or bench runs with --run"},
		{[]string{"bench", "report", "trio", "--run", "0zzzz"}, 1, "0zzzz"},
	} {
		code, _, errs := runIn(t, "", append([]string{"--state-dir", state, "--factory", t.TempDir()}, c.args...)...)
		if code != c.code || !strings.Contains(errs, c.err) {
			t.Errorf("%v: exit %d %q, want %d %q", c.args, code, errs, c.code, c.err)
		}
	}
}

func TestRunsListTrials(t *testing.T) {
	state := reportState(t)
	count := func(args ...string) int {
		t.Helper()
		code, out, errs := runIn(t, "", append([]string{"--state-dir", state, "--output", "json", "runs", "list", "--limit", "0"}, args...)...)
		if code != 0 {
			t.Fatalf("runs list %v: exit %d: %s", args, code, errs)
		}
		var got struct{ Runs []json.RawMessage }
		if err := json.Unmarshal([]byte(out), &got); err != nil {
			t.Fatal(err)
		}
		return len(got.Runs)
	}
	if n := count(); n != 0 {
		t.Errorf("runs list shows %d trial runs, want none", n)
	}
	if n := count("--all"); n != 19 {
		t.Errorf("runs list --all = %d runs, want 19", n)
	}
	if n := count("--bench", "0b01"); n != 4 {
		t.Errorf("runs list --bench 0b01 = %d runs, want 4", n)
	}
	if code, _, errs := runIn(t, "", "--state-dir", state, "runs", "list", "--bench", "0zzz"); code != 1 || !strings.Contains(errs, "0zzz") {
		t.Errorf("unknown bench: exit %d, %q", code, errs)
	}
	code, out, errs := runIn(t, "", "--state-dir", state, "runs", "show", "0r01000000000000")
	if code != 0 || !strings.Contains(out, "bench run 0b01000, suite trio, configuration sonnet, task alpha, trial 1") {
		t.Errorf("runs show on a trial: exit %d\n%s%s", code, out, errs)
	}
}
