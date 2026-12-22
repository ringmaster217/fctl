package claudecode

import (
	"bufio"
	"encoding/json"
	"io"
	"slices"
	"strings"

	"github.com/ringmaster217/fctl/pkg/events"
	"github.com/ringmaster217/fctl/pkg/harness"
)

// maxLine is the longest stream-json line accepted (tool results can be big).
const maxLine = 32 << 20

// message is the subset of a stream-json line fctl reads. Every line is also
// kept raw in the transcript, so unknown fields and types are never lost.
type message struct {
	Type      string         `json:"type"`
	Subtype   string         `json:"subtype"`
	SessionID string         `json:"session_id"`
	Message   *apiMessage    `json:"message"`
	Error     string         `json:"error"` // assistant error lines and api_retry: "authentication_failed", "rate_limit", ...
	Status    int            `json:"api_error_status"`
	RateLimit *rateLimitInfo `json:"rate_limit_info"`
	ErrStatus int            `json:"error_status"` // api_retry
	Result    *string        `json:"result"`
	IsError   bool           `json:"is_error"`
	NumTurns  int            `json:"num_turns"`
	CostUSD   float64        `json:"total_cost_usd"`
	Usage     *apiUsage      `json:"usage"`
	Errors    []string       `json:"errors"`
	Terminal  string         `json:"terminal_reason"`
	Startup   string         `json:"startup_failure_reason"`
}

type apiMessage struct {
	ID      string         `json:"id"`
	Role    string         `json:"role"`
	Content []contentBlock `json:"content"`
	Usage   *apiUsage      `json:"usage"`
}

type contentBlock struct {
	Type      string          `json:"type"`
	Text      string          `json:"text"`
	ID        string          `json:"id"`
	Name      string          `json:"name"`
	Input     json.RawMessage `json:"input"`
	ToolUseID string          `json:"tool_use_id"`
	Content   json.RawMessage `json:"content"`
	IsError   bool            `json:"is_error"`
}

type apiUsage struct {
	InputTokens              int64 `json:"input_tokens"`
	OutputTokens             int64 `json:"output_tokens"`
	CacheReadInputTokens     int64 `json:"cache_read_input_tokens"`
	CacheCreationInputTokens int64 `json:"cache_creation_input_tokens"`
}

func (u *apiUsage) usage() events.Usage {
	if u == nil {
		return events.Usage{}
	}
	return events.Usage{InputTokens: u.InputTokens, OutputTokens: u.OutputTokens, CacheReadTokens: u.CacheReadInputTokens, CacheWriteTokens: u.CacheCreationInputTokens}
}

type rateLimitInfo struct {
	Status string `json:"status"`
}

// parser maps stream-json lines to harness events and remembers what it
// needs for the final result and failure classification.
type parser struct {
	transcript io.Writer
	emit       func(harness.Event)

	sessionID  string
	gotResult  bool
	res        harness.Result
	usageByMsg map[string]events.Usage
	msgOrder   []string
	tools      map[string]string // tool_use id -> name
	lastText   string
	turns      int
	authErr    bool
	rateErr    bool
	errText    string
	resumeGone bool // the result says --resume found no session
}

func newParser(transcript io.Writer, emit func(harness.Event)) *parser {
	return &parser{transcript: transcript, emit: emit, usageByMsg: map[string]events.Usage{}, tools: map[string]string{}}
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
	var m message
	if err := json.Unmarshal(b, &m); err != nil {
		return // not JSON: kept raw in the transcript only
	}
	if m.SessionID != "" {
		p.sessionID = m.SessionID
	}
	switch m.Type {
	case "system":
		switch m.Subtype {
		case "init":
			p.emit(harness.Event{Kind: harness.EventInit, SessionID: m.SessionID})
		case "api_retry":
			p.noteError(m.Error, m.ErrStatus, "")
		}
	case "assistant":
		p.assistant(m)
	case "user":
		p.user(m)
	case "rate_limit_event":
		if m.RateLimit != nil && m.RateLimit.Status == "rejected" {
			p.rateErr = true
		}
	case "result":
		p.resultLine(m)
	}
	// Anything else (stream_event, new types) stays in the transcript only.
}

func (p *parser) noteError(kind string, status int, text string) {
	switch {
	case kind == "authentication_failed" || kind == "oauth_org_not_allowed" || status == 401 || status == 403:
		p.authErr = true
	case kind == "rate_limit" || status == 429:
		p.rateErr = true
	}
	if text != "" {
		p.errText = text
	}
}

