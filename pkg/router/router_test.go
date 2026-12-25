package router_test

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
	"github.com/ringmaster217/fctl/pkg/blueprint/walk"
	"github.com/ringmaster217/fctl/pkg/events"
	"github.com/ringmaster217/fctl/pkg/harness"
	hcc "github.com/ringmaster217/fctl/pkg/harness/claudecode"
	"github.com/ringmaster217/fctl/pkg/llm"
	llmcc "github.com/ringmaster217/fctl/pkg/llm/claudecode"
	"github.com/ringmaster217/fctl/pkg/router"
	"github.com/ringmaster217/fctl/pkg/sandbox"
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

func newRouter(b *box) *router.LLM {
	c := llmcc.New(b, "sk-ant-oat01-test", harness.Install{Binary: hcc.Binary})
	return router.New(c, router.Config{Model: "claude-sonnet-4-5", System: "You are the foreman."})
}

// triage is the README blueprint's decision after triage.
func triage() router.EdgeDecision {
	return router.EdgeDecision{
		Task:  "Add a created_by field to the audit log API response.",
		Stage: "triage",
		Results: []walk.Result{{Stage: "triage", Attempt: 1, Result: events.StageResult{
			Summary: "One service (audit-api) changes; the response gains a field. No spec needed.", Artifacts: map[string]string{"repos": "acme/app"}}}},
		Candidates: []router.Candidate{
			{Target: "spec", When: "A spec is needed, or the requester asked for one."},
			{Target: "implement", When: "Well-defined single-service change, no spec needed."},
			{Target: "handoff", When: "Simple question or unclear ask; respond directly."},
		},
	}
}

func TestChooseValid(t *testing.T) {
	b := &box{outs: [][]byte{recording(t, "edge-implement")}}
	c, err := newRouter(b).Choose(context.Background(), triage())
	if err != nil {
		t.Fatal(err)
	}
	if c.Target != "implement" || !strings.Contains(c.Reason, "no spec") || c.Model != "claude-sonnet-4-5" || c.Usage.CostUSD != 0.0003 || c.Usage.OutputTokens == 0 {
		t.Fatalf("%+v", c)
	}
	args := b.reqs[0].Cmd
	i := slices.Index(args, "--json-schema")
	if i < 0 {
		t.Fatalf("args %q", args)
	}
	var schema struct {
		Properties struct {
			Next struct {
				Enum []string `json:"enum"`
			} `json:"next"`
		} `json:"properties"`
	}
	if err := json.Unmarshal([]byte(args[i+1]), &schema); err != nil || !slices.Equal(schema.Properties.Next.Enum, []string{"spec", "implement", "handoff"}) {
		t.Fatalf("schema %s: %v", args[i+1], err)
	}
	if !slices.Contains(args, "You are the foreman.") || !slices.Contains(args, "claude-sonnet-4-5") {
		t.Fatalf("args %q", args)
	}
	golden.Assert(t, filepath.Join("testdata", "prompts", "edge.md"), []byte(b.in[0]))
}

func TestChooseRetriesAnswerOutsideEnum(t *testing.T) {
	b := &box{outs: [][]byte{recording(t, "edge-outside"), recording(t, "edge-implement")}}
	c, err := newRouter(b).Choose(context.Background(), triage())
	if err != nil || c.Target != "implement" || len(b.reqs) != 2 {
		t.Fatalf("%+v %v (%d calls)", c, err, len(b.reqs))
	}
	if c.Usage.CostUSD != 0.0002+0.0003 {
		t.Errorf("usage of both calls: %+v", c.Usage)
	}
}

func TestChooseTwoBadAnswers(t *testing.T) {
	b := &box{outs: [][]byte{recording(t, "edge-outside"), recording(t, "edge-outside")}}
	c, err := newRouter(b).Choose(context.Background(), triage())
	if !errors.Is(err, router.ErrNoRoute) || len(b.reqs) != 2 {
		t.Fatalf("%v (%d calls)", err, len(b.reqs))
	}
	if c.Usage.CostUSD != 0.0004 {
		t.Errorf("usage of failed calls is still reported: %+v", c.Usage)
	}
}

