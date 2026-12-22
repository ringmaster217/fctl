// Package store keeps run records, the event log and artifact files. The
// interface lets the hosted service swap in Postgres and object storage; the
// CLI uses the SQLite implementation in store/sqlite.
//
// Everything a store writes passes through the masker registered for the
// run (RegisterSecrets), so a secret value that reaches an event, a record
// field or an artifact is replaced before it touches disk. The engine also
// masks events before publishing them; the store's masking is the second
// line of defence.
package store

import (
	"context"
	"errors"
	"io"
	"regexp"
	"time"

	"github.com/ringmaster217/fctl/pkg/events"
	"github.com/ringmaster217/fctl/pkg/secrets"
)

// Status is a run's state.
type Status string

// The run statuses. M2 adds awaiting_gate.
const (
	StatusRunning   Status = "running"
	StatusSucceeded Status = "succeeded"
	StatusFailed    Status = "failed"
	StatusCancelled Status = "cancelled"
)

// Terminal reports whether s is a final status.
func (s Status) Terminal() bool {
	return s == StatusSucceeded || s == StatusFailed || s == StatusCancelled
}

// ReasonInterrupted is the Reason of a run found running with no live process.
const ReasonInterrupted = "interrupted"

// Base is the commit a repository was cloned at.
type Base struct {
	Repo   string `json:"repo"`   // owner/name
	Dir    string `json:"dir"`    // directory under /workspace
	Branch string `json:"branch"` // the branch the run started from
	SHA    string `json:"sha"`
	Work   string `json:"work"` // the branch the agent worked on
}

// Delivery is where a run's result went.
type Delivery struct {
	Outcome  string   `json:"outcome,omitempty"` // opened, pushed, exported, reported, skipped: no changes, failed
	PRs      []string `json:"prs,omitempty"`
	Branches []string `json:"branches,omitempty"` // pushed branches, kept even when opening the PR failed
	PatchDir string   `json:"patchDir,omitempty"`
	Report   string   `json:"report,omitempty"` // the summary, for report mode and the no-change case
	Note     string   `json:"note,omitempty"`   // such as why a PR mode ended as a report
	Changed  bool     `json:"changed"`          // whether any repository's HEAD moved from its base
}

// Run is a run record.
type Run struct {
	ID            string       `json:"id"`
	Factory       string       `json:"factory"`
	FactoryDir    string       `json:"factoryDir"`
	FactoryCommit string       `json:"factoryCommit,omitempty"`
	FactoryDirty  bool         `json:"factoryDirty"`
	Task          string       `json:"task"`
	TaskSource    string       `json:"taskSource"` // argument, file <path> or stdin
	Worker        string       `json:"worker"`
	Mode          string       `json:"mode"`
	ModeSource    string       `json:"modeSource"` // flag, worker, factory or default
	TargetPR      int          `json:"targetPr,omitempty"`
	Status        Status       `json:"status"`
	Reason        string       `json:"reason,omitempty"`
	Error         string       `json:"error,omitempty"`
	Phase         string       `json:"phase,omitempty"`
	StartedAt     time.Time    `json:"startedAt"`
	EndedAt       time.Time    `json:"endedAt,omitzero"`
	Usage         events.Usage `json:"usage"`
	Turns         int          `json:"turns,omitempty"`
	SessionID     string       `json:"sessionId,omitempty"`
	ResultSource  string       `json:"resultSource,omitempty"` // result.json or final-message
	ResultNote    string       `json:"resultNote,omitempty"`
	Bases         []Base       `json:"bases,omitempty"`
	Delivery      Delivery     `json:"delivery"`
	KeepSandbox   bool         `json:"keepSandbox,omitempty"`
}

// Duration returns how long the run took, or has taken so far.
func (r *Run) Duration(now time.Time) time.Duration {
	end := r.EndedAt
	if end.IsZero() {
		end = now
	}
	return end.Sub(r.StartedAt)
}

// Mask applies f to every free-text field.
func (r *Run) Mask(f func(string) string) {
	r.Task, r.Error, r.Reason = f(r.Task), f(r.Error), f(r.Reason)
	r.ResultNote = f(r.ResultNote)
	r.Delivery.Report, r.Delivery.Note = f(r.Delivery.Report), f(r.Delivery.Note)
}

// ListOptions filters ListRuns.
type ListOptions struct {
	Status []Status // any of these; empty means all
	Worker string
	Limit  int // 0 means no limit
}

// Artifact names. With several repositories, bundles and patches are named
// per repository directory: final-<dir>.bundle and changes-<dir>.patch.
const (
	ArtifactTranscript = "transcript.jsonl"
	ArtifactResult     = "result.json"
	ArtifactSetupLog   = "setup.log"
	ArtifactBundle     = "final.bundle"
	ArtifactPatch      = "changes.patch"
)

var artifactRE = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]*$`)

// ValidArtifactName reports whether name is a plain file name a store accepts.
func ValidArtifactName(name string) bool { return artifactRE.MatchString(name) && len(name) <= 128 }

// ArtifactInfo describes one stored artifact.
type ArtifactInfo struct {
	Name string `json:"name"`
	Size int64  `json:"size"`
}

// Errors returned (wrapped) by stores.
var (
	ErrNotFound = errors.New("run not found")
	ErrExists   = errors.New("run already exists")
	ErrLocked   = errors.New("run is locked by a live process")
)

// Store keeps runs. Implementations are safe for concurrent use.
type Store interface {
	// RegisterSecrets sets the masker applied to everything later written
	// for runID.
	RegisterSecrets(runID string, m *secrets.Masker)

	CreateRun(ctx context.Context, r *Run) error
	UpdateRun(ctx context.Context, r *Run) error
	GetRun(ctx context.Context, id string) (*Run, error)
	// FindRun returns the run whose ID is id or starts with it; see
	// events.MatchRunID for ambiguity.
	FindRun(ctx context.Context, prefix string) (*Run, error)
	// ListRuns returns runs, newest first.
	ListRuns(ctx context.Context, opts ListOptions) ([]*Run, error)

	// AppendEvents adds events to their runs' logs. Seq must be unique per run.
	AppendEvents(ctx context.Context, evs ...events.Event) error
	// Events returns runID's events with Seq > afterSeq, in order.
	Events(ctx context.Context, runID string, afterSeq int64) ([]events.Event, error)

	// CreateArtifact creates or replaces an artifact. Close the writer to
	// finish it.
	CreateArtifact(ctx context.Context, runID, name string) (io.WriteCloser, error)
	OpenArtifact(ctx context.Context, runID, name string) (io.ReadCloser, error)
	Artifacts(ctx context.Context, runID string) ([]ArtifactInfo, error)

	// Lock marks runID as owned by this process until unlock is called (or
	// the process dies).
	Lock(ctx context.Context, runID string) (unlock func() error, err error)
	// RecoverOrphans marks every running run whose lock is not held as
	// failed with reason "interrupted", and returns those runs so the caller
	// can sweep their sandboxes.
	RecoverOrphans(ctx context.Context) ([]*Run, error)

	Close() error
}
