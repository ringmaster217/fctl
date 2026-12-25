package score

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/ringmaster217/fctl/pkg/diag"
	"github.com/ringmaster217/fctl/pkg/resolve"
	"github.com/ringmaster217/fctl/pkg/spec"
	"github.com/ringmaster217/fctl/pkg/store"
	"github.com/ringmaster217/fctl/pkg/validate"
)

// scoringFactory matches blueprintRun's stages. Targets go by the workers
// the run recorded, so the fixture's foreman-run review still counts as the
// foreman's.
const scoringFactory = `schemaVersion: "0.2.0"
name: scoring
repositories:
  - owner: acme
    name: widget
workerDefaults:
  harness:
    type: claude-code
    model: claude-sonnet-4-5
blueprint:
  worker: foreman
  start:
    to: triage
  stages:
    triage:
      worker: foreman
      prompt: Triage.
      to: build
    build:
      worker: lead
      start:
        to: implement
      stages:
        implement:
          worker: implementer
          prompt: Implement.
          to: lint
        lint:
          worker: implementer
          prompt: Lint.
          x-fctl: {script: make lint}
          to: review
        review:
          worker: lead
          prompt: Review.
          to: end
      to: handoff
    handoff:
      worker: foreman
      prompt: Hand off.
      to: notes
    notes:
      worker: foreman
      prompt: Notes.
      to: end
`

func scorerMD(front, body string) string {
	return "---\n" + front + "labels:\n  - value: approve\n    score: 1\n    description: Ship it.\n  - value: revise\n    score: 0.5\n  - value: reject\n    score: 0\npassingScore: 0.75\n---\n" + body + "\n"
}

func scoringFiles(extra map[string]string) map[string]string {
	files := map[string]string{
		"factory.yaml":                  scoringFactory,
		"workers/foreman/worker.md":     "---\nworkerRole: foreman\nmodel: claude-opus-4-1\n---\nYou coordinate.\n",
		"workers/implementer/worker.md": "---\nworkerRole: implement\n---\nYou build.\n",
		"workers/lead/worker.md":        "---\nworkerRole: review\n---\nYou lead.\n",
		"scorers/code/scorer.md":        scorerMD("name: Code quality\nworkers: [implementer]\nmodel: claude-haiku-4-5\n", "Is the code good?"),
		"scorers/stages/scorer.md":      scorerMD("name: Stage check\nstages: [build, lint, review, notes]\n", "Did the stage do its job?"),
		"scorers/outcome/scorer.md":     scorerMD("name: Outcome\nscopeMode: task\nsamplingRate: 0\n", "Did the task succeed?"),
		"scorers/foreman/scorer.md":     scorerMD("name: Foreman\nworkers: [foreman]\nsamplingRate: 37.5\n", "Did the foreman coordinate well?"),
	}
	for p, c := range extra {
		if c == "" {
			delete(files, p)
		} else {
			files[p] = c
		}
	}
	return files
}

