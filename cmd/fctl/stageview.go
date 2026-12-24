package main

import (
	"fmt"
	"slices"
	"strings"

	"github.com/ringmaster217/fctl/pkg/events"
)

// runInfo is what the views learn from a run's events as they go: whether
// it walks a blueprint and which stage each attempt is, so lines can name
// the stage they belong to.
type runInfo struct {
	blueprint bool
	stages    map[int]string // attempt -> stage
}

func newRunInfo() *runInfo { return &runInfo{stages: map[int]string{}} }

// observe records what ev says about the run.
func (ri *runInfo) observe(ev events.Event) {
	switch d := ev.Data.(type) {
	case events.RunStartedData:
		ri.blueprint = ri.blueprint || d.Blueprint
	case events.RunResumedData:
		ri.blueprint = ri.blueprint || d.Blueprint
	case events.StageStartedData:
		ri.stages[d.Attempt] = d.Stage
	case events.StageSkippedData:
		ri.stages[d.Attempt] = d.Stage
	}
}

// attemptOf returns the attempt an event belongs to; 0 for run-wide ones.
func attemptOf(ev events.Event) int {
	switch d := ev.Data.(type) {
	case events.PhaseData:
		return d.Attempt
	case events.OutputData:
		return d.Attempt
	case events.ToolData:
		return d.Attempt
	case events.MessageData:
		return d.Attempt
	case events.ResultData:
		return d.Attempt
	case events.UsageData:
		return d.Attempt
	case events.DeliveryData:
		return d.Attempt
	case events.StageStartedData:
		return d.Attempt
	case events.StageFinishedData:
		return d.Attempt
	case events.StageFailedData:
		return d.Attempt
	case events.StageSkippedData:
		return d.Attempt
	case events.ScopeData:
		return d.Attempt
	case events.EgressStartedData:
		return d.Attempt
	case events.DeliveryBlockedData:
		return d.Attempt
	case events.EgressDeniedData:
		return d.Attempt
	case events.SessionData:
		return d.Attempt
	case events.RouteData:
		return d.Attempt
	case events.GateData:
		return d.Attempt
	case events.ScriptOutputData:
		return d.Attempt
	case events.ScriptData:
		return d.Attempt
	case events.RunPausedData:
		return d.Attempt
	}
	return 0
}

// line returns the line for ev, or "" for events the line view skips. In
// a blueprint run, lines that belong to a stage attempt start with the
// stage's name in brackets.
func (ri *runInfo) line(ev events.Event) string {
	ri.observe(ev)
	if !ri.blueprint {
		return describe(ev)
	}
	if s := stageLine(ev); s != "" {
		return s
	}
	s := describe(ev)
	if s == "" {
		return ""
	}
	if _, ok := ev.Data.(events.DeliveryData); ok {
		if d := ev.Data.(events.DeliveryData); d.Note != "" {
			s += " (" + oneLine(d.Note, 160) + ")"
		}
	}
	if name := ri.stages[attemptOf(ev)]; name != "" {
		return "[" + name + "] " + s
	}
	return s
}

func kindText(d events.StageStartedData) string {
	var parts []string
	switch d.Kind {
	case events.KindInline:
		parts = append(parts, "inline, worker "+d.Worker)
	case events.KindChild:
		parts = append(parts, "child run, worker "+d.Worker)
	case events.KindScript:
		parts = append(parts, "script")
	case events.KindScope:
		parts = append(parts, "scope, worker "+d.Worker)
	}
	if d.Job {
		parts = append(parts, "parallel job")
	}
	if d.Visit > 1 {
		parts = append(parts, fmt.Sprintf("visit %d", d.Visit))
	}
	if d.Restarts != 0 {
		parts = append(parts, fmt.Sprintf("restarts attempt %d", d.Restarts))
	}
	return strings.Join(parts, ", ")
}

