package store

import (
	"errors"
	"strconv"
	"time"

	"github.com/ringmaster217/fctl/pkg/events"
)

// Scoring pass triggers.
const (
	TriggerAuto  = "auto"       // after a run, by the engine
	TriggerScore = "fctl score" // fctl score <run-id>
	TriggerBench = "bench"      // a benchmark trial's judging
)

// Scoring pass statuses.
const (
	PassRunning   = "running"
	PassDone      = "done"      // every target was judged or skipped (some judges may have errored)
	PassCancelled = "cancelled" // stopped by Ctrl-C
	PassFailed    = "failed"    // could not finish, such as a store error
)

// ScoringPass is one round of scoring a run: automatic after the run, a
// fctl score, or a benchmark trial's judging. Passes never overwrite each
// other, so a rubric change can be compared with the scores it replaces.
type ScoringPass struct {
	ID          int64        `json:"id"` // unique across the store
	RunID       string       `json:"runId"`
	N           int          `json:"n"` // 1, 2, ... within the run; a sandboxed judge's artifacts are named score-<N>-...
	Trigger     string       `json:"trigger"`
	FactoryHash string       `json:"factoryHash,omitempty"`
	Status      string       `json:"status"`
	Error       string       `json:"error,omitempty"`
	StartedAt   time.Time    `json:"startedAt"`
	EndedAt     time.Time    `json:"endedAt,omitzero"`
	Usage       events.Usage `json:"usage"` // every judge's usage; never added to the run's totals
}

// Score target kinds (the scorer's target).
const (
	TargetWorkers = "workers"
	TargetStages  = "stages"
	TargetTask    = "task"
)

// Judge kinds.
const (
	JudgeClassification = "classification" // one model call on the dossier
	JudgeSandboxed      = "sandboxed"      // a read-only agent session on the code
)

// Score is one judged (or skipped) target in a scoring pass.
type Score struct {
	ID         int64  `json:"id"`
	PassID     int64  `json:"passId"`
	RunID      string `json:"runId"`
	Scorer     string `json:"scorer"`     // the scorer's name
	ScorerSlug string `json:"scorerSlug"` // its directory, or "correctness" for the built-in scorer
	Target     string `json:"target"`     // workers, stages or task
	Stage      string `json:"stage,omitempty"`
	Scope      string `json:"scope,omitempty"`
	Attempt    int    `json:"attempt,omitempty"` // 0 for a task-scope target
	Worker     string `json:"worker,omitempty"`
	Judge      string `json:"judge,omitempty"` // classification or sandboxed
	// The verdict. Label is "" when the judge errored or the target was
	// skipped.
	Label       string       `json:"label,omitempty"`
	Score       float64      `json:"score"`
	Passed      bool         `json:"passed"`
	Reason      string       `json:"reason,omitempty"`
	Error       string       `json:"error,omitempty"` // the judge failed: not a fail, a broken judge
	Model       string       `json:"model,omitempty"`
	ModelSource string       `json:"modelSource,omitempty"`
	Usage       events.Usage `json:"usage"`
	// Skip says why the target was left out ("sampled out", "script
	// stage", ...); "" for a judged target.
	Skip       string    `json:"skip,omitempty"`
	SampledOut bool      `json:"sampledOut,omitempty"`
	CreatedAt  time.Time `json:"createdAt"`
}

// Errored reports whether the judge failed to give a verdict.
func (s *Score) Errored() bool { return s.Skip == "" && s.Error != "" }

// Judged reports whether the score holds a verdict.
func (s *Score) Judged() bool { return s.Skip == "" && s.Error == "" }

// ScoreFilter picks the passes Scores returns.
type ScoreFilter struct {
	Pass int64 // one pass by ID; 0 means the latest pass
	All  bool  // every pass, oldest first
}

