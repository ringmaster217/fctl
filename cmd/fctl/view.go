package main

import (
	"encoding/json"
	"fmt"
	"io"
	"strings"
	"sync"
	"time"

	"github.com/ringmaster217/fctl/pkg/events"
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
	}
	return ""
}

func usageText(u events.Usage) string {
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
type lineView struct{ w io.Writer }

func (v *lineView) event(ev events.Event) {
	if s := describe(ev); s != "" {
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
// place, and prints phase changes, messages and the outcome above it.
type liveView struct {
	w     io.Writer
	now   func() time.Time
	mu    sync.Mutex
	start time.Time
	id    string
	phase string
	tool  string
	usage events.Usage
	stop  chan struct{}
	wg    sync.WaitGroup
	frame int
}

func newLiveView(w io.Writer, now func() time.Time) *liveView {
	v := &liveView{w: w, now: now, start: now(), stop: make(chan struct{})}
	v.wg.Add(1)
	go func() {
		defer v.wg.Done()
		t := time.NewTicker(200 * time.Millisecond)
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

// draw rewrites the status line. v.mu is held.
func (v *liveView) draw() {
	v.frame++
	parts := []string{spinner[v.frame%len(spinner)]}
	if v.id != "" {
		parts = append(parts, v.id)
	}
	if v.phase != "" {
		parts = append(parts, v.phase)
	}
	if v.tool != "" {
		parts = append(parts, oneLine(v.tool, 60))
	}
	parts = append(parts, v.now().Sub(v.start).Round(time.Second).String(), usageText(v.usage))
	_, _ = fmt.Fprintf(v.w, "\r\x1b[K%s", strings.Join(parts, " · "))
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
	switch d := ev.Data.(type) {
	case events.PhaseData:
		if ev.Type == events.PhaseStarted {
			v.phase = string(d.Phase)
			v.tool = ""
		}
		if ev.Type == events.PhaseStarted {
			return
		}
	case events.ToolData:
		if ev.Type == events.ToolStarted {
			v.tool = d.Name
			if d.Input != "" {
				v.tool += ": " + d.Input
			}
		} else {
			v.tool = ""
		}
		v.draw()
		return
	case events.UsageData:
		v.usage = d.Usage
		v.draw()
		return
	case events.OutputData:
		v.tool = "setup: " + d.Command
		v.draw()
		return
	case events.RunFinishedData:
		v.usage = d.Usage
	}
	if s := describe(ev); s != "" {
		v.println(s)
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
