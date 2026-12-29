package main

import (
	"fmt"
	"io"
	"strings"

	"github.com/ringmaster217/fctl/pkg/events"
)

// stageView is one stage attempt of a blueprint run, as runs show prints
// it: what ran, how it ended, and the decisions after it.
type stageView struct {
	Attempt  int    `json:"attempt"`
	Stage    string `json:"stage"`
	Scope    string `json:"scope"`
	Kind     string `json:"kind"` // inline, child, script, scope or skipped
	Worker   string `json:"worker,omitempty"`
	Visit    int    `json:"visit,omitempty"`
	Job      bool   `json:"job,omitempty"`
	Restarts int    `json:"restarts,omitempty"` // the attempt this one replaces
	// Status is running, finished, failed, skipped or restarted (a later
	// attempt replaced it).
	Status     string         `json:"status"`
	Reason     string         `json:"reason,omitempty"`
	Error      string         `json:"error,omitempty"`
	Summary    string         `json:"summary,omitempty"`
	Note       string         `json:"note,omitempty"`
	Changed    bool           `json:"changed,omitempty"`
	Discarded  bool           `json:"discarded,omitempty"`
	Usage      events.Usage   `json:"usage"`
	Turns      int            `json:"turns,omitempty"`
	Seconds    float64        `json:"seconds,omitempty"`
	Session    *sessionView   `json:"session,omitempty"`
	Script     *scriptView    `json:"script,omitempty"`
	Start      *routeView     `json:"start,omitempty"` // a nested scope's start route
	Deliveries []deliveryView `json:"deliveries,omitempty"`
	Gates      []*gateView    `json:"gates,omitempty"`
	Route      *routeView     `json:"route,omitempty"`
}

type sessionView struct {
	Resumed string `json:"resumed,omitempty"` // the session continued
	Handoff string `json:"handoff,omitempty"` // why a fresh session got a handoff
	Failed  string `json:"failedSession,omitempty"`
}

type scriptView struct {
	ExitCode int    `json:"exitCode"`
	TimedOut bool   `json:"timedOut,omitempty"`
	Tail     string `json:"tail,omitempty"`
	Log      string `json:"log,omitempty"`
}

type routeView struct {
	Target   string       `json:"target"`
	Reason   string       `json:"reason,omitempty"`
	Model    string       `json:"model,omitempty"`
	Usage    events.Usage `json:"usage"`
	ExitCode *int         `json:"exitCode,omitempty"`
}

type gateView struct {
	Name     string       `json:"name"`
	Opens    *bool        `json:"opens,omitempty"` // the router's verdict on when
	Reason   string       `json:"reason,omitempty"`
	Model    string       `json:"model,omitempty"`
	Usage    events.Usage `json:"usage"`
	Question string       `json:"question,omitempty"`
	Answer   string       `json:"answer,omitempty"`
	Source   string       `json:"source,omitempty"`
	Waiting  bool         `json:"waiting,omitempty"` // opened, not answered
	Script   *scriptView  `json:"script,omitempty"`
}

type deliveryView struct {
	Mode    string   `json:"mode"`
	Outcome string   `json:"outcome"`
	PRs     []string `json:"prs,omitempty"`
	Patch   string   `json:"patchDir,omitempty"`
	Note    string   `json:"note,omitempty"`
	Error   string   `json:"error,omitempty"`
}

// runPath is a blueprint run's path from its events.
type runPath struct {
	Start   *routeView   `json:"start,omitempty"` // the root's start route, when it needed a decision
	Stages  []*stageView `json:"stages"`
	Resumes []resumeView `json:"resumes,omitempty"`
}

type resumeView struct {
	// After is the number of stage attempts listed before the resume.
	After          int    `json:"after"`
	From           string `json:"from"`
	Reason         string `json:"reason,omitempty"`
	FactoryChanged bool   `json:"factoryChanged,omitempty"`
}

