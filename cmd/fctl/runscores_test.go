package main

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ringmaster217/fctl/internal/golden"
	"github.com/ringmaster217/fctl/pkg/events"
	"github.com/ringmaster217/fctl/pkg/score"
	"github.com/ringmaster217/fctl/pkg/store/sqlite"
)

// scoredStateDir is the blueprint stores with two scoring passes on the
// README run: pass 1 samples (one target left out), pass 2 re-scores two
// scorers and the sandboxed Outcome judge errors.
func scoredStateDir(t *testing.T) string {
	t.Helper()
	state, factory := blueprintStateDir(t), scoreFactory(t)
	useClock(t, time.Date(2026, 12, 23, 9, 0, 0, 0, time.UTC))
	fakeScoreJudge(t, &score.Fake{Answers: map[string][]score.FakeAnswer{
		"Worker care": {{Label: "good", Reason: "careful", Usage: events.Usage{CostUSD: 0.002}}, {Label: "bad", Reason: "skipped the tests", Usage: events.Usage{CostUSD: 0.002}}},
	}, Default: score.FakeAnswer{Usage: events.Usage{CostUSD: 0.001}}})
	if code, _, errs := runIn(t, "", "--state-dir", state, "--factory", factory, "score", "1readme", "--sample"); code != 0 {
		t.Fatalf("pass 1: %d %s", code, errs)
	}
	fakeScoreJudge(t, &score.Fake{Answers: map[string][]score.FakeAnswer{
		"Outcome":      {{Err: errors.New("the sandbox would not start")}},
		"Spec quality": {{Label: "bad", Reason: "the spec has no verification plan", Usage: events.Usage{CostUSD: 0.001}}},
	}})
	if code, _, errs := runIn(t, "", "--state-dir", state, "--factory", factory, "score", "1readme", "--scorer", "outcome", "--scorer", "spec"); code != 1 {
		t.Fatalf("pass 2: %d %s", code, errs)
	}
	st, err := sqlite.Open(context.Background(), state)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = st.Close() }()
	writeArtifact(t, st, "1readme000000000", "score-1-outcome-task.transcript.jsonl", `{"type":"system","subtype":"init","session_id":"judge-1"}`+"\n")
	writeArtifact(t, st, "1readme000000000", "score-2-outcome-task.transcript.jsonl", `{"type":"system","subtype":"init","session_id":"judge-2"}`+"\n")
	return state
}

func TestRunsScoresGolden(t *testing.T) {
	state := scoredStateDir(t)
	for _, c := range []struct {
		name string
		args []string
	}{
		{"list", []string{"runs", "list"}},
		{"show", []string{"runs", "show", "1readme"}},
		{"show-pass1", []string{"runs", "show", "1readme", "--pass", "1"}},
		{"show-all", []string{"runs", "show", "1readme", "--all-passes"}},
	} {
		for _, format := range []string{"text", "json"} {
			t.Run(c.name+"-"+format, func(t *testing.T) {
				code, out, errs := runIn(t, "", append([]string{"--state-dir", state, "--output", format}, c.args...)...)
				if code != 0 {
					t.Fatalf("exit %d: %s", code, errs)
				}
				ext := ".txt"
				if format == "json" {
					ext = ".json"
				}
				golden.Assert(t, filepath.Join("testdata", "runs", "scores-"+c.name+ext), []byte(out))
			})
		}
	}
}

func TestRunsScoresPicks(t *testing.T) {
	state := scoredStateDir(t)
	code, out, errs := runIn(t, "", "--state-dir", state, "runs", "logs", "1readme", "--judge", "Outcome")
	if code != 0 || !strings.Contains(out, "judge-2") {
		t.Fatalf("logs --judge: %d %q %q", code, out, errs)
	}
	if code, out, _ := runIn(t, "", "--state-dir", state, "runs", "logs", "1readme", "--judge", "outcome", "--attempt", "0"); code != 0 || !strings.Contains(out, "judge-2") {
		t.Errorf("logs --judge by slug: %d %q", code, out)
	}
	for _, c := range []struct {
		args []string
		code int
		err  string
	}{
		{[]string{"runs", "logs", "1readme", "--judge", "care"}, 1, "classification calls have no transcript"},
		{[]string{"runs", "logs", "1readme", "--judge", "nope"}, 1, `no scorer "nope" has scored run 1readme`},
		{[]string{"runs", "logs", "1readme", "--judge", "Outcome", "--attempt", "3"}, 1, "did not judge attempt 3 in pass 2"},
		{[]string{"runs", "logs", "1readme", "--judge", "Outcome", "-f"}, 2, "--judge cannot be used with -f"},
		{[]string{"runs", "show", "1readme", "--pass", "9"}, 1, "run 1readme has no scoring pass 9 (passes 1 to 2)"},
		{[]string{"runs", "show", "1readme", "--pass", "1", "--all-passes"}, 2, "cannot be used together"},
		{[]string{"runs", "show", "1gate00", "--pass", "1"}, 1, "run 1gate00 has not been scored"},
	} {
		code, _, errs := runIn(t, "", append([]string{"--state-dir", state}, c.args...)...)
		if code != c.code || !strings.Contains(errs, c.err) {
			t.Errorf("%v: exit %d %q, want %d %q", c.args, code, errs, c.code, c.err)
		}
	}
}