func loadFactory(t *testing.T, files map[string]string) *spec.Factory {
	t.Helper()
	dir := t.TempDir()
	for p, c := range files {
		fp := filepath.Join(dir, filepath.FromSlash(p))
		if err := os.MkdirAll(filepath.Dir(fp), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(fp, []byte(c), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	res, err := validate.Run(dir)
	if err != nil {
		t.Fatal(err)
	}
	if res.Summary.Errors > 0 {
		var b strings.Builder
		_ = diag.WriteText(&b, res.Diagnostics)
		t.Fatalf("factory is not valid:\n%s", b.String())
	}
	return res.Factory
}

func targetLines(sel Selection) []string {
	var out []string
	for _, t := range sel.Targets {
		out = append(out, t.Scorer+": "+t.Label())
	}
	for _, s := range sel.Skipped {
		out = append(out, s.String())
	}
	return out
}

func TestTargets(t *testing.T) {
	fx := newFixture(t)
	h := fx.history(blueprintRun(fx))
	f := loadFactory(t, scoringFiles(nil))

	sel := Targets(f, h, SelectOptions{})
	got := targetLines(sel)
	want := []string{
		"Code quality: " + (Target{Kind: store.TargetWorkers, Stage: "implement", Scope: "build", Worker: "implementer", Attempt: 3}).Label(),
		"Stage check: " + (Target{Kind: store.TargetStages, Stage: "build", Worker: "foreman", Attempt: 2}).Label(),
		"Stage check: " + (Target{Kind: store.TargetStages, Stage: "review", Scope: "build", Worker: "foreman", Attempt: 6}).Label(),
		"Outcome: " + (Target{Kind: store.TargetTask}).Label(),
	}
	for _, w := range want {
		if !slices.Contains(got, w) {
			t.Errorf("missing target %q in\n%s", w, strings.Join(got, "\n"))
		}
	}
	// the foreman scorer judges every finished foreman agent attempt
	var foreman []int
	for _, tg := range sel.Targets {
		if tg.Scorer == "Foreman" {
			foreman = append(foreman, tg.Attempt)
		}
	}
	if !slices.Equal(foreman, []int{1, 6, 7}) {
		t.Errorf("foreman targets %v", foreman)
	}
	reasons := map[string]string{}
	for _, s := range sel.Skipped {
		reasons[fmt.Sprintf("%s/%s/%d", s.Scorer, s.Stage, s.Attempt)] = s.Reason
	}
	for k, w := range map[string]string{
		"Stage check/lint/4":   SkipScript,
		"Stage check/review/5": SkipFailed,
		"Stage check/notes/8":  SkipSkipped,
		"Foreman/review/5":     SkipFailed,
	} {
		if reasons[k] != w {
			t.Errorf("%s: skip reason %q, want %q (all: %v)", k, reasons[k], w, reasons)
		}
	}
	if len(sel.Targets)+len(sel.Skipped) != 1+4+1+5 {
		t.Errorf("targets:\n%s", strings.Join(got, "\n"))
	}
	if r := sel.Rubrics["code"]; r.Name != "Code quality" || len(r.Labels) != 3 || r.PassingScore != 0.75 || r.Body != "Is the code good?\n" && r.Body != "Is the code good?" {
		t.Errorf("rubric %+v", r)
	}

	only := Targets(f, h, SelectOptions{Only: func(s *spec.Scorer) bool { return s.Slug == "outcome" }})
	if len(only.Targets) != 1 || only.Targets[0].Kind != store.TargetTask || len(only.Rubrics) != 1 {
		t.Errorf("only: %+v", only)
	}
}

func TestTargetsRunStatus(t *testing.T) {
	f := loadFactory(t, scoringFiles(nil))
	for _, tc := range []struct {
		status     store.Status
		attempts   string // reason for attempt targets
		task       string // reason for the task target
		anyTargets bool
	}{
		{store.StatusFailed, "", SkipRunFailed, true},
		{store.StatusCancelled, SkipCancelled, SkipCancelled, false},
		{store.StatusRunning, SkipNotFinished, SkipNotFinished, false},
	} {
		t.Run(string(tc.status), func(t *testing.T) {
			fx := newFixture(t)
			r := blueprintRun(fx)
			r.Status = tc.status
			sel := Targets(f, fx.history(r), SelectOptions{})
			if (len(sel.Targets) > 0) != tc.anyTargets {
				t.Errorf("targets: %v", targetLines(sel))
			}
			for _, s := range sel.Skipped {
				switch {
				case s.Kind == store.TargetTask && s.Reason != tc.task:
					t.Errorf("task skip %q", s.Reason)
				case s.Kind != store.TargetTask && tc.attempts != "" && s.Reason != tc.attempts:
					t.Errorf("%s skip %q", s.Label(), s.Reason)
				}
			}
		})
	}
}

func TestTargetsSingleRun(t *testing.T) {
	fx := newFixture(t)
	h := fx.history(m1Run(fx))
	f := loadFactory(t, scoringFiles(nil))
	sel := Targets(f, h, SelectOptions{})
	var scorers []string
	for _, tg := range sel.Targets {
		scorers = append(scorers, tg.Scorer)
	}
	if !slices.Equal(scorers, []string{"Foreman", "Outcome"}) {
		t.Errorf("single run targets %v", targetLines(sel))
	}
}

func TestSampling(t *testing.T) {
	fx := newFixture(t)
	h := fx.history(blueprintRun(fx))
	f := loadFactory(t, scoringFiles(nil))

	sel := Targets(f, h, SelectOptions{Sample: true})
	sampled := map[string]bool{}
	for _, s := range sel.Skipped {
		if s.SampledOut {
			sampled[fmt.Sprintf("%s/%d", s.Scorer, s.Attempt)] = true
			if s.Scorer == "Outcome" && s.Reason != SkipDisabled {
				t.Errorf("samplingRate 0 reason %q", s.Reason)
			}
		}
	}
	if !sampled["Outcome/0"] {
		t.Errorf("samplingRate 0 judges nothing automatically: %v", targetLines(sel))
	}
	for _, tg := range sel.Targets {
		if tg.Scorer == "Code quality" || tg.Scorer == "Stage check" {
			continue
		}
		if tg.Scorer != "Foreman" {
			t.Errorf("unexpected target %s", tg.Label())
		}
	}
	// samplingRate 100 keeps everything; the 37.5% sample is a stable
	// function of the run, scorer, stage and attempt
	for _, tg := range sel.Targets {
		if tg.Scorer == "Foreman" && !Sampled(h.Run.ID, "Foreman", tg.Stage, tg.Attempt, 37.5) {
			t.Errorf("%s is in the sample but Sampled says no", tg.Label())
		}
	}
	again := Targets(f, h, SelectOptions{Sample: true})
	if !slices.Equal(targetLines(sel), targetLines(again)) {
		t.Error("sampling is not stable")
	}

	in := 0
	const n = 4000
	for i := range n {
		if Sampled(fmt.Sprintf("01jzz%011d", i), "Foreman", "review", 3, 37.5) {
			in++
		}
	}
	if frac := float64(in) / n; frac < 0.35 || frac > 0.40 {
		t.Errorf("37.5%% sample took %.3f", frac)
	}
	if Sampled("x", "s", "st", 1, 0) || !Sampled("x", "s", "st", 1, 100) {
		t.Error("0 and 100")
	}
}

func TestJudgeModel(t *testing.T) {
	// scorer model, scorerDefaults model, then the foreman's model
	f := loadFactory(t, scoringFiles(nil))
	res := resolve.Resolve(f)
	for _, tc := range []struct{ slug, model, source string }{
		{"code", "claude-haiku-4-5", "scorer code"},
		{"stages", "claude-opus-4-1", SourceForeman},
	} {
		m, src := JudgeModel(res, tc.slug)
		if m != tc.model || !strings.Contains(src, strings.Fields(tc.source)[0]) {
			t.Errorf("%s: %q from %q, want %q from %q", tc.slug, m, src, tc.model, tc.source)
		}
	}

	withDefaults := scoringFiles(map[string]string{"factory.yaml": strings.Replace(scoringFactory, "workerDefaults:", "scorerDefaults:\n  model: claude-sonnet-4-5\nworkerDefaults:", 1)})
	res = resolve.Resolve(loadFactory(t, withDefaults))
	if m, src := JudgeModel(res, "stages"); m != "claude-sonnet-4-5" || !strings.Contains(src, "scorerDefaults") {
		t.Errorf("scorerDefaults: %q from %q", m, src)
	}
	if m, src := JudgeModel(res, "code"); m != "claude-haiku-4-5" || strings.Contains(src, "scorerDefaults") {
		t.Errorf("scorer beats scorerDefaults: %q from %q", m, src)
	}
	if r, _ := JudgeRunner(res, "code"); r != "" {
		t.Errorf("runner %q", r)
	}
}
