// Package events defines the typed events a run publishes and the bus that
// delivers them. The engine never writes to the terminal: it publishes events,
// and the store, the CLI's live view and (later) a streaming API subscribe.
//
// The JSON encoding is versioned ("v": 1) and stable, because the store saves
// every event and M2 replays the log to rebuild a run.
package events

import (
	"encoding/json"
	"fmt"
	"time"
)

// Version is the JSON encoding version written in every event's "v".
const Version = 1

// Type is an event's stable type string. Never rename one: stored logs carry it.
type Type string

// The event types.
const (
	RunStarted      Type = "run.started"
	RunFinished     Type = "run.finished"
	PhaseStarted    Type = "phase.started"
	PhaseFinished   Type = "phase.finished"
	PhaseFailed     Type = "phase.failed"
	SetupOutput     Type = "setup.output"
	HarnessMessage  Type = "harness.message"
	ToolStarted     Type = "harness.tool.started"
	ToolFinished    Type = "harness.tool.finished"
	UsageUpdated    Type = "harness.usage"
	ResultCollected Type = "result.collected"
	DeliveryDone    Type = "delivery.done"

	// Blueprint runs (M2). Every stage event names the stage, its scope path
	// and the attempt number.
	StageStarted   Type = "stage.started"
	StageFinished  Type = "stage.finished"
	StageFailed    Type = "stage.failed"
	StageSkipped   Type = "stage.skipped"
	ScopeEntered   Type = "scope.entered"
	ScopeExited    Type = "scope.exited"
	SessionResumed Type = "session.resumed"
	SessionHandoff Type = "session.handoff"
	RouteDecided   Type = "route.decided"
	GateEvaluated  Type = "gate.evaluated"
	GateOpened     Type = "gate.opened"
	GateAnswered   Type = "gate.answered"
	ScriptOutput   Type = "script.output"
	ScriptFinished Type = "script.finished"
	RunPaused      Type = "run.paused"
	RunResumed     Type = "run.resumed"
)

// Types returns every event type, in a fixed order.
func Types() []Type {
	return []Type{RunStarted, RunFinished, PhaseStarted, PhaseFinished, PhaseFailed, SetupOutput,
		HarnessMessage, ToolStarted, ToolFinished, UsageUpdated, ResultCollected, DeliveryDone,
		StageStarted, StageFinished, StageFailed, StageSkipped, ScopeEntered, ScopeExited,
		SessionResumed, SessionHandoff, RouteDecided, GateEvaluated, GateOpened, GateAnswered,
		ScriptOutput, ScriptFinished, RunPaused, RunResumed,
		ScoreStarted, ScoreRecorded, ScoreSkipped, ScoreFailed, BenchTrialStarted, BenchTrialFinished,
		EgressStarted, EgressDenied, DeliveryBlocked, IssueUpdated}
}

// Phase is one step of a single-worker run.
type Phase string

// The phases of a run, in order.
const (
	PhasePreflight Phase = "preflight"
	PhaseClone     Phase = "clone"
	PhaseSetup     Phase = "setup"
	PhaseAgent     Phase = "agent"
	PhaseCommit    Phase = "commit"
	PhaseDeliver   Phase = "deliver"
	// PhaseScore is the automatic scoring pass after a run (M3); it is not
	// one of Phases, which a run goes through.
	PhaseScore Phase = "score"
)

// Phases returns every phase in run order.
func Phases() []Phase {
	return []Phase{PhasePreflight, PhaseClone, PhaseSetup, PhaseAgent, PhaseCommit, PhaseDeliver}
}

// Event is one thing that happened in a run. Seq and Time are set by the bus.
type Event struct {
	Type  Type
	RunID string
	Seq   int64
	Time  time.Time
	Data  Data // its concrete type matches Type (see newData)
}

// Data is an event payload. Each payload type belongs to one or more event types.
type Data interface {
	// mapStrings returns a copy with f applied to every free-text field.
	mapStrings(f func(string) string) Data
}

