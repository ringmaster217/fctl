package engine

import (
	"context"
	"errors"
	"strings"
	"testing"

	hfake "github.com/ringmaster217/fctl/pkg/harness/fake"
	"github.com/ringmaster217/fctl/pkg/router"
)

func TestGateShowsQuestionsAndFiles(t *testing.T) {
	rt := &router.Fake{Gates: map[string][]bool{"schema": {true}}}
	e := gatedEnv(t, rt, nil)
	s := stage("QUESTIONS: OPEN", "s1")
	s.Commands = []string{
		`mkdir -p .factory-run && printf '# The plan\nUse ghp_testtoken\n' > .factory-run/plan.md`,
		`head -c 300000 /dev/zero | tr '\0' a > big.txt && ln -s /etc/hostname link.txt`,
	}
	s.ResultJSON = `{"summary":"QUESTIONS: OPEN",
		"questions":[{"question":"429 or 401?","context":"Sign-in lockout.","options":["429","401"],"recommendation":"429"}],
		"artifacts":{"a_plan":".factory-run/plan.md","b_big":"big.txt","c_link":"link.txt","d_outside":"../../etc/hostname","e_note":"just a value"}}`
	e.harness.Scripts = []hfake.Script{s}
	ref := e.addIssue("widget")
	rec, _, err := e.run(TaskRequest{Issue: ref, Deliver: "report"})
	if !errors.Is(err, ErrPaused) {
		t.Fatal(err)
	}
	check := func(comment string) {
		t.Helper()
		for _, want := range []string{"1. 429 or 401?", "Sign-in lockout.", "- 401", "Recommendation: 429",
			"/fctl use your recommendations", "<summary>a_plan: <code>.factory-run/plan.md</code></summary>", "# The plan",
			"b_big: big.txt", "c_link: link.txt", "d_outside: ../../etc/hostname", "e_note: just a value"} {
			if !strings.Contains(comment, want) {
				t.Errorf("comment lacks %q:\n%s", want, comment)
			}
		}
		if strings.Contains(comment, "ghp_testtoken") || strings.Contains(comment, "aaaaaaaaaa") || strings.Count(comment, "<details>") != 1 {
			t.Errorf("comment:\n%.3000s", comment)
		}
	}
	_, comments := e.issue(ref)
	check(comments[strings.Index(comments, "gate run="):])

	// A resumed run that stops at the stage's next gate still has the files.
	_, err = e.engine.Resume(context.Background(), rec.ID, ResumeOptions{Answer: &Answer{Text: "429", Source: "flag"}})
	if !errors.Is(err, ErrPaused) {
		t.Fatal(err)
	}
	_, comments = e.issue(ref)
	check(comments[strings.LastIndex(comments, "gate run="):])
}
