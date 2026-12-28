package events

import "maps"

// StageRef names one attempt of a stage in a blueprint run. Attempt numbers
// count every stage start in the run, from 1, including restarts and parallel
// jobs, so an attempt number alone identifies a stage start. Scope is the
// path of the scope that lists the stage ("" for the root, "build/review"
// for a nested scope).
type StageRef struct {
	Stage   string `json:"stage"`
	Scope   string `json:"scope"`
	Attempt int    `json:"attempt"`
}

// StageResult is a stage's result: result.json's fields, or the final
// message as the summary.
type StageResult struct {
	Summary   string            `json:"summary"`
	Artifacts map[string]string `json:"artifacts,omitempty"`
	PRTitle   string            `json:"prTitle,omitempty"`
	PRBody    string            `json:"prBody,omitempty"`
	Questions []Question        `json:"questions,omitempty"`
}

func (r StageResult) mapStrings(f func(string) string) StageResult {
	r.Summary, r.PRTitle, r.PRBody = f(r.Summary), f(r.PRTitle), f(r.PRBody)
	r.Questions = mapQuestions(r.Questions, f)
	if r.Artifacts != nil {
		a := make(map[string]string, len(r.Artifacts))
		for k, v := range maps.All(r.Artifacts) {
			a[k] = f(v)
		}
		r.Artifacts = a
	}
	return r
}

// StageStartedData is the payload of StageStarted.
type StageStartedData struct {
	StageRef
	Visit  int    `json:"visit"` // this start's count toward maxStageVisits; a restart keeps the visit it restarts
	Worker string `json:"worker"`
	// Kind is how the stage runs: "inline" in its scope worker's session,
	// "child" in its own sandbox and session, "script", or "scope" for a
	// nested scope stage, whose inner stages follow.
	Kind string `json:"kind"`
	// From is the artifact holding the starting bundle; "" means the
	// repositories' bases on GitHub.
	From string `json:"from,omitempty"`
	// Restarts names the attempt this one replaces, when that attempt was
	// cut off by a crash, Ctrl-C or cancellation.
	Restarts int `json:"restarts,omitempty"`
	// Job is set for a direct child of a parallel scope; Parent is the
	// parallel scope stage's attempt.
	Job    bool `json:"job,omitempty"`
	Parent int  `json:"parent,omitempty"`
}

func (d StageStartedData) mapStrings(func(string) string) Data { return d }

// The kinds of StageStartedData.
const (
	KindInline = "inline"
	KindChild  = "child"
	KindScript = "script"
	KindScope  = "scope"
)

// StageFinishedData is the payload of StageFinished.
type StageFinishedData struct {
	StageRef
	Result StageResult `json:"result"`
	Source string      `json:"source,omitempty"` // result.json, final-message, script or skipped
	Note   string      `json:"note,omitempty"`   // why result.json was not used
	// Changed reports whether the stage moved any repository's HEAD.
	Changed bool `json:"changed"`
	// Bundle is the artifact holding the code after the stage, cumulative
	// from the bases; "" when nothing changed since the start or the
	// changes were discarded.
	Bundle string `json:"bundle,omitempty"`
	// Heads is each repository's HEAD after the stage, by workspace
	// directory, when the stage changed code.
	Heads map[string]string `json:"heads,omitempty"`
	// Discarded is set when the stage is readOnly and its changes were
	// thrown away.
	Discarded bool   `json:"discarded,omitempty"`
	SessionID string `json:"sessionId,omitempty"`
	Usage     Usage  `json:"usage"`
	Turns     int    `json:"turns,omitempty"`
	Duration  int64  `json:"durationMs,omitempty"`
}

func (d StageFinishedData) mapStrings(f func(string) string) Data {
	d.Result, d.Note = d.Result.mapStrings(f), f(d.Note)
	return d
}

// StageFailedData is the payload of StageFailed.
type StageFailedData struct {
	StageRef
	Reason string `json:"reason"`
	Error  string `json:"error"`
	Usage  Usage  `json:"usage"`
}

func (d StageFailedData) mapStrings(f func(string) string) Data {
	d.Error = f(d.Error)
	return d
}

// StageSkippedData is the payload of StageSkipped: --skip, or a stage
// --start-at passed over.
type StageSkippedData struct {
	StageRef
	Note string `json:"note,omitempty"`
}

func (d StageSkippedData) mapStrings(f func(string) string) Data {
	d.Note = f(d.Note)
	return d
}

// ScopeData is the payload of ScopeEntered and ScopeExited. Scope is the
// path of the nested scope, Stage the stage that defines it, and Attempt the
// scope stage's attempt.
type ScopeData struct {
	Scope    string   `json:"scope"`
	Stage    string   `json:"stage"`
	Attempt  int      `json:"attempt"`
	Parallel bool     `json:"parallel,omitempty"`
	Jobs     []string `json:"jobs,omitempty"` // a parallel scope's direct children
}

