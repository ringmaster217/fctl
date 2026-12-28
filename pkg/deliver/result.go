package deliver

import (
	"bytes"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"

	"github.com/santhosh-tekuri/jsonschema/v6"

	"github.com/ringmaster217/fctl/pkg/events"
)

// ResultPath is where the agent writes its result, inside the sandbox.
const ResultPath = "/factory/out/result.json"

// MaxResultSize bounds result.json; a larger file is treated as invalid.
const MaxResultSize = 1 << 20

//go:embed result.schema.json
var resultSchema []byte

// ResultSchema returns a copy of result.json's JSON schema.
func ResultSchema() []byte { return bytes.Clone(resultSchema) }

// Result is result.json.
type Result struct {
	Summary   string            `json:"summary"`
	Artifacts map[string]string `json:"artifacts,omitempty"`
	PR        *PRText           `json:"pr,omitempty"`
	Questions []events.Question `json:"questions,omitempty"`
}

// PRText is the pull request an agent proposes.
type PRText struct {
	Title string `json:"title"`
	Body  string `json:"body,omitempty"`
}

// Where a run's result came from (events.ResultData.Source).
const (
	FromResultFile   = "result.json"
	FromFinalMessage = "final-message"
)

// Instruction is appended to every task prompt. It asks the agent to finish
// by writing result.json and says what fctl does with it.
const Instruction = `When you are done, write a JSON object to ` + ResultPath + ` (create the directory if needed) with these keys:

- "summary" (required): what you did or found. Keep it brief unless the stage asks for more. If the task is a question, put the full answer here.
- "artifacts" (optional): named outputs the task asked for, as an object of strings (a short value, or a path under /workspace).
- "questions" (optional): only when you need a person to decide something: a list of {"question": "...", "context": "...", "options": ["..."], "recommendation": "..."}. The person may see nothing but what you write, not the workspace or your files, so make each question stand alone: say what it is about, why it matters, and what each option would mean.
- "pr" (optional): {"title": "...", "body": "..."} for the pull request, when you changed code. Write the title as a short imperative sentence and the body in Markdown, explaining what changed and why.

Commit your changes on the current branch with clear messages; anything left uncommitted is committed for you. Do not push and do not open pull requests: fctl delivers your work after you finish.`

var (
	schemaOnce sync.Once
	schema     *jsonschema.Schema
	schemaErr  error
)

func compiled() (*jsonschema.Schema, error) {
	schemaOnce.Do(func() {
		doc, err := jsonschema.UnmarshalJSON(bytes.NewReader(resultSchema))
		if err != nil {
			schemaErr = err
			return
		}
		c := jsonschema.NewCompiler()
		c.DefaultDraft(jsonschema.Draft2020)
		const url = "https://fctl.local/schemas/result.schema.json"
		if err := c.AddResource(url, doc); err != nil {
			schemaErr = err
			return
		}
		schema, schemaErr = c.Compile(url)
	})
	return schema, schemaErr
}

// ParseResult reads and validates result.json.
func ParseResult(data []byte) (Result, error) {
	if len(data) > MaxResultSize {
		return Result{}, fmt.Errorf("result.json is %d bytes, more than the %d allowed", len(data), MaxResultSize)
	}
	sch, err := compiled()
	if err != nil {
		return Result{}, fmt.Errorf("result schema: %w", err)
	}
	doc, err := jsonschema.UnmarshalJSON(bytes.NewReader(data))
	if err != nil {
		return Result{}, fmt.Errorf("result.json is not JSON: %w", err)
	}
	if err := sch.Validate(doc); err != nil {
		var ve *jsonschema.ValidationError
		if errors.As(err, &ve) {
			return Result{}, fmt.Errorf("result.json does not match the contract: %s", firstLeaf(ve))
		}
		return Result{}, fmt.Errorf("result.json does not match the contract: %w", err)
	}
	var r Result
	if err := json.Unmarshal(data, &r); err != nil {
		return Result{}, fmt.Errorf("result.json: %w", err)
	}
	r.Summary = strings.TrimSpace(r.Summary)
	if r.PR != nil {
		r.PR.Title = strings.TrimSpace(r.PR.Title)
	}
	return r, nil
}

// firstLeaf returns the most specific validation message, with its location.
func firstLeaf(ve *jsonschema.ValidationError) string {
	for len(ve.Causes) > 0 {
		ve = ve.Causes[0]
	}
	return strings.TrimSpace(ve.Error())
}

// Collected is the result fctl uses, and where it came from.
type Collected struct {
	Result Result
	Source string // FromResultFile or FromFinalMessage
	Note   string // why result.json was not used; "" when it was
}

// Collect picks the run's result: result.json when the agent wrote a valid
// one, or else the final assistant message. readErr is the error from
// copying result.json out (any error counts as missing).
func Collect(data []byte, readErr error, finalMessage string) Collected {
	var note string
	switch {
	case readErr != nil:
		note = "the agent did not write " + ResultPath
	default:
		r, err := ParseResult(data)
		if err == nil {
			return Collected{Result: r, Source: FromResultFile}
		}
		note = err.Error()
	}
	return Collected{
		Result: Result{Summary: strings.TrimSpace(finalMessage)},
		Source: FromFinalMessage,
		Note:   note + "; the summary is the agent's final message",
	}
}