func pathFromEvents(evs []events.Event) *runPath {
	p := &runPath{Stages: []*stageView{}}
	by := map[int]*stageView{}
	started := map[int]events.Event{}
	gate := func(sv *stageView, name string) *gateView {
		for _, g := range sv.Gates {
			if g.Name == name {
				return g
			}
		}
		g := &gateView{Name: name}
		sv.Gates = append(sv.Gates, g)
		return g
	}
	for _, ev := range evs {
		switch d := ev.Data.(type) {
		case events.StageStartedData:
			sv := &stageView{Attempt: d.Attempt, Stage: d.Stage, Scope: d.Scope, Kind: d.Kind, Worker: d.Worker, Visit: d.Visit,
				Job: d.Job, Restarts: d.Restarts, Status: "running"}
			if old := by[d.Restarts]; d.Restarts != 0 && old != nil {
				old.Status = "restarted"
			}
			by[d.Attempt], started[d.Attempt] = sv, ev
			p.Stages = append(p.Stages, sv)
		case events.StageSkippedData:
			sv := &stageView{Attempt: d.Attempt, Stage: d.Stage, Scope: d.Scope, Kind: "skipped", Status: "skipped", Note: d.Note}
			by[d.Attempt] = sv
			p.Stages = append(p.Stages, sv)
		case events.StageFinishedData:
			if sv := by[d.Attempt]; sv != nil {
				sv.Status, sv.Summary, sv.Note = "finished", d.Result.Summary, d.Note
				sv.Changed, sv.Discarded, sv.Usage, sv.Turns = d.Changed, d.Discarded, d.Usage, d.Turns
				sv.Seconds = float64(d.Duration) / 1000
			}
		case events.StageFailedData:
			if sv := by[d.Attempt]; sv != nil && sv.Status != "restarted" {
				sv.Status, sv.Reason, sv.Error, sv.Usage = "failed", d.Reason, d.Error, d.Usage
				if s, ok := started[d.Attempt]; ok {
					sv.Seconds = ev.Time.Sub(s.Time).Seconds()
				}
			}
		case events.ScopeData:
			if sv := by[d.Attempt]; sv != nil && ev.Type == events.ScopeExited {
				sv.Status = "finished"
				if s, ok := started[d.Attempt]; ok {
					sv.Seconds = ev.Time.Sub(s.Time).Seconds()
				}
			}
		case events.SessionData:
			if sv := by[d.Attempt]; sv != nil {
				if ev.Type == events.SessionResumed {
					sv.Session = &sessionView{Resumed: d.SessionID}
				} else {
					sv.Session = &sessionView{Handoff: d.Reason, Failed: d.SessionID}
				}
			}
		case events.ScriptData:
			if sv := by[d.Attempt]; sv != nil {
				sc := &scriptView{ExitCode: d.ExitCode, TimedOut: d.TimedOut, Tail: d.Tail, Log: d.Log}
				if d.Gate == "" {
					sv.Script = sc
				} else {
					gate(sv, d.Gate).Script = sc
				}
			}
		case events.GateData:
			sv := by[d.Attempt]
			if sv == nil {
				continue
			}
			g := gate(sv, d.Gate)
			switch ev.Type {
			case events.GateEvaluated:
				opens := d.Opens
				g.Opens, g.Reason, g.Model, g.Usage = &opens, d.Reason, d.Model, d.Usage
			case events.GateOpened:
				g.Question, g.Waiting = d.Prompt, true
			case events.GateAnswered:
				g.Answer, g.Source, g.Waiting = d.Answer, d.Source, false
			}
		case events.DeliveryData:
			if sv := by[d.Attempt]; sv != nil {
				sv.Deliveries = append(sv.Deliveries, deliveryView{Mode: d.Mode, Outcome: d.Outcome, PRs: d.PRs, Patch: d.PatchDir, Note: d.Note, Error: d.Error})
			}
		case events.RouteData:
			rv := &routeView{Target: d.Target, Reason: d.Reason, Model: d.Model, Usage: d.Usage, ExitCode: d.ExitCode}
			switch {
			case d.Stage != "":
				if sv := by[d.Attempt]; sv != nil {
					sv.Route = rv
				}
			case d.Attempt == 0:
				p.Start = rv
			default:
				if sv := by[d.Attempt]; sv != nil {
					sv.Start = rv
				}
			}
		case events.RunResumedData:
			p.Resumes = append(p.Resumes, resumeView{After: len(p.Stages), From: d.From, Reason: d.Reason, FactoryChanged: d.FactoryChanged})
		}
	}
	return p
}

// depth is how many scopes enclose a stage listed in scope path.
func depth(scope string) int {
	if scope == "" {
		return 0
	}
	return strings.Count(scope, "/") + 1
}

func costText(u events.Usage) string {
	switch {
	case u.IsZero():
		return ""
	case u.CostUnknown:
		return tokens(u.Total()) + " tokens, cost unknown"
	}
	return fmt.Sprintf("%s tokens, $%.4f", tokens(u.Total()), u.CostUSD)
}

func routeText(r *routeView) string {
	return "→ " + r.Target + whyText(r.Reason, r.Model, r.Usage)
}

// whyText is " (reason; model, cost)" for a decision, or "".
func whyText(reason, model string, u events.Usage) string {
	var why []string
	if reason != "" {
		why = append(why, oneLine(reason, 160))
	}
	if model != "" {
		m := model
		if c := costText(u); c != "" {
			m += ", " + c
		}
		why = append(why, m)
	}
	if len(why) == 0 {
		return ""
	}
	return " (" + strings.Join(why, "; ") + ")"
}