func (d ScopeData) mapStrings(func(string) string) Data { return d }

// SessionData is the payload of SessionResumed and SessionHandoff. A
// handoff names why the session could not be resumed.
type SessionData struct {
	StageRef
	SessionID string `json:"sessionId,omitempty"` // resumed, or the one that failed
	Reason    string `json:"reason,omitempty"`    // SessionHandoff only
}

func (d SessionData) mapStrings(f func(string) string) Data {
	d.Reason = f(d.Reason)
	return d
}

// Why an inline stage started a fresh session with a handoff.
const (
	HandoffResumeFailed = "resume-failed"     // the harness could not resume the session
	HandoffNoResume     = "harness-no-resume" // the harness cannot resume sessions
	HandoffNoSession    = "no-session"        // the session's state volume is gone
)

// RouteData is the payload of RouteDecided: which conditional edge was
// taken after a stage (or out of a scope's start, with Stage ""). A router
// decision has a Reason, the Model and its Usage; an exit-code match has
// ExitCode.
type RouteData struct {
	StageRef
	Candidates []string `json:"candidates"`
	Target     string   `json:"target"`
	Reason     string   `json:"reason,omitempty"`
	Model      string   `json:"model,omitempty"`
	Usage      Usage    `json:"usage"`
	ExitCode   *int     `json:"exitCode,omitempty"`
	Skipped    bool     `json:"skipped,omitempty"` // the stage was skipped
	Retried    bool     `json:"retried,omitempty"` // the first answer named no edge
}

func (d RouteData) mapStrings(f func(string) string) Data {
	d.Reason = f(d.Reason)
	return d
}

// GateData is the payload of GateEvaluated (Opens, Reason, Model, Usage),
// GateOpened (Prompt, Outputs) and GateAnswered (Answer, Source).
type GateData struct {
	StageRef
	Gate    string `json:"gate"`
	Opens   bool   `json:"opens,omitempty"`
	Reason  string `json:"reason,omitempty"`
	Model   string `json:"model,omitempty"`
	Usage   Usage  `json:"usage"`
	Prompt  string `json:"prompt,omitempty"`
	Outputs string `json:"outputs,omitempty"`
	Answer  string `json:"answer,omitempty"`
	Source  string `json:"source,omitempty"` // terminal, flag or file
}

func (d GateData) mapStrings(f func(string) string) Data {
	d.Reason, d.Prompt, d.Outputs, d.Answer = f(d.Reason), f(d.Prompt), f(d.Outputs), f(d.Answer)
	return d
}

// Where a gate answer came from.
const (
	AnswerTerminal = "terminal"
	AnswerFlag     = "flag"
	AnswerFile     = "file"
	AnswerBench    = "bench" // a benchmark task's x-fctl.gateAnswers
	AnswerIssue    = "issue" // a /fctl comment on the run's issue
)

// ScriptOutputData is the payload of ScriptOutput: one line a script
// printed. Gate is set for a script gate.
type ScriptOutputData struct {
	StageRef
	Gate   string `json:"gate,omitempty"`
	Stream string `json:"stream"`
	Line   string `json:"line"`
}

func (d ScriptOutputData) mapStrings(f func(string) string) Data {
	d.Line = f(d.Line)
	return d
}

// ScriptData is the payload of ScriptFinished.
type ScriptData struct {
	StageRef
	Gate     string `json:"gate,omitempty"`
	ExitCode int    `json:"exitCode"`
	Tail     string `json:"tail,omitempty"` // the last lines of output
	Duration int64  `json:"durationMs"`
	TimedOut bool   `json:"timedOut,omitempty"`
	Log      string `json:"log,omitempty"` // the artifact holding the whole output
}

func (d ScriptData) mapStrings(f func(string) string) Data {
	d.Tail = f(d.Tail)
	return d
}

// RunPausedData is the payload of RunPaused: the run stopped at an open
// gate and waits for an answer.
type RunPausedData struct {
	StageRef
	Gate string `json:"gate"`
}

func (d RunPausedData) mapStrings(func(string) string) Data { return d }

// RunResumedData is the payload of RunResumed.
type RunResumedData struct {
	From   string `json:"from"`             // the status the run was resumed from
	Reason string `json:"reason,omitempty"` // the reason it had stopped
	// FactoryChanged is set when --allow-factory-change let a run resume
	// on a changed factory.
	FactoryChanged bool `json:"factoryChanged,omitempty"`
	// Blueprint is set when the run walks a blueprint (RunStartedData).
	Blueprint bool `json:"blueprint,omitempty"`
}

func (d RunResumedData) mapStrings(func(string) string) Data { return d }
