package copilot

import (
	"bufio"
	"encoding/json"
	"io"
	"strings"

	"github.com/ringmaster217/fctl/pkg/events"
	"github.com/ringmaster217/fctl/pkg/harness"
)

// maxLine is the longest JSONL line accepted (tool results can be big).
const maxLine = 32 << 20

// line is the subset of an --output-format json line fctl reads. Every line
// is also kept raw in the transcript. The package's
// schemas/session-events.schema.json describes them all.
type line struct {
	Type string `json:"type"`
	// AgentID is set on a subagent's events.
	AgentID string `json:"agentId"`
	Data    data   `json:"data"`
	// SessionID and ExitCode are top-level on the last line, "result".
	SessionID string `json:"sessionId"`
	ExitCode  int    `json:"exitCode"`
}

type data struct {
	SessionID string `json:"sessionId"` // session.start

	Content string `json:"content"` // assistant.message

	ToolCallID string          `json:"toolCallId"` // tool.execution_*
	ToolName   string          `json:"toolName"`
	Arguments  json.RawMessage `json:"arguments"`
	Success    *bool           `json:"success"`
	Result     *struct {
		Content string `json:"content"`
	} `json:"result"`
	Error json.RawMessage `json:"error"` // {"message","code"} on a failed tool

	ErrorType  string `json:"errorType"` // session.error
	Message    string `json:"message"`
	StatusCode int    `json:"statusCode"`
}

// parser maps JSONL lines to harness events and remembers what it needs for
// the final result and failure classification.
type parser struct {
	transcript io.Writer
	emit       func(harness.Event)

	// sessionID is preset when a session is resumed, whose stream does not
	// name it until the end.
	sessionID string
	started   bool
	gotResult bool
	exitCode  int
	lastText  string
	turns     int
	tools     map[string]string // toolCallId -> name
	errType   string
	errStatus int
	errText   string
}

func newParser(sessionID string, transcript io.Writer, emit func(harness.Event)) *parser {
	return &parser{sessionID: sessionID, transcript: transcript, emit: emit, tools: map[string]string{}}
}

// run reads the stream until EOF.
func (p *parser) run(r io.Reader) error {
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 64<<10), maxLine)
	for sc.Scan() {
		p.line(sc.Bytes())
	}
	return sc.Err()
}

func (p *parser) line(b []byte) {
	if len(strings.TrimSpace(string(b))) == 0 {
		return
	}
	if p.transcript != nil {
		_, _ = p.transcript.Write(append(append([]byte{}, b...), '\n'))
	}
	var l line
	if err := json.Unmarshal(b, &l); err != nil {
		return // not JSON, or a field of another shape: transcript only
	}
	d := l.Data
	switch l.Type {
	case "session.start", "session.resume":
		if d.SessionID != "" {
			p.sessionID = d.SessionID
		}
		if !p.started {
			p.started = true
			p.emit(harness.Event{Kind: harness.EventInit, SessionID: p.sessionID})
		}
	case "assistant.turn_start":
		if l.AgentID == "" {
			p.turns++
		}
	case "assistant.message":
		// A subagent's text is not the session's answer.
		if l.AgentID == "" && strings.TrimSpace(d.Content) != "" {
			p.lastText = d.Content
			p.emit(harness.Event{Kind: harness.EventMessage, SessionID: p.sessionID, Role: "assistant", Text: d.Content})
		}
	case "tool.execution_start":
		p.tools[d.ToolCallID] = d.ToolName
		p.emit(harness.Event{Kind: harness.EventToolStarted, SessionID: p.sessionID, Tool: harness.ToolCall{
			ID: d.ToolCallID, Name: d.ToolName, Input: harness.InputSummary(d.Arguments),
		}})
	case "tool.execution_complete":
		failed := d.Success != nil && !*d.Success
		out := ""
		if d.Result != nil {
			out = d.Result.Content
		}
		if out == "" && failed {
			out = errorMessage(d.Error)
		}
		p.emit(harness.Event{Kind: harness.EventToolFinished, SessionID: p.sessionID, Tool: harness.ToolCall{
			ID: d.ToolCallID, Name: p.tools[d.ToolCallID], Output: harness.Summary(out), IsError: failed,
		}})
	case "session.error":
		p.errType, p.errStatus, p.errText = d.ErrorType, d.StatusCode, d.Message
	case "result":
		p.gotResult, p.exitCode = true, l.ExitCode
		if l.SessionID != "" {
			p.sessionID = l.SessionID
		}
	}
	// Anything else (deltas, state changes, new types) stays in the
	// transcript only.
}

