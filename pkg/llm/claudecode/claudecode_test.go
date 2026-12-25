package claudecode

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

	"github.com/ringmaster217/fctl/pkg/harness"
	hcc "github.com/ringmaster217/fctl/pkg/harness/claudecode"
	"github.com/ringmaster217/fctl/pkg/llm"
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

// box replays outputs, one per Exec, and records requests.
type box struct {
	outs  [][]byte
	codes []int
	reqs  []sandbox.ExecRequest
	stdin []string
}

func (b *box) ID() string { return "box" }
func (b *box) Exec(_ context.Context, req sandbox.ExecRequest) (int, error) {
	in, _ := io.ReadAll(req.Stdin)
	b.reqs = append(b.reqs, req)
	b.stdin = append(b.stdin, string(in))
	i := len(b.reqs) - 1
	_, _ = req.Stdout.Write(b.outs[i])
	code := 0
	if i < len(b.codes) {
		code = b.codes[i]
	}
	return code, nil
}
func (b *box) CopyIn(context.Context, string, io.Reader) error { return nil }
func (b *box) CopyOut(context.Context, string) (io.ReadCloser, error) {
	return nil, errors.New("no")
}
func (b *box) Remove(context.Context) error { return nil }

func client(b *box) *Client {
	return New(b, "sk-ant-oat01-test", harness.Install{Binary: hcc.Binary, Env: map[string]string{"DISABLE_AUTOUPDATER": "1"}})
}

func TestPlain(t *testing.T) {
	b := &box{outs: [][]byte{recording(t, "plain")}}
	res, err := client(b).Complete(context.Background(), llm.Request{System: "Answer tersely.", Prompt: "Say ok."})
	if err != nil {
		t.Fatal(err)
	}
	if res.Text != "ok" || res.JSON != nil || res.Cost == 0 || res.Usage.OutputTokens != 4 || res.Usage.CostUSD != res.Cost {
		t.Fatalf("%+v", res)
	}
	r := b.reqs[0]
	if b.stdin[0] != "Say ok." || r.Env["CLAUDE_CODE_OAUTH_TOKEN"] != "sk-ant-oat01-test" || r.Env["HOME"] != home || r.Env["DISABLE_AUTOUPDATER"] != "1" {
		t.Fatalf("request %+v", r)
	}
	args := strings.Join(r.Cmd, " ")
	for _, want := range []string{hcc.Binary + " -p --output-format json --tools  ", "--model haiku", "--system-prompt Answer tersely.", "--max-turns 1", "--no-session-persistence", "--strict-mcp-config"} {
		if !strings.Contains(args, want) {
			t.Errorf("args %q lack %q", args, want)
		}
	}
	if slices.Contains(r.Cmd, "--json-schema") || slices.Contains(r.Cmd, "--bare") {
		t.Errorf("args %q", args)
	}
}

const labelSchema = `{"type":"object","properties":{"label":{"type":"string","enum":["bug","feature"]}},"required":["label"],"additionalProperties":false}`

func TestSchema(t *testing.T) {
	b := &box{outs: [][]byte{recording(t, "schema")}}
	res, err := client(b).Complete(context.Background(), llm.Request{Prompt: "Ticket", Model: "claude-sonnet-5-5", Schema: json.RawMessage(labelSchema)})
	if err != nil {
		t.Fatal(err)
	}
	if string(res.JSON) != `{"label":"bug"}` {
		t.Fatalf("%+v", res)
	}
	args := b.reqs[0].Cmd
	i := slices.Index(args, "--json-schema")
	if i < 0 || args[i+1] != labelSchema || !slices.Contains(args, "claude-sonnet-5-5") || args[len(args)-1] != "2" {
		t.Fatalf("args %q", args)
	}
}

func TestSchemaRetry(t *testing.T) {
	bad := []byte(`{"type":"result","subtype":"success","is_error":false,"result":"{\"label\":\"x\"}","structured_output":{"label":"x"},"total_cost_usd":0.001,"usage":{"output_tokens":3}}`)
	// A bad answer, then a good one: one retry, usage summed.
	b := &box{outs: [][]byte{bad, recording(t, "schema")}}
	res, err := client(b).Complete(context.Background(), llm.Request{Prompt: "p", Schema: json.RawMessage(labelSchema)})
	if err != nil || len(b.reqs) != 2 || string(res.JSON) != `{"label":"bug"}` || res.Cost <= 0.001 {
		t.Fatalf("%+v %v (%d calls)", res, err, len(b.reqs))
	}
	// Two bad answers: ErrBadAnswer.
	b = &box{outs: [][]byte{bad, bad}}
	if _, err := client(b).Complete(context.Background(), llm.Request{Prompt: "p", Schema: json.RawMessage(labelSchema)}); !errors.Is(err, llm.ErrBadAnswer) || len(b.reqs) != 2 {
		t.Fatalf("%v (%d calls)", err, len(b.reqs))
	}
	// A broken request schema fails before any call.
	b = &box{}
	if _, err := client(b).Complete(context.Background(), llm.Request{Prompt: "p", Schema: json.RawMessage(`{"$ref":"https://example.com/s.json"}`)}); err == nil || len(b.reqs) != 0 {
		t.Fatalf("remote ref: %v", err)
	}
}

func TestFailures(t *testing.T) {
	for name, want := range map[string]error{"auth": llm.ErrAuth, "network": llm.ErrNetwork} {
		b := &box{outs: [][]byte{recording(t, name)}, codes: []int{1}}
		_, err := client(b).Complete(context.Background(), llm.Request{Prompt: "p"})
		if !errors.Is(err, want) {
			t.Errorf("%s: %v", name, err)
		}
	}
	_, err := Parse([]byte(`{"type":"result","is_error":true,"api_error_status":429,"result":"slow down"}`), 1, "")
	if !errors.Is(err, llm.ErrRateLimit) {
		t.Errorf("429: %v", err)
	}
	_, err = Parse([]byte(`{"type":"result","subtype":"error_max_turns","is_error":true,"errors":["Reached maximum number of turns (1)"]}`), 1, "")
	if !errors.Is(err, llm.ErrFailed) || !strings.Contains(err.Error(), "maximum number of turns") {
		t.Errorf("max turns: %v", err)
	}
	_, err = Parse([]byte("garbage"), 127, "claude: not found")
	if !errors.Is(err, llm.ErrFailed) || !strings.Contains(err.Error(), "exited 127") || !strings.Contains(err.Error(), "not found") {
		t.Errorf("garbage: %v", err)
	}
}