// Bench run and trial statuses.
const (
	BenchRunning   = "running"
	BenchFinished  = "finished"
	BenchCancelled = "cancelled"
	BenchFailed    = "failed"

	TrialPending    = "pending"
	TrialRunning    = "running"
	TrialPassed     = "passed"     // correctness passed
	TrialFailed     = "failed"     // the run failed, or correctness did not pass
	TrialIncomplete = "incomplete" // stopped at a gate with no answer
	TrialErrored    = "errored"    // could not start or could not be judged
)

// BenchRun is one fctl bench run of a suite.
type BenchRun struct {
	ID             string    `json:"id"`
	Suite          string    `json:"suite"` // the directory slug
	SuiteName      string    `json:"suiteName"`
	Factory        string    `json:"factory"`
	FactoryDir     string    `json:"factoryDir"`
	FactoryCommit  string    `json:"factoryCommit,omitempty"`
	FactoryDirty   bool      `json:"factoryDirty"`
	FactoryHash    string    `json:"factoryHash,omitempty"`
	Configurations []string  `json:"configurations"`
	Tasks          []string  `json:"tasks"`
	Trials         int       `json:"trials"`
	Deliver        string    `json:"deliver"` // report or local
	OutDir         string    `json:"outDir,omitempty"`
	Status         string    `json:"status"`
	Error          string    `json:"error,omitempty"`
	StartedAt      time.Time `json:"startedAt"`
	EndedAt        time.Time `json:"endedAt,omitzero"`
}

// BenchTrial is one trial of a bench run: a task in a configuration.
type BenchTrial struct {
	BenchID       string    `json:"benchId"`
	Configuration string    `json:"configuration"`
	Task          string    `json:"task"`
	Trial         int       `json:"trial"` // 1-based
	RunID         string    `json:"runId,omitempty"`
	Status        string    `json:"status"`
	PassID        int64     `json:"passId,omitempty"` // the scoring pass that judged it
	Error         string    `json:"error,omitempty"`
	StartedAt     time.Time `json:"startedAt,omitzero"`
	EndedAt       time.Time `json:"endedAt,omitzero"`
	// Pruned marks a trial whose run fctl runs prune deleted. What the
	// bench report reads from the run is kept here instead.
	Pruned *PrunedTrial `json:"pruned,omitempty"`
}

// PrunedTrial is what a bench report needs from a trial's deleted run: the
// run record and the bench pass with its scores.
type PrunedTrial struct {
	Run    *Run         `json:"run"`
	Pass   *ScoringPass `json:"pass,omitempty"`
	Scores []*Score     `json:"scores,omitempty"`
}

// Key identifies the trial within its bench run.
func (t *BenchTrial) Key() string {
	return t.Configuration + "/" + t.Task + "/" + strconv.Itoa(t.Trial)
}

// BenchRef is a trial run's link to its bench run.
type BenchRef struct {
	BenchID       string `json:"benchId"`
	Suite         string `json:"suite"`
	Configuration string `json:"configuration"`
	Task          string `json:"task"`
	Trial         int    `json:"trial"`
}

// Overrides are a benchmark configuration's worker overrides, applied to a
// run as the resolution level "benchmark configuration <name>".
type Overrides struct {
	Configuration string           `json:"configuration"`
	Workers       []WorkerOverride `json:"workers,omitempty"`
}

// WorkerOverride swaps one worker's model, or its harness as a group.
type WorkerOverride struct {
	Worker  string           `json:"worker"`
	Model   string           `json:"model,omitempty"`
	Harness *HarnessOverride `json:"harness,omitempty"`
}

// HarnessOverride replaces a worker's harness type, model and auth.
type HarnessOverride struct {
	Type  string       `json:"type,omitempty"`
	Model string       `json:"model,omitempty"`
	Auth  *HarnessAuth `json:"auth,omitempty"`
}

// HarnessAuth is harness.auth in an override.
type HarnessAuth struct {
	Source     string `json:"source"`
	SecretName string `json:"secretName,omitempty"`
}

// ErrBenchNotFound is returned (wrapped) for an unknown bench run.
var ErrBenchNotFound = errors.New("bench run not found")
