package llm

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/ringmaster217/fctl/pkg/events"
)

func TestSchemaValidate(t *testing.T) {
	s, err := CompileSchema(json.RawMessage(`{"type":"object","required":["a"]}`))
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Validate(json.RawMessage(`{"a":1}`)); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{``, `{}`, `nope`} {
		if err := s.Validate(json.RawMessage(bad)); !errors.Is(err, ErrBadAnswer) {
			t.Errorf("%q: %v", bad, err)
		}
	}
	if _, err := CompileSchema(json.RawMessage(`{`)); err == nil {
		t.Error("broken schema compiled")
	}
}

func TestCompleteCheckedPassesErrors(t *testing.T) {
	calls := 0
	_, err := CompleteChecked(context.Background(), Request{}, func(context.Context, Request) (Response, error) {
		calls++
		return Response{Usage: events.Usage{CostUSD: 1}}, ErrNetwork
	})
	if !errors.Is(err, ErrNetwork) || calls != 1 {
		t.Fatalf("%v after %d calls", err, calls)
	}
}
