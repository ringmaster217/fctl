package events

// Scoring and benchmark events (M3). Score events are appended to the
// judged run's log, after its run.finished; walk.Apply ignores them, so a
// scored run still resumes as before. Bench trial events go on the bus only.

// The scoring and benchmark event types.
const (
	ScoreStarted  Type = "score.started"
	ScoreRecorded Type = "score.recorded"
	ScoreSkipped  Type = "score.skipped"
	ScoreFailed   Type = "score.failed"

	BenchTrialStarted  Type = "bench.trial.started"
	BenchTrialFinished Type = "bench.trial.finished"
)

// ScorePassData is the payload of ScoreStarted: a scoring pass begins.
type ScorePassData struct {
	Pass        int    `json:"pass"`   // the pass number within the run
	PassID      int64  `json:"passId"` // the pass's store ID
	Trigger     string `json:"trigger"`
	FactoryHash string `json:"factoryHash,omitempty"`
	Targets     int    `json:"targets"` // targets to judge
	Skipped     int    `json:"skipped"` // targets left out
}

func (d ScorePassData) mapStrings(func(string) string) Data { return d }

// ScoreData is the payload of ScoreRecorded (a verdict), ScoreSkipped (a
// target left out, with Skip saying why) and ScoreFailed (the judge gave no
// verdict, with Error saying why).
type ScoreData struct {
	Pass    int     `json:"pass"`
	Scorer  string  `json:"scorer"`
	Target  string  `json:"target"` // workers, stages or task
	Stage   string  `json:"stage,omitempty"`
	Scope   string  `json:"scope,omitempty"`
	Attempt int     `json:"attempt,omitempty"`
	Worker  string  `json:"worker,omitempty"`
	Judge   string  `json:"judge,omitempty"` // classification or sandboxed
	Label   string  `json:"label,omitempty"`
	Score   float64 `json:"score,omitempty"`
	Passed  bool    `json:"passed,omitempty"`
	Reason  string  `json:"reason,omitempty"`
	Error   string  `json:"error,omitempty"`
	Skip    string  `json:"skip,omitempty"`
	Model   string  `json:"model,omitempty"`
	Usage   Usage   `json:"usage"`
}

func (d ScoreData) mapStrings(f func(string) string) Data {
	d.Reason, d.Error = f(d.Reason), f(d.Error)
	return d
}

// BenchTrialData is the payload of BenchTrialStarted and
// BenchTrialFinished. RunID of the event is the bench run's ID.
type BenchTrialData struct {
	Configuration string `json:"configuration"`
	TaskSlug      string `json:"task"`
	Trial         int    `json:"trial"`
	Run           string `json:"runId,omitempty"` // the trial's run
	Status        string `json:"status,omitempty"`
	Label         string `json:"label,omitempty"` // the correctness label
	Error         string `json:"error,omitempty"`
	Usage         Usage  `json:"usage"`
	Duration      int64  `json:"durationMs,omitempty"`
}

func (d BenchTrialData) mapStrings(f func(string) string) Data {
	d.Error = f(d.Error)
	return d
}
