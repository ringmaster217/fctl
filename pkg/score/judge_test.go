package score

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/ringmaster217/fctl/internal/golden"
	"github.com/ringmaster217/fctl/pkg/events"
	"github.com/ringmaster217/fctl/pkg/harness"
	hcc "github.com/ringmaster217/fctl/pkg/harness/claudecode"
	"github.com/ringmaster217/fctl/pkg/llm"
	llmcc "github.com/ringmaster217/fctl/pkg/llm/claudecode"
	"github.com/ringmaster217/fctl/pkg/sandbox"
	"github.com/ringmaster217/fctl/pkg/store"
)

func recording(t *testing.T, name string) []byte {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", hcc.Version, name+".json"))
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// box replays Claude Code outputs, one per Exec.
type box struct {
	outs [][]byte
	reqs []sandbox.ExecRequest
	in   []string
}

func (b *box) ID() string { return "box" }
func (b *box) Exec(_ context.Context, req sandbox.ExecRequest) (int, error) {
	in, _ := io.ReadAll(req.Stdin)
	b.reqs = append(b.reqs, req)
	b.in = append(b.in, string(in))
	_, _ = req.Stdout.Write(b.outs[len(b.reqs)-1])
	return 0, nil
}
func (b *box) CopyIn(context.Context, string, io.Reader) error { return nil }
func (b *box) CopyOut(context.Context, string) (io.ReadCloser, error) {
	return nil, errors.New("no")
}
func (b *box) Remove(context.Context) error { return nil }

func rubric() Rubric {
	return Rubric{Name: "Code quality", Slug: "code", PassingScore: 0.75, Body: "Is the diff correct, minimal and tested?\n",
		Labels: []Label{{Value: "approve", Score: 1, Description: "Correct and tested."}, {Value: "revise", Score: 0.5}, {Value: "reject", Score: 0, Description: "Wrong."}}}
}

func judgeRequest() JudgeRequest {
	return JudgeRequest{Rubric: rubric(), Model: "claude-haiku-4-5", ModelSource: "scorer code", Dossier: "# Target\n\nstage implement, attempt 3\n",
		Target: Target{Scorer: "Code quality", ScorerSlug: "code", Kind: store.TargetWorkers, Stage: "implement", Worker: "implementer", Attempt: 3}}
}

func TestClassifierContract(t *testing.T) {
	b := &box{outs: [][]byte{recording(t, "label-approve")}}
	j := Classifier{C: llmcc.New(b, "sk-ant-oat01-test", harness.Install{Binary: hcc.Binary})}
	v, err := j.Judge(ctx, judgeRequest())
	if err != nil {
		t.Fatal(err)
	}
	if v.Label != "approve" || v.Score != 1 || !v.Passed || !strings.Contains(v.Reason, "npm test") || v.Model != "claude-haiku-4-5" ||
		v.Judge != store.JudgeClassification || v.Usage.CostUSD != 0.0021 || v.Usage.OutputTokens == 0 {
		t.Fatalf("%+v", v)
	}
	args := b.reqs[0].Cmd
	i := slices.Index(args, "--json-schema")
	if i < 0 {
		t.Fatalf("args %q", args)
	}
	var schema struct {
		Properties struct {
			Label struct {
				Enum []string `json:"enum"`
			} `json:"label"`
		} `json:"properties"`
	}
	if err := json.Unmarshal([]byte(args[i+1]), &schema); err != nil || !slices.Equal(schema.Properties.Label.Enum, []string{"approve", "revise", "reject"}) {
		t.Fatalf("schema %s: %v", args[i+1], err)
	}
	if !slices.Contains(args, SystemPrompt(rubric())) || !slices.Contains(args, "claude-haiku-4-5") {
		t.Fatalf("args %q", args)
	}
	if b.in[0] != judgeRequest().Dossier {
		t.Errorf("prompt %q", b.in[0])
	}
	golden.Assert(t, filepath.Join("testdata", "prompts", "system.md"), []byte(SystemPrompt(rubric())))
}

func TestClassifierContractRetriesOutsideLabels(t *testing.T) {
	b := &box{outs: [][]byte{recording(t, "label-outside"), recording(t, "label-approve")}}
	j := Classifier{C: llmcc.New(b, "sk-ant-oat01-test", harness.Install{Binary: hcc.Binary})}
	v, err := j.Judge(ctx, judgeRequest())
	if err != nil || v.Label != "approve" || len(b.reqs) != 2 {
		t.Fatalf("%+v %v (%d calls)", v, err, len(b.reqs))
	}
	if v.Usage.CostUSD != 0.0019+0.0021 {
		t.Errorf("usage of both calls: %+v", v.Usage)
	}

	b = &box{outs: [][]byte{recording(t, "label-outside"), recording(t, "label-outside")}}
	j = Classifier{C: llmcc.New(b, "sk-ant-oat01-test", harness.Install{Binary: hcc.Binary})}
	v, err = j.Judge(ctx, judgeRequest())
	if !errors.Is(err, ErrBadAnswer) || len(b.reqs) != 2 {
		t.Fatalf("%v (%d calls)", err, len(b.reqs))
	}
	if v.Usage.CostUSD != 0.0038 || v.Label != "" || v.Judge != store.JudgeClassification {
		t.Errorf("a failed judge still reports its usage: %+v", v)
	}
}

// completer answers in order without checking the schema.
type completer struct {
	answers []string
	errs    []error
	calls   int
	reqs    []llm.Request
}

func (c *completer) Complete(_ context.Context, req llm.Request) (llm.Response, error) {
	i := c.calls
	c.calls++
	c.reqs = append(c.reqs, req)
	var err error
	if i < len(c.errs) {
		err = c.errs[i]
	}
	return llm.Response{JSON: json.RawMessage(c.answers[i]), Usage: events.Usage{OutputTokens: 1, CostUSD: 0.01}}, err
}

func TestClassifierChecksAnswersItself(t *testing.T) {
	c := &completer{answers: []string{`{"label":"lgtm","reason":"x"}`, `{"label":"revise","reason":" Needs a test. "}`}}
	v, err := Classifier{C: c}.Judge(ctx, judgeRequest())
	if err != nil || v.Label != "revise" || v.Score != 0.5 || v.Passed || v.Reason != "Needs a test." || c.calls != 2 || v.Usage.OutputTokens != 2 {
		t.Fatalf("%+v %v (%d calls)", v, err, c.calls)
	}
	if c.reqs[0].Model != "claude-haiku-4-5" || !strings.Contains(c.reqs[0].System, "Is the diff correct") || c.reqs[0].Prompt != judgeRequest().Dossier {
		t.Errorf("request %+v", c.reqs[0])
	}

	c = &completer{answers: []string{`{}`, `nope`}}
	if _, err := (Classifier{C: c}).Judge(ctx, judgeRequest()); !errors.Is(err, ErrBadAnswer) || c.calls != 2 {
		t.Fatalf("%v (%d calls)", err, c.calls)
	}
	// a completer's own schema failure is final; other failures pass through
	c = &completer{answers: []string{``}, errs: []error{llm.ErrBadAnswer}}
	if _, err := (Classifier{C: c}).Judge(ctx, judgeRequest()); !errors.Is(err, ErrBadAnswer) || c.calls != 1 {
		t.Fatalf("%v (%d calls)", err, c.calls)
	}
	c = &completer{answers: []string{``}, errs: []error{llm.ErrAuth}}
	if _, err := (Classifier{C: c}).Judge(ctx, judgeRequest()); !errors.Is(err, llm.ErrAuth) || errors.Is(err, ErrBadAnswer) || c.calls != 1 {
		t.Fatalf("%v (%d calls)", err, c.calls)
	}
}

func TestRubricDecide(t *testing.T) {
	r := rubric()
	for _, tc := range []struct {
		label  string
		score  float64
		passed bool
		ok     bool
	}{{"approve", 1, true, true}, {"revise", 0.5, false, true}, {"reject", 0, false, true}, {"lgtm", 0, false, false}} {
		s, p, ok := r.Decide(tc.label)
		if s != tc.score || p != tc.passed || ok != tc.ok {
			t.Errorf("%s: %v %v %v", tc.label, s, p, ok)
		}
	}
	// passingScore is inclusive
	r.PassingScore = 0.5
	if _, p, _ := r.Decide("revise"); !p {
		t.Error("a score equal to passingScore passes")
	}
}

func TestFakeJudge(t *testing.T) {
	f := &Fake{Answers: map[string][]FakeAnswer{"Code quality": {{Label: "reject", Reason: "no"}, {Label: "approve", Reason: "yes"}}}}
	for _, want := range []string{"reject", "approve", "approve"} {
		v, err := f.Judge(ctx, judgeRequest())
		if err != nil || v.Label != want {
			t.Fatalf("%+v %v, want %s", v, err, want)
		}
	}
	other := judgeRequest()
	other.Rubric.Name = "Other"
	if v, err := f.Judge(ctx, other); err != nil || v.Label != "approve" || !v.Passed {
		t.Errorf("default answer: %+v %v", v, err)
	}
	sandboxed := judgeRequest()
	sandboxed.Runner = "linux"
	f = &Fake{Default: FakeAnswer{Label: "lgtm"}}
	if v, err := f.Judge(ctx, sandboxed); !errors.Is(err, ErrBadAnswer) || v.Judge != store.JudgeSandboxed {
		t.Errorf("label outside the rubric: %+v %v", v, err)
	}
	if len(f.Calls()) != 1 {
		t.Errorf("calls %d", len(f.Calls()))
	}
}
