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
	"fmt"
	"io"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/ringmaster217/fctl/pkg/events"
	"github.com/ringmaster217/fctl/pkg/secrets"
)

// Status is a run's state.
type Status string

// The run statuses. A blueprint run stopped at an open gate is
// awaiting_gate until someone answers with fctl runs resume.
const (
	StatusRunning      Status = "running"
	StatusAwaitingGate Status = "awaiting_gate"
	StatusSucceeded    Status = "succeeded"
	StatusFailed       Status = "failed"
	StatusCancelled    Status = "cancelled"
)

// Statuses returns every status, in lifecycle order.
func Statuses() []Status {
	return []Status{StatusRunning, StatusAwaitingGate, StatusSucceeded, StatusFailed, StatusCancelled}
}

// Terminal reports whether s is a status a run ends in. A failed or
// cancelled run can still be resumed (Resumable).
func (s Status) Terminal() bool {
	return s == StatusSucceeded || s == StatusFailed || s == StatusCancelled
}

// Resumable reports whether fctl runs resume continues a run in status s:
// any run that stopped without succeeding.
func (s Status) Resumable() bool {
	return s == StatusAwaitingGate || s == StatusFailed || s == StatusCancelled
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
	// Unpinned marks a benchmark trial's repository that started from its
	// default branch's HEAD because the task pins no commit for it.
	Unpinned bool `json:"unpinned,omitempty"`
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

// IssueRef is the GitHub issue a run works (docs/backlog.md).
type IssueRef struct {
	Owner  string `json:"owner"`
	Name   string `json:"name"`
	Number int    `json:"number"`
	URL    string `json:"url"`
	// Label is the backlog label the run's status labels are named after.
	Label string `json:"label"`
}

// String returns "owner/name#n".
func (i IssueRef) String() string { return fmt.Sprintf("%s/%s#%d", i.Owner, i.Name, i.Number) }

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
	Hint          string       `json:"hint,omitempty"` // what to do about a failure
	Docs          string       `json:"docs,omitempty"` // the docs/troubleshooting.md section for it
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

	// Blueprint runs (M2).

	// Blueprint is set when the run walks the factory's blueprint (rather
	// than one worker: a foreman-only factory or --worker).
	Blueprint bool `json:"blueprint,omitempty"`
	// Stage and Scope are the stage running now, or the last one, and its
	// scope path.
	Stage string `json:"stage,omitempty"`
	Scope string `json:"scope,omitempty"`
	// Gate is the open gate of an awaiting_gate run.
	Gate string `json:"gate,omitempty"`
	// FactoryHash is a content hash of the factory tree when the run
	// started; resume refuses a changed factory.
	FactoryHash string `json:"factoryHash,omitempty"`
	// Stages lists usage per stage attempt, in order.
	Stages []StageUsage `json:"stages,omitempty"`
	// Deliveries lists a blueprint run's deliveries, in order; Delivery is
	// the latest.
	Deliveries []StageDelivery `json:"deliveries,omitempty"`
	// Request holds the run's options that resume needs again.
	Request Request `json:"request,omitzero"`

	// Benchmarks and scoring (M3).

	// Bench links a benchmark trial to its bench run; nil for other runs.
	Bench *BenchRef `json:"bench,omitempty"`
	// Overrides are the benchmark configuration's worker overrides the run
	// resolved with; resume applies them again.
	Overrides *Overrides `json:"overrides,omitempty"`

	// Issue is the GitHub issue the run works; nil for other runs.
	Issue *IssueRef `json:"issue,omitempty"`
}

// StageUsage is one stage attempt's usage and cost, including the router
// calls made after it.
type StageUsage struct {
	Attempt int          `json:"attempt"`
	Stage   string       `json:"stage"`
	Scope   string       `json:"scope,omitempty"`
	Usage   events.Usage `json:"usage"`
}