// Usage is token use and cost so far. Cost is in US dollars as the harness
// reports it.
type Usage struct {
	InputTokens      int64   `json:"inputTokens"`
	OutputTokens     int64   `json:"outputTokens"`
	CacheReadTokens  int64   `json:"cacheReadTokens"`
	CacheWriteTokens int64   `json:"cacheWriteTokens"`
	CostUSD          float64 `json:"costUsd"`
	// CostUnknown is set when a call or session here reported no cost in USD:
	// CostUSD is then at most part of it, and is not shown.
	CostUnknown bool `json:"costUnknown,omitempty"`
}

// Total returns all tokens counted.
func (u Usage) Total() int64 {
	return u.InputTokens + u.OutputTokens + u.CacheReadTokens + u.CacheWriteTokens
}

// Add returns u plus v.
func (u Usage) Add(v Usage) Usage {
	return Usage{
		InputTokens:      u.InputTokens + v.InputTokens,
		OutputTokens:     u.OutputTokens + v.OutputTokens,
		CacheReadTokens:  u.CacheReadTokens + v.CacheReadTokens,
		CacheWriteTokens: u.CacheWriteTokens + v.CacheWriteTokens,
		CostUSD:          u.CostUSD + v.CostUSD,
		CostUnknown:      u.CostUnknown || v.CostUnknown,
	}
}

// IsZero reports that u records nothing: no tokens, no cost and no cost
// that went unreported.
func (u Usage) IsZero() bool { return u.Total() == 0 && u.CostUSD == 0 && !u.CostUnknown }

// CostText is the cost in USD with that many decimals, or "unknown".
func (u Usage) CostText(decimals int) string {
	if u.CostUnknown {
		return "unknown"
	}
	return fmt.Sprintf("$%.*f", decimals, u.CostUSD)
}

// RunStartedData is the payload of RunStarted.
type RunStartedData struct {
	Factory    string `json:"factory"`
	Worker     string `json:"worker"`
	Mode       string `json:"mode"`
	ModeSource string `json:"modeSource"`
	Task       string `json:"task"`
	// Blueprint is set when the run walks the factory's blueprint (rather
	// than running one worker).
	Blueprint bool `json:"blueprint,omitempty"`
}

func (d RunStartedData) mapStrings(f func(string) string) Data {
	d.Task = f(d.Task)
	return d
}

// RunFinishedData is the payload of RunFinished.
type RunFinishedData struct {
	Status string `json:"status"`           // succeeded, failed or cancelled
	Reason string `json:"reason,omitempty"` // short machine-readable cause, such as "interrupted"
	Error  string `json:"error,omitempty"`
	Usage  Usage  `json:"usage"`
}

func (d RunFinishedData) mapStrings(f func(string) string) Data {
	d.Error = f(d.Error)
	return d
}

// PhaseData is the payload of PhaseStarted, PhaseFinished and PhaseFailed.
type PhaseData struct {
	Phase Phase  `json:"phase"`
	Error string `json:"error,omitempty"` // PhaseFailed only
	Note  string `json:"note,omitempty"`  // such as "skipped: setup already done"
	// Attempt is the stage attempt the phase belongs to in a blueprint run;
	// 0 for run-level phases (preflight) and M1 logs.
	Attempt int `json:"attempt,omitempty"`
}

func (d PhaseData) mapStrings(f func(string) string) Data {
	d.Error, d.Note = f(d.Error), f(d.Note)
	return d
}

// OutputData is the payload of SetupOutput: one line a setup command printed.
type OutputData struct {
	Index   int    `json:"index"` // position of the command in setupCommands
	Command string `json:"command"`
	Stream  string `json:"stream"` // stdout or stderr
	Line    string `json:"line"`
	Attempt int    `json:"attempt,omitempty"`
}

func (d OutputData) mapStrings(f func(string) string) Data {
	d.Command, d.Line = f(d.Command), f(d.Line)
	return d
}