func TestGateOpens(t *testing.T) {
	b := &box{outs: [][]byte{recording(t, "gate-opens")}}
	d := router.GateDecision{
		Task: "Track who created each order.", Stage: "spec", Gate: "schema_signoff",
		When: "The proposed change modifies a database schema or public API contract.",
		Results: []walk.Result{
			{Stage: "triage", Attempt: 1, Result: events.StageResult{Summary: "Needs a spec."}},
			{Stage: "spec", Attempt: 2, Result: events.StageResult{Summary: "Add orders.created_by (uuid, nullable)."}},
		},
		Answers: []walk.Answer{{Gate: "schema_signoff", Stage: "spec", Attempt: 2, Text: "revise: make it non-null"}},
	}
	v, err := newRouter(b).GateOpens(context.Background(), d)
	if err != nil || !v.Opens || !strings.Contains(v.Reason, "schema") || v.Usage.CostUSD != 0.0003 {
		t.Fatalf("%+v %v", v, err)
	}
	if !strings.Contains(b.reqs[0].Cmd[slices.Index(b.reqs[0].Cmd, "--json-schema")+1], `"opens"`) {
		t.Fatalf("args %q", b.reqs[0].Cmd)
	}
	golden.Assert(t, filepath.Join("testdata", "prompts", "gate.md"), []byte(b.in[0]))
}

// completer returns canned answers without checking a schema.
type completer struct {
	answers []string
	errs    []error
	calls   int
}

func (c *completer) Complete(context.Context, llm.Request) (llm.Response, error) {
	i := c.calls
	c.calls++
	var err error
	if i < len(c.errs) {
		err = c.errs[i]
	}
	return llm.Response{JSON: json.RawMessage(c.answers[i]), Usage: events.Usage{OutputTokens: 1, CostUSD: 0.01}}, err
}

func TestRouterChecksAnswersItself(t *testing.T) {
	ctx := context.Background()
	// A completer that does not check the schema: the router retries once.
	c := &completer{answers: []string{`{"next":"deploy","reason":"x"}`, `{"next":"spec","reason":"y"}`}}
	ch, err := router.New(c, router.Config{}).Choose(ctx, triage())
	if err != nil || ch.Target != "spec" || c.calls != 2 || ch.Usage.OutputTokens != 2 {
		t.Fatalf("%+v %v (%d calls)", ch, err, c.calls)
	}
	c = &completer{answers: []string{`{}`, `nope`}}
	if _, err := router.New(c, router.Config{}).GateOpens(ctx, router.GateDecision{Gate: "g"}); !errors.Is(err, router.ErrNoRoute) || c.calls != 2 {
		t.Fatalf("%v (%d calls)", err, c.calls)
	}
	// Other failures pass through, unretried.
	c = &completer{answers: []string{``}, errs: []error{llm.ErrAuth}}
	if _, err := router.New(c, router.Config{}).Choose(ctx, triage()); !errors.Is(err, llm.ErrAuth) || errors.Is(err, router.ErrNoRoute) || c.calls != 1 {
		t.Fatalf("%v (%d calls)", err, c.calls)
	}
	if _, err := router.New(c, router.Config{}).Choose(ctx, router.EdgeDecision{Stage: "x"}); err == nil {
		t.Fatal("no candidates")
	}
}

func TestEdgePromptSkippedAndCapped(t *testing.T) {
	d := triage()
	d.Stage, d.Skipped = "spec", true
	d.Results = append(d.Results,
		walk.Result{Stage: "spec", Skipped: true, Note: "--skip spec"},
		walk.Result{Stage: "big", Attempt: 3, Result: events.StageResult{Summary: strings.Repeat("é", router.MaxResultBytes)}})
	d.Candidates = append(d.Candidates, router.Candidate{Target: "end"})
	p := router.EdgePrompt(d)
	for _, want := range []string{`Stage "spec" was skipped`, `<result stage="spec" skipped="true">` + "\n--skip spec\n", "4. end — when: always", "…(cut at 8 KB)"} {
		if !strings.Contains(p, want) {
			t.Errorf("prompt lacks %q", want)
		}
	}
	if len(p) > router.MaxResultBytes+4<<10 {
		t.Errorf("prompt is %d bytes", len(p))
	}
}

func TestFake(t *testing.T) {
	ctx := context.Background()
	f := &router.Fake{Edges: map[string][]string{"triage": {"spec", "implement"}}, Gates: map[string][]bool{"schema_signoff": {true}}}
	for _, want := range []string{"spec", "implement"} {
		if c, err := f.Choose(ctx, triage()); err != nil || c.Target != want {
			t.Fatalf("%+v %v", c, err)
		}
	}
	if _, err := f.Choose(ctx, triage()); err == nil {
		t.Fatal("unscripted route")
	}
	if v, err := f.GateOpens(ctx, router.GateDecision{Gate: "schema_signoff"}); err != nil || !v.Opens {
		t.Fatalf("%+v %v", v, err)
	}
	f.Edges["triage"] = []string{"deploy"}
	if _, err := f.Choose(ctx, triage()); !errors.Is(err, router.ErrNoRoute) {
		t.Fatalf("target outside the candidates: %v", err)
	}
	if len(f.EdgeCalls) != 4 || len(f.GateCalls) != 1 {
		t.Fatalf("calls %d %d", len(f.EdgeCalls), len(f.GateCalls))
	}
}
