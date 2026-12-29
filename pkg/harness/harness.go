package harness

import (
	"context"
	"errors"
	"io"

	"github.com/ringmaster217/fctl/pkg/events"
	"github.com/ringmaster217/fctl/pkg/sandbox"
)

// The harness types. ClaudeCode matches the schema's example name.
const (
	ClaudeCode = "claude-code"
	Copilot    = "copilot" // GitHub Copilot CLI
)

// Default is the harness that runs a bare model: "model: X" means Default running X (SPEC §4).
const Default = ClaudeCode

// MCPServer is one effective MCP server.
type MCPServer struct {
	Name    string
	Command string
	Args    []string
	Env     map[string]string
	URL     string
	Headers map[string]string
}

// SkillDir is one skill directory: its name and every file in it, with paths
// relative to the skill's directory (SKILL.md and anything beside it).
type SkillDir struct {
	Name  string
	Files []sandbox.File
}

// SessionRequest is one agent session.
type SessionRequest struct {
	SystemPrompt string // worker.md body
	Prompt       string // task, stage prompt, inputs
	Model        string // "" for the harness default
	Reasoning    string // harness.reasoningLevel, if set
	MCPServers   []MCPServer
	Skills       []SkillDir // worker skills already shadow factory skills
	ResumeID     string     // continue a previous session
	WorkDir      string
	// Env is added to the harness process: the worker's secrets and the git
	// commit identity.
	Env map[string]string
	// Credential is the harness's own sign-in token (Claude Code: the
	// setup-token). Adapters pass it only to the harness process and never
	// log it.
	Credential string
	// Transcript receives the raw harness stream. The caller wraps it in a
	// redactor.
	Transcript io.Writer
}

// EventKind is the kind of a harness event.
type EventKind string

// The harness event kinds.
const (
	EventInit         EventKind = "init" // the session started; SessionID is set
	EventMessage      EventKind = "message"
	EventToolStarted  EventKind = "tool_started"
	EventToolFinished EventKind = "tool_finished"
	EventUsage        EventKind = "usage" // Usage is the session's total so far
)

// Event is something the agent did.
type Event struct {
	Kind      EventKind
	SessionID string
	Role      string // message: assistant, user or system
	Text      string // message text
	Tool      ToolCall
	Usage     events.Usage
	Turns     int
}

// ToolCall describes a tool call.
type ToolCall struct {
	ID      string
	Name    string
	Input   string // short summary
	Output  string // short summary
	IsError bool
}

// Result is how a session ended.
type Result struct {
	FinalMessage string
	SessionID    string
	Turns        int
	Usage        events.Usage
	IsError      bool // the harness reported the task as failed
}

// Session is a running agent session.
type Session interface {
	// Events delivers what the agent does, in order. It is closed when the
	// session ends, before Wait returns.
	Events() <-chan Event
	// Wait blocks until the session ends.
	Wait() (Result, error)
}

// Harness runs agent sessions.
type Harness interface {
	// Type returns the harness.type this adapter implements.
	Type() string
	// Prepare makes the harness available to agent containers (for Claude
	// Code: installs the pinned binary into the tools volume) and returns
	// what those containers need.
	Prepare(ctx context.Context, b sandbox.Backend, platform string) (Install, error)
	// Start runs one agent session inside the sandbox and streams events.
	Start(ctx context.Context, sb sandbox.Sandbox, req SessionRequest) (Session, error)
}

// Install is what an agent container needs for a harness.
type Install struct {
	Mounts []sandbox.Mount   // such as the read-only tools volume
	Env    map[string]string // container environment
	Binary string            // path checked by the image preflight; "" to skip
}

// Failure classes. Adapters wrap one of these so the engine and the CLI can
// explain a failed session without knowing the harness.
var (
	ErrAuth      = errors.New("the harness could not sign in")
	ErrRateLimit = errors.New("the harness hit a rate limit")
	ErrNoResult  = errors.New("the harness exited without a result")
	ErrTimeout   = errors.New("the harness did not finish in time")
	ErrFailed    = errors.New("the harness reported a failure")
	// ErrResumeFailed is a session that could not continue ResumeID: the
	// harness has no such session (its state is gone). Nothing ran, so the
	// engine can start a fresh session instead.
	ErrResumeFailed = errors.New("the harness could not resume the session")
)