// MessageData is the payload of HarnessMessage.
type MessageData struct {
	Role    string `json:"role"` // assistant, user or system
	Text    string `json:"text"`
	Attempt int    `json:"attempt,omitempty"`
}

func (d MessageData) mapStrings(f func(string) string) Data {
	d.Text = f(d.Text)
	return d
}

// ToolData is the payload of ToolStarted and ToolFinished.
type ToolData struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Input   string `json:"input,omitempty"`  // ToolStarted: a short summary of the input
	Output  string `json:"output,omitempty"` // ToolFinished: a short summary of the output
	IsError bool   `json:"isError,omitempty"`
	Attempt int    `json:"attempt,omitempty"`
}

func (d ToolData) mapStrings(f func(string) string) Data {
	d.Input, d.Output = f(d.Input), f(d.Output)
	return d
}

// UsageData is the payload of UsageUpdated: the session's usage so far.
type UsageData struct {
	Usage   Usage `json:"usage"`
	Turns   int   `json:"turns,omitempty"`
	Attempt int   `json:"attempt,omitempty"`
}

func (d UsageData) mapStrings(func(string) string) Data { return d }

// ResultData is the payload of ResultCollected.
type ResultData struct {
	Summary string `json:"summary"`
	Source  string `json:"source"`         // "result.json" or "final-message"
	Note    string `json:"note,omitempty"` // why result.json was not used
	Attempt int    `json:"attempt,omitempty"`
}

func (d ResultData) mapStrings(f func(string) string) Data {
	d.Summary, d.Note = f(d.Summary), f(d.Note)
	return d
}

// DeliveryData is the payload of DeliveryDone.
type DeliveryData struct {
	Mode     string   `json:"mode"`
	Outcome  string   `json:"outcome"` // such as "opened", "pushed", "exported", "reported", "skipped: no changes"
	PRs      []string `json:"prs,omitempty"`
	Branches []string `json:"branches,omitempty"`
	PatchDir string   `json:"patchDir,omitempty"`
	// Blueprint runs deliver after a stage: the stage, its attempt, where the
	// mode came from, and a note (such as why a PR mode ended as a report).
	Stage      string `json:"stage,omitempty"`
	Attempt    int    `json:"attempt,omitempty"`
	ModeSource string `json:"modeSource,omitempty"`
	Error      string `json:"error,omitempty"`
	Note       string `json:"note,omitempty"`
}

func (d DeliveryData) mapStrings(f func(string) string) Data {
	d.Error, d.Note = f(d.Error), f(d.Note)
	return d
}

// newData returns a zero payload for t, or nil for an unknown type.
func newData(t Type) Data {
	switch t {
	case RunStarted:
		return &RunStartedData{}
	case RunFinished:
		return &RunFinishedData{}
	case PhaseStarted, PhaseFinished, PhaseFailed:
		return &PhaseData{}
	case SetupOutput:
		return &OutputData{}
	case HarnessMessage:
		return &MessageData{}
	case ToolStarted, ToolFinished:
		return &ToolData{}
	case UsageUpdated:
		return &UsageData{}
	case ResultCollected:
		return &ResultData{}
	case DeliveryDone:
		return &DeliveryData{}
	case StageStarted:
		return &StageStartedData{}
	case StageFinished:
		return &StageFinishedData{}
	case StageFailed:
		return &StageFailedData{}
	case StageSkipped:
		return &StageSkippedData{}
	case ScopeEntered, ScopeExited:
		return &ScopeData{}
	case SessionResumed, SessionHandoff:
		return &SessionData{}
	case RouteDecided:
		return &RouteData{}
	case GateEvaluated, GateOpened, GateAnswered:
		return &GateData{}
	case ScriptOutput:
		return &ScriptOutputData{}
	case ScriptFinished:
		return &ScriptData{}
	case RunPaused:
		return &RunPausedData{}
	case RunResumed:
		return &RunResumedData{}
	case ScoreStarted:
		return &ScorePassData{}
	case ScoreRecorded, ScoreSkipped, ScoreFailed:
		return &ScoreData{}
	case BenchTrialStarted, BenchTrialFinished:
		return &BenchTrialData{}
	case EgressStarted:
		return &EgressStartedData{}
	case EgressDenied:
		return &EgressDeniedData{}
	case DeliveryBlocked:
		return &DeliveryBlockedData{}
	case IssueUpdated:
		return &IssueData{}
	}
	return nil
}