// stageLine is the line for a blueprint event; "" for other events.
func stageLine(ev events.Event) string {
	switch d := ev.Data.(type) {
	case events.StageStartedData:
		return fmt.Sprintf("stage %s started (%s)", d.Stage, kindText(d))
	case events.StageFinishedData:
		s := "stage " + d.Stage + " finished"
		if sum := oneLine(d.Result.Summary, 160); sum != "" {
			s += ": " + sum
		}
		switch {
		case d.Discarded:
			s += " [changes discarded: read-only]"
		case d.Changed:
			s += " [code changed]"
		}
		return s
	case events.StageFailedData:
		return fmt.Sprintf("stage %s failed (%s): %s", d.Stage, d.Reason, oneLine(d.Error, 200))
	case events.StageSkippedData:
		s := "stage " + d.Stage + " skipped"
		if d.Note != "" {
			s += " (" + d.Note + ")"
		}
		return s
	case events.ScopeData:
		if ev.Type == events.ScopeExited {
			return "stage " + d.Stage + " finished (its scope reached end)"
		}
		if d.Parallel {
			return fmt.Sprintf("scope %s: running %s in parallel", d.Stage, andList(d.Jobs))
		}
		return ""
	case events.RouteData:
		from := d.Stage
		if from == "" {
			from = "start of " + d.Scope
			if d.Scope == "" {
				from = "start"
			}
		}
		s := "route " + from + " → " + d.Target
		if d.Reason != "" {
			s += ": " + oneLine(d.Reason, 200)
		}
		return s
	case events.GateData:
		switch ev.Type {
		case events.GateEvaluated:
			verdict := "does not open"
			if d.Opens {
				verdict = "opens"
			}
			s := "gate " + d.Gate + " of " + d.Stage + " " + verdict
			if d.Reason != "" {
				s += ": " + oneLine(d.Reason, 200)
			}
			return s
		case events.GateOpened:
			return "gate " + d.Gate + " of " + d.Stage + " waits for an answer: " + oneLine(d.Prompt, 160)
		case events.GateAnswered:
			return fmt.Sprintf("gate %s of %s answered (%s): %s", d.Gate, d.Stage, d.Source, oneLine(d.Answer, 160))
		}
	case events.ScriptOutputData:
		if d.Gate != "" {
			return fmt.Sprintf("[%s] gate %s | %s", d.Stage, d.Gate, d.Line)
		}
		return fmt.Sprintf("[%s] script | %s", d.Stage, d.Line)
	case events.ScriptData:
		what := "script"
		if d.Gate != "" {
			what = "gate " + d.Gate + " script"
		}
		if d.TimedOut {
			return fmt.Sprintf("[%s] %s timed out (exit %d)", d.Stage, what, d.ExitCode)
		}
		return fmt.Sprintf("[%s] %s exited %d", d.Stage, what, d.ExitCode)
	case events.SessionData:
		if ev.Type == events.SessionResumed {
			return fmt.Sprintf("[%s] session: resumed %s", d.Stage, d.SessionID)
		}
		return fmt.Sprintf("[%s] session: fresh session with a handoff (%s)", d.Stage, d.Reason)
	case events.RunPausedData:
		return fmt.Sprintf("run %s paused at gate %s of stage %s", events.ShortID(ev.RunID), d.Gate, d.Stage)
	case events.RunResumedData:
		s := fmt.Sprintf("run %s resumed (was %s", events.ShortID(ev.RunID), d.From)
		if d.Reason != "" {
			s += ": " + d.Reason
		}
		s += ")"
		if d.FactoryChanged {
			s += " on a changed factory"
		}
		return s
	}
	return ""
}

func andList(names []string) string {
	switch len(names) {
	case 0:
		return "no jobs"
	case 1:
		return names[0]
	}
	return strings.Join(names[:len(names)-1], ", ") + " and " + names[len(names)-1]
}

// stageStatus tracks the running stage attempts for the live view's status
// line: the path so far, each running leaf's phase, and the usage.
type stageStatus struct {
	path    []int // attempts started, in order
	running []int // leaf attempts started and not finished, in order
	phase   map[int]string
	live    map[int]events.Usage // running attempts' session usage
	base    events.Usage         // finished attempts and model calls
}

func newStageStatus() *stageStatus {
	return &stageStatus{phase: map[int]string{}, live: map[int]events.Usage{}}
}

func (s *stageStatus) observe(ev events.Event) {
	switch d := ev.Data.(type) {
	case events.StageStartedData:
		s.path = append(s.path, d.Attempt)
		if d.Kind != events.KindScope {
			s.running = append(s.running, d.Attempt)
		}
	case events.StageFinishedData:
		s.end(d.Attempt, d.Usage)
	case events.StageFailedData:
		s.end(d.Attempt, d.Usage)
	case events.PhaseData:
		if ev.Type == events.PhaseStarted {
			s.phase[d.Attempt] = string(d.Phase)
		}
	case events.UsageData:
		s.live[d.Attempt] = d.Usage
	case events.RouteData:
		s.base = s.base.Add(d.Usage)
	case events.GateData:
		s.base = s.base.Add(d.Usage)
	}
}

func (s *stageStatus) end(n int, u events.Usage) {
	if i := slices.Index(s.running, n); i >= 0 {
		s.running = slices.Delete(s.running, i, i+1)
		s.base = s.base.Add(u)
	}
	delete(s.live, n)
	delete(s.phase, n)
}

func (s *stageStatus) usage() events.Usage {
	u := s.base
	for _, l := range s.live {
		u = u.Add(l)
	}
	return u
}

// text is the blueprint part of the status line: the last stages of the
// path that are not running, then each running stage with its phase.
func (s *stageStatus) text(ri *runInfo) string {
	var parts []string
	var done []string
	for _, n := range s.path {
		if !slices.Contains(s.running, n) {
			done = append(done, ri.stages[n])
		}
	}
	if n := len(done); n > 0 {
		if n > 4 {
			done = append([]string{"…"}, done[n-4:]...)
		}
		parts = append(parts, strings.Join(done, " › "))
	}
	var run []string
	for _, n := range s.running {
		r := ri.stages[n]
		if ph := s.phase[n]; ph != "" {
			r += " " + ph
		}
		run = append(run, r)
	}
	if len(run) > 0 {
		parts = append(parts, strings.Join(run, ", "))
	}
	return strings.Join(parts, " · ")
}