// StageDelivery is one delivery of a blueprint run, after a stage.
type StageDelivery struct {
	Stage    string   `json:"stage"`
	Attempt  int      `json:"attempt"`
	Mode     string   `json:"mode"`
	Delivery Delivery `json:"delivery"`
}

// Request is what a run was asked to do beyond its task, kept so resume can
// carry on the same way.
type Request struct {
	Worker  string   `json:"worker,omitempty"`
	Deliver string   `json:"deliver,omitempty"`
	PR      string   `json:"pr,omitempty"`
	OutDir  string   `json:"outDir,omitempty"`
	Stage   string   `json:"stage,omitempty"`
	StartAt string   `json:"startAt,omitempty"`
	Skip    []string `json:"skip,omitempty"`
	Timeout int64    `json:"timeoutMs,omitempty"`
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
// It replaces r.Deliveries with a masked copy, so a shallow copy of a run
// can be masked without changing the original's deliveries.
func (r *Run) Mask(f func(string) string) {
	r.Task, r.Error, r.Reason, r.Hint = f(r.Task), f(r.Error), f(r.Reason), f(r.Hint)
	r.ResultNote = f(r.ResultNote)
	r.Delivery.Report, r.Delivery.Note = f(r.Delivery.Report), f(r.Delivery.Note)
	if r.Deliveries != nil {
		ds := make([]StageDelivery, len(r.Deliveries))
		for i, d := range r.Deliveries {
			d.Delivery.Report, d.Delivery.Note = f(d.Delivery.Report), f(d.Delivery.Note)
			ds[i] = d
		}
		r.Deliveries = ds
	}
}

// ListOptions filters ListRuns. Benchmark trials are left out unless
// Bench names their bench run or All is set.
type ListOptions struct {
	Status []Status // any of these; empty means all
	Worker string
	Limit  int    // 0 means no limit
	Bench  string // only the trials of this bench run
	All    bool   // trials too
}

// Artifact names. With several repositories, bundles and patches are named
// per repository directory: final-<dir>.bundle and changes-<dir>.patch.
const (
	ArtifactTranscript = "transcript.jsonl"
	ArtifactResult     = "result.json"
	ArtifactSetupLog   = "setup.log"
	ArtifactBundle     = "final.bundle"
	ArtifactPatch      = "changes.patch"
	ArtifactEgress     = "egress.jsonl"
)

var artifactRE = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]*$`)

// ValidArtifactName reports whether name is a plain file name a store accepts.
func ValidArtifactName(name string) bool { return artifactRE.MatchString(name) && len(name) <= 128 }

// Kinds of per-stage artifacts (see AttemptArtifact).
const (
	KindResult     = "result.json"
	KindTranscript = "transcript.jsonl"
	KindSetupLog   = "setup.log"
	KindBundle     = "bundle"
	KindScriptLog  = "script.log"
	KindPrompt     = "prompt.md"
	// KindEgress is the egress proxy's decisions for the attempt's
	// containers, one JSON sandbox.Decision per line (docs/network.md).
	KindEgress = "egress.jsonl"
	// KindDiff is git diff from the attempt's starting commit to its
	// result: what the attempt changed (M3; earlier runs have none).
	KindDiff = "diff"
)

// maxStageSlug bounds the stage part of an attempt artifact name.
const maxStageSlug = 64

// AttemptArtifact names one stage attempt's artifact: the attempt number,
// zero-padded to three digits, the stage name made safe for a file name, and
// the kind, such as "003-implement.result.json". With several repositories a
// bundle's kind carries the directory: "003-implement.app.bundle".
func AttemptArtifact(attempt int, stage, kind string) string {
	return fmt.Sprintf("%03d-%s.%s", attempt, stageSlug(stage), kind)
}

func stageSlug(stage string) string {
	safe := func(c byte) bool {
		return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '_' || c == '-'
	}
	b := []byte(stage)
	for i, c := range b {
		if !safe(c) {
			b[i] = '-'
		}
	}
	s := string(b)
	if len(s) > maxStageSlug {
		s = s[:maxStageSlug]
	}
	if s == "" {
		s = "-"
	}
	return s
}

// Attempt is one stage attempt as its artifacts show it.
type Attempt struct {
	N     int    // the attempt number
	Stage string // the stage name as written in artifact names (made safe)
	// Files maps each artifact kind to its artifact name.
	Files map[string]string
}

// Attempts groups a run's per-stage artifacts by attempt, in attempt order.
// Run-level artifacts (transcript.jsonl, final.bundle, ...) are left out.
func Attempts(infos []ArtifactInfo) []Attempt {
	byN := map[int]*Attempt{}
	for _, a := range infos {
		num, rest, ok := strings.Cut(a.Name, "-")
		if !ok || len(num) < 3 {
			continue
		}
		n, err := strconv.Atoi(num)
		if err != nil || n <= 0 {
			continue
		}
		stage, kind, ok := strings.Cut(rest, ".")
		if !ok || kind == "" {
			continue
		}
		at := byN[n]
		if at == nil {
			at = &Attempt{N: n, Stage: stage, Files: map[string]string{}}
			byN[n] = at
		}
		at.Files[kind] = a.Name
	}
	out := make([]Attempt, 0, len(byN))
	for _, at := range byN {
		out = append(out, *at)
	}
	slices.SortFunc(out, func(a, b Attempt) int { return a.N - b.N })
	return out
}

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
	// LockHolder returns the process ID of the live process holding
	// runID's lock, or 0 when no live process holds it.
	LockHolder(ctx context.Context, runID string) (int, error)
	// RecoverOrphans marks every running run whose lock is not held as
	// failed with reason "interrupted", and returns those runs so the caller
	// can sweep their containers and workspace volumes. Such a run can be
	// resumed, so the caller keeps its harness-state volumes.
	RecoverOrphans(ctx context.Context) ([]*Run, error)
	// DeleteRun removes a run's record, events, scoring passes, scores and
	// artifacts (fctl runs prune). A benchmark trial's row keeps what its
	// report needs (BenchTrial.Pruned). The caller makes sure the run is
	// not live.
	DeleteRun(ctx context.Context, id string) error

	// Scoring passes and scores (M3). Reasons and errors pass through the
	// run's masker.

	// BeginScoringPass records a new pass for p.RunID and sets p.ID and p.N.
	BeginScoringPass(ctx context.Context, p *ScoringPass) error
	// UpdateScoringPass saves a pass's status, end time and usage.
	UpdateScoringPass(ctx context.Context, p *ScoringPass) error
	// ScoringPasses returns a run's passes, oldest first.
	ScoringPasses(ctx context.Context, runID string) ([]*ScoringPass, error)
	// AddScore records one judged or skipped target and sets s.ID.
	AddScore(ctx context.Context, s *Score) error
	// Scores returns a run's scores from the passes f picks, in pass and
	// insertion order.
	Scores(ctx context.Context, runID string, f ScoreFilter) ([]*Score, error)

	// Benchmarks (M3).

	CreateBenchRun(ctx context.Context, b *BenchRun) error
	UpdateBenchRun(ctx context.Context, b *BenchRun) error
	// GetBenchRun returns the bench run whose ID is id or starts with it.
	GetBenchRun(ctx context.Context, id string) (*BenchRun, error)
	// ListBenchRuns returns a suite's bench runs ("" for every suite),
	// newest first.
	ListBenchRuns(ctx context.Context, suite string) ([]*BenchRun, error)
	AddBenchTrial(ctx context.Context, t *BenchTrial) error
	UpdateBenchTrial(ctx context.Context, t *BenchTrial) error
	// BenchTrials returns a bench run's trials in the order they were added.
	BenchTrials(ctx context.Context, benchID string) ([]*BenchTrial, error)

	Close() error
}
