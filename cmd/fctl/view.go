package main

import (
	"encoding/json"
	"fmt"
	"io"
	"strings"
	"sync"
	"time"

	"github.com/ringmaster217/fctl/pkg/events"
	"github.com/ringmaster217/fctl/pkg/score"
	"github.com/ringmaster217/fctl/pkg/store"
)

// view renders a run's events.
type view interface {
	event(ev events.Event)
	// done is called once, after the last event.
	done()
}

// oneLine shortens s to one line of at most n runes.
func oneLine(s string, n int) string {
	s = strings.TrimSpace(s)
	if i := strings.IndexAny(s, "\r\n"); i >= 0 {
		s = s[:i] + " …"
	}
	if r := []rune(s); len(r) > n {
		s = string(r[:n-1]) + "…"
	}
	return s
}

// describe returns the line for ev, or "" for events the line view skips.
func describe(ev events.Event) string {
	switch d := ev.Data.(type) {
	case events.RunStartedData:
		return fmt.Sprintf("run %s started: worker %s, delivery %s (%s)", events.ShortID(ev.RunID), d.Worker, d.Mode, d.ModeSource)
	case events.PhaseData:
		switch ev.Type {
		case events.PhaseStarted:
			return string(d.Phase) + ": started"
		case events.PhaseFinished:
			if d.Note != "" {
				return string(d.Phase) + ": done (" + d.Note + ")"
			}
			return string(d.Phase) + ": done"
		case events.PhaseFailed:
			return string(d.Phase) + ": failed: " + oneLine(d.Error, 300)
		}
	case events.OutputData:
		return fmt.Sprintf("setup %d | %s", d.Index+1, d.Line)
	case events.IssueData:
		if d.Error != "" {
			return "issue " + d.Issue + ": could not mark it " + d.Status + ": " + oneLine(d.Error, 300)
		}
		return "issue " + d.Issue + ": " + d.Status
	case events.DeliveryBlockedData:
		var fs []string
		for _, f := range d.Findings {
			w := f.Secret + " in " + f.Repo + ": " + f.File
			if f.Line > 0 {
				w += fmt.Sprintf(":%d", f.Line)
			}
			fs = append(fs, w)
		}
		return "deliver: blocked: the changes contain the value of " + strings.Join(fs, ", ")
	case events.EgressStartedData:
		return fmt.Sprintf("egress (%s): only %s", egressContainer(d.Container, d.Gate), strings.Join(d.Allowed, ", "))
	case events.EgressDeniedData:
		times := ""
		if d.Count > 1 {
			times = fmt.Sprintf(", %d times", d.Count)
		}
		return fmt.Sprintf("egress (%s): denied %s:%d (%s%s)", egressContainer(d.Container, d.Gate), d.Host, d.Port, d.Rule, times)
	case events.ToolData:
		if ev.Type == events.ToolStarted {
			if d.Input != "" {
				return "tool " + d.Name + ": " + oneLine(d.Input, 120)
			}
			return "tool " + d.Name
		}
		if d.IsError {
			return "tool " + d.Name + ": error: " + oneLine(d.Output, 120)
		}
		return ""
	case events.MessageData:
		return d.Role + ": " + oneLine(d.Text, 200)
	case events.ResultData:
		s := "result (" + d.Source + "): " + oneLine(d.Summary, 200)
		if d.Note != "" {
			s += " [" + oneLine(d.Note, 120) + "]"
		}
		return s
	case events.DeliveryData:
		s := "delivery: " + d.Outcome
		if len(d.PRs) > 0 {
			s += " " + strings.Join(d.PRs, " ")
		}
		return s
	case events.RunFinishedData:
		s := fmt.Sprintf("run %s %s", events.ShortID(ev.RunID), d.Status)
		if d.Reason != "" {
			s += " (" + d.Reason + ")"
		}
		return s + " · " + usageText(d.Usage)
	case events.ScorePassData:
		s := fmt.Sprintf("scoring (pass %d, %s): %d to judge", d.Pass, d.Trigger, d.Targets)
		if d.Skipped > 0 {
			s += fmt.Sprintf(", %d left out", d.Skipped)
		}
		return s
	case events.ScoreData:
		return scoreLine(ev.Type, d)
	}
	return ""
}