func (p *parser) assistant(m message) {
	if m.Message == nil {
		return
	}
	if m.Error != "" {
		p.noteError(m.Error, m.Status, firstText(m.Message.Content))
	}
	for _, c := range m.Message.Content {
		switch c.Type {
		case "text":
			if strings.TrimSpace(c.Text) != "" {
				p.lastText = c.Text
				p.emit(harness.Event{Kind: harness.EventMessage, SessionID: p.sessionID, Role: "assistant", Text: c.Text})
			}
		case "tool_use":
			p.tools[c.ID] = c.Name
			p.emit(harness.Event{Kind: harness.EventToolStarted, SessionID: p.sessionID, Tool: harness.ToolCall{ID: c.ID, Name: c.Name, Input: summarizeInput(c.Input)}})
		}
	}
	if m.Message.Usage != nil && m.Message.ID != "" && m.Status == 0 {
		if _, seen := p.usageByMsg[m.Message.ID]; !seen {
			p.msgOrder = append(p.msgOrder, m.Message.ID)
			p.turns++
		}
		// Every line of one API message repeats its usage: keep the latest.
		p.usageByMsg[m.Message.ID] = m.Message.Usage.usage()
		p.emit(harness.Event{Kind: harness.EventUsage, SessionID: p.sessionID, Usage: p.total(), Turns: p.turns})
	}
}

func (p *parser) total() events.Usage {
	var u events.Usage
	for _, id := range p.msgOrder {
		u = u.Add(p.usageByMsg[id])
	}
	return u
}

func (p *parser) user(m message) {
	if m.Message == nil {
		return
	}
	for _, c := range m.Message.Content {
		if c.Type != "tool_result" {
			continue
		}
		p.emit(harness.Event{Kind: harness.EventToolFinished, SessionID: p.sessionID, Tool: harness.ToolCall{
			ID: c.ToolUseID, Name: p.tools[c.ToolUseID], Output: summarizeContent(c.Content), IsError: c.IsError,
		}})
	}
}

func (p *parser) resultLine(m message) {
	p.gotResult = true
	if m.Startup == "resume_target_not_found" || (m.NumTurns == 0 && slices.ContainsFunc(m.Errors, isResumeNotFound)) {
		p.resumeGone = true
	}
	u := m.Usage.usage()
	u.CostUSD = m.CostUSD
	p.res = harness.Result{SessionID: m.SessionID, Turns: m.NumTurns, Usage: u, IsError: m.IsError}
	if m.Result != nil {
		p.res.FinalMessage = *m.Result
	}
	if m.IsError {
		text := p.res.FinalMessage
		if len(m.Errors) > 0 {
			text = strings.Join(m.Errors, "; ")
		}
		if text == "" {
			text = m.Subtype
		}
		p.noteError("", m.Status, text)
		if p.errText == "" {
			p.errText = text
		}
	}
	p.emit(harness.Event{Kind: harness.EventUsage, SessionID: p.sessionID, Usage: u, Turns: m.NumTurns})
}

func (p *parser) result() harness.Result {
	if p.gotResult {
		if p.res.SessionID == "" {
			p.res.SessionID = p.sessionID
		}
		return p.res
	}
	return harness.Result{SessionID: p.sessionID, FinalMessage: p.lastText, Usage: p.total(), Turns: p.turns}
}

// isResumeNotFound matches Claude Code's error for a --resume session it
// cannot find (2.1.353: "No conversation found with session ID: <id>").
func isResumeNotFound(s string) bool {
	return strings.HasPrefix(s, "No conversation found with session ID")
}

func (p *parser) authFailed() bool  { return p.authErr }
func (p *parser) rateLimited() bool { return p.rateErr && !p.authErr }

func (p *parser) errorText() string {
	if p.errText != "" {
		return p.errText
	}
	return "no details"
}

func firstText(cs []contentBlock) string {
	for _, c := range cs {
		if c.Type == "text" && c.Text != "" {
			return c.Text
		}
	}
	return ""
}

const summaryLen = 200

func truncate(s string) string {
	s = strings.TrimSpace(s)
	if len(s) <= summaryLen {
		return s
	}
	return s[:summaryLen] + "…"
}

// summarizeInput returns the part of a tool's input a person wants to see.
func summarizeInput(raw json.RawMessage) string {
	var m map[string]any
	if json.Unmarshal(raw, &m) == nil {
		for _, k := range []string{"command", "file_path", "path", "pattern", "url", "query", "description", "prompt"} {
			if v, ok := m[k].(string); ok && v != "" {
				return truncate(v)
			}
		}
	}
	return truncate(string(raw))
}

// summarizeContent returns a tool result's text, shortened.
func summarizeContent(raw json.RawMessage) string {
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return truncate(s)
	}
	var blocks []contentBlock
	if json.Unmarshal(raw, &blocks) == nil {
		var parts []string
		for _, b := range blocks {
			if b.Type == "text" {
				parts = append(parts, b.Text)
			}
		}
		return truncate(strings.Join(parts, "\n"))
	}
	return truncate(string(raw))
}