func scriptText(sc *scriptView) string {
	if sc.TimedOut {
		return fmt.Sprintf("timed out (exit %d)", sc.ExitCode)
	}
	return fmt.Sprintf("exited %d", sc.ExitCode)
}

// writePath prints a blueprint run's path as a tree by scope.
func writePath(w io.Writer, p *runPath) {
	pr := func(format string, a ...any) { _, _ = fmt.Fprintf(w, format, a...) }
	pr("\nPath:\n")
	if p.Start != nil {
		pr("  start %s\n", routeText(p.Start))
	}
	width := 0
	for _, sv := range p.Stages {
		width = max(width, len(sv.Stage)+2*depth(sv.Scope))
	}
	resumes := func(after int) {
		for _, r := range p.Resumes {
			if r.After != after {
				continue
			}
			s := "resumed from " + r.From
			if r.Reason != "" {
				s += " (" + r.Reason + ")"
			}
			if r.FactoryChanged {
				s += " on a changed factory"
			}
			pr("  ---  %s\n", s)
		}
	}
	resumes(0)
	for i, sv := range p.Stages {
		ind := strings.Repeat("  ", depth(sv.Scope))
		var what []string
		switch sv.Kind {
		case "skipped":
		case events.KindScript:
			what = append(what, "script, "+sv.Worker)
		default:
			what = append(what, sv.Kind+", "+sv.Worker)
		}
		if sv.Job {
			what = append(what, "job")
		}
		if sv.Visit > 1 {
			what = append(what, fmt.Sprintf("visit %d", sv.Visit))
		}
		if sv.Restarts != 0 {
			what = append(what, fmt.Sprintf("restarts %d", sv.Restarts))
		}
		status := sv.Status
		if sv.Reason != "" {
			status += " (" + sv.Reason + ")"
		}
		line := fmt.Sprintf("  %3d  %s%-*s  %s", sv.Attempt, ind, width-len(ind), sv.Stage, status)
		if len(what) > 0 {
			line += " · " + strings.Join(what, ", ")
		}
		if c := costText(sv.Usage); c != "" {
			line += " · " + c
		}
		pr("%s\n", line)
		detail := func(format string, a ...any) { pr("       %s  %s\n", ind, fmt.Sprintf(format, a...)) }
		if sv.Start != nil {
			detail("start %s", routeText(sv.Start))
		}
		if sv.Session != nil {
			if sv.Session.Resumed != "" {
				detail("session: resumed %s", sv.Session.Resumed)
			} else {
				detail("session: fresh, with a handoff (%s)", sv.Session.Handoff)
			}
		}
		if sv.Script != nil {
			detail("script %s", scriptText(sv.Script))
		}
		if sv.Summary != "" && sv.Kind != events.KindScript {
			detail("%s", oneLine(sv.Summary, 160))
		}
		if sv.Note != "" && sv.Kind != "skipped" {
			detail("note: %s", oneLine(sv.Note, 160))
		}
		if sv.Discarded {
			detail("changes discarded (read-only)")
		}
		if sv.Error != "" {
			detail("error: %s", oneLine(sv.Error, 200))
		}
		for _, d := range sv.Deliveries {
			s := "delivered (" + d.Mode + "): " + d.Outcome
			if len(d.PRs) > 0 {
				s += " " + strings.Join(d.PRs, " ")
			}
			if d.Patch != "" {
				s += " " + d.Patch
			}
			if d.Note != "" {
				s += "; " + oneLine(d.Note, 120)
			}
			detail("%s", s)
		}
		for _, g := range sv.Gates {
			switch {
			case g.Script != nil:
				detail("gate %s: script %s", g.Name, scriptText(g.Script))
			case g.Opens != nil && !*g.Opens:
				detail("gate %s: does not open%s", g.Name, whyText(g.Reason, g.Model, g.Usage))
				continue
			case g.Opens != nil:
				detail("gate %s: opens%s", g.Name, whyText(g.Reason, g.Model, g.Usage))
			default:
				detail("gate %s", g.Name)
			}
			if g.Question != "" {
				detail("  asked: %s", oneLine(g.Question, 160))
			}
			switch {
			case g.Waiting:
				detail("  waiting for an answer")
			case g.Answer != "":
				detail("  answered (%s): %s", g.Source, oneLine(g.Answer, 160))
			}
		}
		if sv.Route != nil {
			detail("%s", routeText(sv.Route))
		}
		resumes(i + 1)
	}
}