// scoreLine describes a verdict or a judge error; skipped targets get no
// line.
func scoreLine(t events.Type, d events.ScoreData) string {
	tg := score.Target{Kind: d.Target, Stage: d.Stage, Scope: d.Scope, Worker: d.Worker, Attempt: d.Attempt}
	head := "score " + d.Scorer + " [" + tg.Label() + "]: "
	switch t {
	case events.ScoreRecorded:
		verdict := "fail"
		if d.Passed {
			verdict = "pass"
		}
		s := fmt.Sprintf("%s%s (%g, %s)", head, d.Label, d.Score, verdict)
		if d.Reason != "" {
			s += ": " + oneLine(d.Reason, 160)
		}
		return s
	case events.ScoreFailed:
		return head + "judge error: " + oneLine(d.Error, 200)
	}
	return ""
}

func usageText(u events.Usage) string {
	if u.CostUnknown {
		return tokens(u.Total()) + " tokens · cost unknown"
	}
	return fmt.Sprintf("%s tokens · $%.2f", tokens(u.Total()), u.CostUSD)
}

func tokens(n int64) string {
	switch {
	case n >= 1_000_000:
		return fmt.Sprintf("%.1fM", float64(n)/1e6)
	case n >= 10_000:
		return fmt.Sprintf("%.0fk", float64(n)/1e3)
	case n >= 1_000:
		return fmt.Sprintf("%.1fk", float64(n)/1e3)
	}
	return fmt.Sprint(n)
}

// lineView prints one line per event (when the output is not a terminal).
type lineView struct {
	w  io.Writer
	ri *runInfo
}

func (v *lineView) event(ev events.Event) {
	if v.ri == nil {
		v.ri = newRunInfo()
	}
	if s := v.ri.line(ev); s != "" {
		_, _ = fmt.Fprintln(v.w, s)
	}
}

func (v *lineView) done() {}

// jsonView prints every event as an NDJSON line.
type jsonView struct{ w io.Writer }

func (v *jsonView) event(ev events.Event) {
	b, err := json.Marshal(ev)
	if err == nil {
		_, _ = fmt.Fprintf(v.w, "%s\n", b)
	}
}

func (v *jsonView) done() {}

// liveView keeps a status line at the bottom of the terminal, redrawn in
// place, and prints phase changes, messages and the outcome above it. In a
// blueprint run the status line shows the stage path so far and each
// running stage (several for a parallel scope) with its phase.
type liveView struct {
	w     io.Writer
	now   func() time.Time
	mu    sync.Mutex
	start time.Time
	id    string
	tool  string
	phase string
	ri    *runInfo
	st    *stageStatus
	final *events.Usage
	stop  chan struct{}
	wg    sync.WaitGroup
	frame int
}

func newLiveView(w io.Writer, now func() time.Time) *liveView {
	return startLiveView(w, now, 200*time.Millisecond)
}

// startLiveView returns a live view that redraws every tick; 0 redraws
// only on events (for tests).
func startLiveView(w io.Writer, now func() time.Time, tick time.Duration) *liveView {
	v := &liveView{w: w, now: now, start: now(), stop: make(chan struct{}), ri: newRunInfo(), st: newStageStatus()}
	if tick <= 0 {
		return v
	}
	v.wg.Add(1)
	go func() {
		defer v.wg.Done()
		t := time.NewTicker(tick)
		defer t.Stop()
		for {
			select {
			case <-v.stop:
				return
			case <-t.C:
				v.mu.Lock()
				v.draw()
				v.mu.Unlock()
			}
		}
	}()
	return v
}

var spinner = []string{"⠋", "⠙", "⠹", "⠸", "⠼", "⠴", "⠦", "⠧", "⠇", "⠏"}

// status is the status line's text. v.mu is held.
func (v *liveView) status() string {
	parts := []string{spinner[v.frame%len(spinner)]}
	if v.id != "" {
		parts = append(parts, v.id)
	}
	if v.ri.blueprint {
		if s := v.st.text(v.ri); s != "" {
			parts = append(parts, s)
		}
	} else if v.phase != "" {
		parts = append(parts, v.phase)
	}
	if v.tool != "" {
		parts = append(parts, oneLine(v.tool, 60))
	}
	u := v.st.usage()
	if v.final != nil {
		u = *v.final
	}
	parts = append(parts, v.now().Sub(v.start).Round(time.Second).String(), usageText(u))
	return strings.Join(parts, " · ")
}

