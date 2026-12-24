package bench

import (
	"math"
	"testing"

	"github.com/ringmaster217/fctl/pkg/score"
	"github.com/ringmaster217/fctl/pkg/store"
)

func TestStatAndMedian(t *testing.T) {
	if s := stat(nil); s.N != 0 || s.Mean != 0 || s.StdDev != 0 {
		t.Errorf("empty %+v", s)
	}
	if s := stat([]float64{0.5}); s.N != 1 || s.Mean != 0.5 || s.StdDev != 0 {
		t.Errorf("one %+v", s)
	}
	// Sample standard deviation of 1, 0.5, 0: 0.5.
	if s := stat([]float64{1, 0.5, 0}); s.Mean != 0.5 || math.Abs(s.StdDev-0.5) > 1e-9 {
		t.Errorf("three %+v", s)
	}
	if m := median([]float64{3, 1, 2}); m != 2 {
		t.Errorf("odd median %g", m)
	}
	if m := median([]float64{4, 1, 3, 2}); m != 2.5 {
		t.Errorf("even median %g", m)
	}
}

// TestCompute checks the rules: an incomplete trial does not pass and
// scores 0, an errored trial is counted apart and left out of the means,
// and a pending trial is only counted as not run.
func TestCompute(t *testing.T) {
	corr := func(v float64) []*store.Score {
		return []*store.Score{{Scorer: score.CorrectnessName, ScorerSlug: score.CorrectnessSlug, Score: v, Passed: v == 1, Label: "x"}}
	}
	d := &Data{
		Runs: []*store.BenchRun{{ID: "b", Suite: "s", Configurations: []string{"c"}, Tasks: []string{"t"}}},
		Trials: []TrialData{
			{Trial: &store.BenchTrial{Configuration: "c", Task: "t", Trial: 1, Status: store.TrialPassed}, Scores: corr(1)},
			{Trial: &store.BenchTrial{Configuration: "c", Task: "t", Trial: 2, Status: store.TrialIncomplete}},
			{Trial: &store.BenchTrial{Configuration: "c", Task: "t", Trial: 3, Status: store.TrialErrored}, Scores: []*store.Score{{Scorer: score.CorrectnessName, ScorerSlug: score.CorrectnessSlug, Error: "boom"}}},
			{Trial: &store.BenchTrial{Configuration: "c", Task: "t", Trial: 4, Status: store.TrialPending}},
		},
	}
	r := Compute(d)
	c := r.Configurations[0]
	if c.Trials != 3 || c.Passed != 1 || c.Incomplete != 1 || c.Errored != 1 || c.Pending != 1 || c.PassRate != 0.5 || c.Correctness.N != 2 || c.Correctness.Mean != 0.5 {
		t.Errorf("%+v", c)
	}
}