// MapStrings returns a copy of e with f applied to every free-text field of
// its payload. The engine uses it to redact secrets before publishing.
func (e Event) MapStrings(f func(string) string) Event {
	if e.Data != nil {
		e.Data = e.Data.mapStrings(f)
	}
	return e
}

type envelope struct {
	V     int             `json:"v"`
	Type  Type            `json:"type"`
	RunID string          `json:"run"`
	Seq   int64           `json:"seq"`
	Time  time.Time       `json:"time"`
	Data  json.RawMessage `json:"data"`
}

// MarshalJSON writes {"v":1,"type":...,"run":...,"seq":...,"time":...,"data":{...}}.
func (e Event) MarshalJSON() ([]byte, error) {
	if newData(e.Type) == nil {
		return nil, fmt.Errorf("events: unknown event type %q", e.Type)
	}
	data := []byte("{}")
	if e.Data != nil {
		var err error
		if data, err = json.Marshal(e.Data); err != nil {
			return nil, err
		}
	}
	return json.Marshal(envelope{V: Version, Type: e.Type, RunID: e.RunID, Seq: e.Seq, Time: e.Time.UTC(), Data: data})
}

// UnmarshalJSON reads an event written by MarshalJSON. It refuses a newer
// encoding version and an unknown type.
func (e *Event) UnmarshalJSON(b []byte) error {
	var env envelope
	if err := json.Unmarshal(b, &env); err != nil {
		return err
	}
	if env.V < 1 || env.V > Version {
		return fmt.Errorf("events: unsupported event encoding version %d (this fctl reads up to %d)", env.V, Version)
	}
	d := newData(env.Type)
	if d == nil {
		return fmt.Errorf("events: unknown event type %q", env.Type)
	}
	if len(env.Data) > 0 && string(env.Data) != "null" {
		if err := json.Unmarshal(env.Data, d); err != nil {
			return fmt.Errorf("events: %s data: %w", env.Type, err)
		}
	}
	*e = Event{Type: env.Type, RunID: env.RunID, Seq: env.Seq, Time: env.Time, Data: deref(d)}
	return nil
}

// deref turns the pointer newData returned into the value type used everywhere else.
func deref(d Data) Data {
	switch v := d.(type) {
	case *RunStartedData:
		return *v
	case *RunFinishedData:
		return *v
	case *PhaseData:
		return *v
	case *OutputData:
		return *v
	case *MessageData:
		return *v
	case *ToolData:
		return *v
	case *UsageData:
		return *v
	case *ResultData:
		return *v
	case *DeliveryData:
		return *v
	case *StageStartedData:
		return *v
	case *StageFinishedData:
		return *v
	case *StageFailedData:
		return *v
	case *StageSkippedData:
		return *v
	case *ScopeData:
		return *v
	case *SessionData:
		return *v
	case *RouteData:
		return *v
	case *GateData:
		return *v
	case *ScriptOutputData:
		return *v
	case *ScriptData:
		return *v
	case *RunPausedData:
		return *v
	case *ScorePassData:
		return *v
	case *ScoreData:
		return *v
	case *BenchTrialData:
		return *v
	case *RunResumedData:
		return *v
	case *EgressStartedData:
		return *v
	case *EgressDeniedData:
		return *v
	case *DeliveryBlockedData:
		return *v
	case *IssueData:
		return *v
	}
	return d
}
