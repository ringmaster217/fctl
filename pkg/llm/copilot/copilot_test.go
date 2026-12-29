package copilot

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"slices"
	"strings"
	"testing"

	hcp "github.com/ringmaster217/fctl/pkg/harness/copilot"
	"github.com/ringmaster217/fctl/pkg/llm"
)

func recorded(t *testing.T, name string) []byte {
	t.Helper()
	b, err := os.ReadFile("testdata/" + hcp.Version + "/" + name)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// TestParse reads output recorded from the pinned Copilot CLI.
func TestParse(t *testing.T) {
	u, err := hcp.ParseUsage(recorded(t, "usage.json"))
	if err != nil || u.InputTokens+u.CacheReadTokens+u.CacheWriteTokens == 0 || u.OutputTokens == 0 || u.CostUSD <= 0 {
		t.Fatalf("usage %+v, %v", u, err)
	}

	res, err := Parse(recorded(t, "plain.jsonl"), u, 0, "", false)
	if err != nil || res.Text != "ok" || res.JSON != nil || res.Usage != u || res.Cost != u.CostUSD {
		t.Fatalf("plain: %+v, %v", res, err)
	}
	res, err = Parse(recorded(t, "schema.jsonl"), u, 0, "", true)
	if err != nil || string(res.JSON) != `{"label":"bug"}` {
		t.Fatalf("schema: %+v, %v", res, err)
	}

	for name, want := range map[string]error{"auth": llm.ErrAuth, "network": llm.ErrNetwork} {
		_, err := Parse(recorded(t, name+".jsonl"), u, 1, string(recorded(t, name+".stderr")), false)
		if !errors.Is(err, want) || strings.Count(err.Error(), want.Error()) != 1 {
			t.Errorf("%s: %v", name, err)
		}
	}
	if _, err := Parse(nil, u, 2, "boom", false); !errors.Is(err, llm.ErrFailed) || !strings.Contains(err.Error(), "boom") {
		t.Errorf("crash: %v", err)
	}
}

func TestFindJSON(t *testing.T) {
	for in, want := range map[string]string{
		`{"a": 1}`:                             `{"a":1}`,
		"```json\n{\"a\": \"}\"}\n```":         `{"a":"}"}`,
		"Here it is: {\"a\": [1, {}]}. Done.":  `{"a":[1,{}]}`,
		"See [note]. The answer: {\"a\":true}": `{"a":true}`,
		"no JSON":                              "",
		"{broken":                              "",
	} {
		if got := string(findJSON(in)); got != want {
			t.Errorf("findJSON(%q) = %q, want %q", in, got, want)
		}
	}
}

// TestArgs: no tool is offered and none may run; a named model passes
// through unchanged.
func TestArgs(t *testing.T) {
	args := Args("/bin/copilot", llm.Request{Model: "some-model-1"})
	for _, want := range []string{"--available-tools=", "--disable-builtin-mcps", "some-model-1"} {
		if !slices.Contains(args, want) {
			t.Errorf("%v lacks %s", args, want)
		}
	}
	for _, a := range args {
		if strings.HasPrefix(a, "--allow") {
			t.Errorf("%v grants permission", args)
		}
	}
	if !slices.Contains(Args("copilot", llm.Request{}), DefaultModel) {
		t.Error("no default model")
	}
	p := Prompt(llm.Request{Prompt: "Pick.", Schema: json.RawMessage(`{"type":"object"}`)})
	if !strings.HasPrefix(p, "Pick.") || !strings.Contains(p, `{"type":"object"}`) {
		t.Errorf("prompt %q", p)
	}
}

func TestStartNeedsToken(t *testing.T) {
	if _, err := Start(context.Background(), nil, Options{}); !errors.Is(err, llm.ErrAuth) {
		t.Errorf("err = %v", err)
	}
}