func errorMessage(raw json.RawMessage) string {
	var e struct {
		Message string `json:"message"`
	}
	if json.Unmarshal(raw, &e) == nil {
		return e.Message
	}
	return ""
}

func (p *parser) result() harness.Result {
	return harness.Result{SessionID: p.sessionID, FinalMessage: p.lastText, Turns: p.turns,
		IsError: p.gotResult && p.exitCode != 0}
}

// usdPerCredit is GitHub's price of one AI credit
// (https://docs.github.com/copilot/concepts/billing).
const usdPerCredit = 0.01

// accounting is a session's totals so far, as --usage-output-file writes
// them and as session.shutdown keeps them in the session's events.jsonl.
type accounting struct {
	TotalNanoAIU float64 `json:"totalNanoAiu"`
	// Status is "complete" when every call reported its credits, else
	// "partial" or "unavailable". A session with no calls has none.
	Status       string `json:"aiCreditsStatus"`
	ModelMetrics map[string]struct {
		Usage struct {
			InputTokens      int64 `json:"inputTokens"` // includes the cache's
			OutputTokens     int64 `json:"outputTokens"`
			CacheReadTokens  int64 `json:"cacheReadTokens"`
			CacheWriteTokens int64 `json:"cacheWriteTokens"`
		} `json:"usage"`
	} `json:"modelMetrics"`
}

func (a accounting) usage() events.Usage {
	var u events.Usage
	for _, m := range a.ModelMetrics {
		u = u.Add(events.Usage{
			InputTokens:     max(0, m.Usage.InputTokens-m.Usage.CacheReadTokens-m.Usage.CacheWriteTokens),
			OutputTokens:    m.Usage.OutputTokens,
			CacheReadTokens: m.Usage.CacheReadTokens, CacheWriteTokens: m.Usage.CacheWriteTokens,
		})
	}
	u.CostUSD = a.TotalNanoAIU / 1e9 * usdPerCredit
	u.CostUnknown = a.Status != "complete" && (len(a.ModelMetrics) > 0 || a.TotalNanoAIU > 0)
	return u
}

// since is what total adds to base, the totals a resumed session started
// with.
func since(total, base events.Usage) events.Usage {
	return events.Usage{
		InputTokens:      max(0, total.InputTokens-base.InputTokens),
		OutputTokens:     max(0, total.OutputTokens-base.OutputTokens),
		CacheReadTokens:  max(0, total.CacheReadTokens-base.CacheReadTokens),
		CacheWriteTokens: max(0, total.CacheWriteTokens-base.CacheWriteTokens),
		CostUSD:          max(0, total.CostUSD-base.CostUSD),
		CostUnknown:      total.CostUnknown,
	}
}

// ParseUsage reads a --usage-output-file: its session's totals.
func ParseUsage(b []byte) (events.Usage, error) {
	var a accounting
	if err := json.Unmarshal(b, &a); err != nil {
		return events.Usage{}, err
	}
	return a.usage(), nil
}

// parseShutdown reads the totals in a session.shutdown line; zero for "".
func parseShutdown(b []byte) events.Usage {
	var l struct {
		Data struct {
			Snapshot accounting `json:"accountingSnapshot"`
		} `json:"data"`
	}
	if json.Unmarshal(b, &l) != nil {
		return events.Usage{}
	}
	return l.Data.Snapshot.usage()
}