// draw rewrites the status line. v.mu is held.
func (v *liveView) draw() {
	v.frame++
	_, _ = fmt.Fprintf(v.w, "\r\x1b[K%s", v.status())
}

// println prints a permanent line above the status line. v.mu is held.
func (v *liveView) println(s string) {
	_, _ = fmt.Fprintf(v.w, "\r\x1b[K%s\n", s)
	v.draw()
}

func (v *liveView) event(ev events.Event) {
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.id == "" {
		v.id = events.ShortID(ev.RunID)
	}
	v.st.observe(ev)
	line := v.ri.line(ev)
	who := ""
	if name := v.ri.stages[attemptOf(ev)]; v.ri.blueprint && name != "" {
		who = name + ": "
	}
	switch d := ev.Data.(type) {
	case events.PhaseData:
		if ev.Type == events.PhaseStarted || ev.Type == events.PhaseFinished && v.ri.blueprint {
			// A blueprint run's status line shows each stage's phase; the
			// lines above it are the stages, decisions and deliveries.
			if ev.Type == events.PhaseStarted {
				v.phase = string(d.Phase)
				v.tool = ""
			}
			v.draw()
			return
		}
	case events.ToolData:
		if ev.Type == events.ToolStarted {
			v.tool = who + d.Name
			if d.Input != "" {
				v.tool += ": " + d.Input
			}
		} else {
			v.tool = ""
		}
		v.draw()
		return
	case events.UsageData:
		v.draw()
		return
	case events.OutputData:
		v.tool = who + "setup: " + d.Command
		v.draw()
		return
	case events.ScriptOutputData:
		v.tool = who + "script: " + d.Line
		v.draw()
		return
	case events.StageFinishedData, events.StageFailedData:
		v.tool = ""
	case events.ResultData:
		if v.ri.blueprint {
			// The stage's finished line carries its summary.
			v.draw()
			return
		}
	case events.RunFinishedData:
		u := d.Usage
		v.final = &u
	case events.ScorePassData:
		v.phase, v.tool = "scoring", ""
	}
	if line != "" {
		v.println(line)
	}
}

// hold stops redrawing and clears the status line, so a prompt can use the
// terminal; the returned function starts redrawing again.
func (v *liveView) hold() func() {
	v.mu.Lock()
	_, _ = fmt.Fprint(v.w, "\r\x1b[K")
	return func() {
		v.draw()
		v.mu.Unlock()
	}
}

func (v *liveView) done() {
	close(v.stop)
	v.wg.Wait()
	_, _ = fmt.Fprint(v.w, "\r\x1b[K")
}

// writeOutcome prints how the run ended: pull requests, the export
// directory and its commands, or the report.
func writeOutcome(w io.Writer, rec *store.Run) {
	d := rec.Delivery
	switch {
	case len(d.PRs) > 0 && d.Outcome == "pushed":
		_, _ = fmt.Fprintf(w, "Pushed to %s\n", strings.Join(d.PRs, ", "))
	case len(d.PRs) > 0:
		for _, u := range d.PRs {
			_, _ = fmt.Fprintf(w, "Pull request: %s\n", u)
		}
	case d.PatchDir != "":
		_, _ = fmt.Fprintf(w, "Exported to %s\n", d.PatchDir)
	}
	if len(d.Branches) > 0 && len(d.PRs) == 0 {
		_, _ = fmt.Fprintf(w, "Pushed branches: %s\n", strings.Join(d.Branches, ", "))
	}
	if d.Report != "" && d.PatchDir == "" && len(d.PRs) == 0 {
		_, _ = fmt.Fprintf(w, "\n%s\n", strings.TrimSpace(d.Report))
	}
	if d.Note != "" {
		_, _ = fmt.Fprintf(w, "\nNote: %s\n", d.Note)
	}
}

// egressContainer names the container of an egress event.
func egressContainer(container, gate string) string {
	if gate != "" {
		return container + " gate " + gate
	}
	return container
}
