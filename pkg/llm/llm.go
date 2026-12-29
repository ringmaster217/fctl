// Package llm makes single model calls outside an agent session: one turn,
// no tools, optionally answered as JSON that matches a schema. fctl uses it
// for preflight (fctl auth check) in M1 and for blueprint routing in M2.
//
// Each harness has a backend (pkg/llm/claudecode, pkg/llm/copilot), run in a
// utility container with the run's token, so model calls use the same seat
// and the same sign-in as the agent.
package llm

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/santhosh-tekuri/jsonschema/v6"

	"github.com/ringmaster217/fctl/pkg/events"
)

// Request is one model call.
type Request struct {
	System string
	Prompt string
	Model  string          // "" for the backend's default
	Schema json.RawMessage // a JSON schema the answer must match; nil for a text answer
}

// Response is the answer.
type Response struct {
	Text  string          // the answer text (with a schema, the JSON as text)
	JSON  json.RawMessage // the answer, when the request had a schema
	Usage events.Usage
	Cost  float64 // USD; the same as Usage.CostUSD
}

// Completer makes model calls.
type Completer interface {
	Complete(ctx context.Context, req Request) (Response, error)
}

// Failure classes. Backends wrap one of them.
var (
	ErrAuth      = errors.New("authentication failed")
	ErrNetwork   = errors.New("could not reach the model API")
	ErrRateLimit = errors.New("rate limited")
	ErrBadAnswer = errors.New("the answer did not match the schema")
	ErrFailed    = errors.New("model call failed")
)

// Schema is a compiled request schema.
type Schema struct{ s *jsonschema.Schema }

// CompileSchema compiles a request schema. Remote references are refused.
func CompileSchema(raw json.RawMessage) (*Schema, error) {
	doc, err := jsonschema.UnmarshalJSON(bytes.NewReader(raw))
	if err != nil {
		return nil, fmt.Errorf("schema is not JSON: %w", err)
	}
	c := jsonschema.NewCompiler()
	c.DefaultDraft(jsonschema.Draft2020)
	c.UseLoader(denyLoader{})
	const url = "https://fctl.local/llm/request.schema.json"
	if err := c.AddResource(url, doc); err != nil {
		return nil, err
	}
	s, err := c.Compile(url)
	if err != nil {
		return nil, err
	}
	return &Schema{s}, nil
}

// Validate checks an answer against the schema.
func (s *Schema) Validate(answer json.RawMessage) error {
	if len(answer) == 0 {
		return fmt.Errorf("%w: no JSON answer", ErrBadAnswer)
	}
	v, err := jsonschema.UnmarshalJSON(bytes.NewReader(answer))
	if err != nil {
		return fmt.Errorf("%w: not JSON: %w", ErrBadAnswer, err)
	}
	if err := s.s.Validate(v); err != nil {
		return fmt.Errorf("%w: %w", ErrBadAnswer, err)
	}
	return nil
}

type denyLoader struct{}

func (denyLoader) Load(url string) (any, error) {
	return nil, fmt.Errorf("schema references %s, which fctl does not fetch", url)
}

// CompleteChecked calls once and, when the request has a schema and the
// answer does not match it, once more. call does one attempt.
func CompleteChecked(ctx context.Context, req Request, call func(context.Context, Request) (Response, error)) (Response, error) {
	var sch *Schema
	if req.Schema != nil {
		var err error
		if sch, err = CompileSchema(req.Schema); err != nil {
			return Response{}, fmt.Errorf("request schema: %w", err)
		}
	}
	var total events.Usage
	var lastErr error
	for range 2 {
		res, err := call(ctx, req)
		total = total.Add(res.Usage)
		if err != nil {
			return withUsage(res, total), err
		}
		if sch == nil {
			return withUsage(res, total), nil
		}
		if lastErr = sch.Validate(res.JSON); lastErr == nil {
			return withUsage(res, total), nil
		}
	}
	return withUsage(Response{}, total), lastErr
}

func withUsage(r Response, u events.Usage) Response {
	r.Usage = u
	r.Cost = u.CostUSD
	return r
}
