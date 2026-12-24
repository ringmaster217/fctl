// Package score judges finished runs against scorer rubrics. It lists what
// each scorer targets in a run (Targets), builds each judge's input from the
// run's stored artifacts only (Dossier), asks a judge (a classification
// model call, or a sandboxed agent session through AgentRunner), and records
// every verdict as a scoring pass in the store (Pass).
//
// Nothing here changes the judged run: scores, their events and the judges'
// artifacts sit beside it, and a scoring failure never touches its status.
package score

import (
	"context"
	"io"
	"slices"
	"strings"

	"github.com/ringmaster217/fctl/pkg/events"
	"github.com/ringmaster217/fctl/pkg/store"
)

// Attempt statuses in a History.
const (
	AttemptFinished = "finished"
	AttemptFailed   = "failed"
	AttemptSkipped  = "skipped"
	AttemptRunning  = "running" // started, never finished (a crash or Ctrl-C)
)

// Attempt is one stage attempt as the run's log shows it.
type Attempt struct {
	N         int
	Stage     string
	Scope     string
	Worker    string
	Kind      string // events.KindInline, KindChild, KindScript or KindScope
	Status    string
	Result    events.StageResult
	Source    string // where the result came from (result.json, final-message, script)
	Changed   bool
	Discarded bool
	// From is the bundle artifact the attempt started from and Bundle the
	// one it left; "" means the bases and no change.
	From, Bundle string
	Usage        events.Usage
	Duration     int64
	// Inner lists the attempts inside a scope stage's nested scope, in
	// order, nested scopes included.
	Inner []int
	// Files maps artifact kinds to stored artifact names (see
	// store.Attempts). A run without a blueprint uses M1's names.
	Files map[string]string
}

// History is a run as its record, event log and artifacts show it.
type History struct {
	Run *store.Run
	// Single is set for a run without a blueprint (a foreman-only factory,
	// --worker, or any M1 run): one attempt with M1's artifact names.
	Single    bool
	Attempts  []*Attempt
	Scripts   []events.ScriptData
	Artifacts []store.ArtifactInfo
}

// Attempt returns attempt n.
func (h *History) Attempt(n int) (*Attempt, bool) {
	i := slices.IndexFunc(h.Attempts, func(a *Attempt) bool { return a.N == n })
	if i < 0 {
		return nil, false
	}
	return h.Attempts[i], true
}

// HasArtifact reports whether the run stored an artifact called name.
func (h *History) HasArtifact(name string) bool {
	return slices.ContainsFunc(h.Artifacts, func(a store.ArtifactInfo) bool { return a.Name == name })
}

// CodeAfter is the bundle artifact holding the code a target left: the
// attempt's own bundle, or the one it started from when it changed
// nothing; a scope stage's last inner attempt's; for the whole task, the
// run's final bundle. "" means the bases.
func (h *History) CodeAfter(t Target) string {
	if h.Single {
		if h.HasArtifact(store.ArtifactBundle) || h.hasFinalBundles() {
			return store.ArtifactBundle
		}
		return ""
	}
	if t.Kind == store.TargetTask {
		last := ""
		for _, at := range h.Attempts {
			if at.Status == AttemptFinished && at.Bundle != "" {
				last = at.Bundle
			}
		}
		return last
	}
	at, ok := h.Attempt(t.Attempt)
	if !ok {
		return ""
	}
	for at.Kind == events.KindScope && at.Bundle == "" && len(at.Inner) > 0 {
		inner, ok := h.Attempt(at.Inner[len(at.Inner)-1])
		if !ok {
			break
		}
		at = inner
	}
	if at.Bundle != "" {
		return at.Bundle
	}
	return at.From
}

// hasFinalBundles reports whether an M1 run with several repositories
// stored final-<dir>.bundle files.
func (h *History) hasFinalBundles() bool {
	return slices.ContainsFunc(h.Artifacts, func(a store.ArtifactInfo) bool {
		return strings.HasPrefix(a.Name, "final-") && strings.HasSuffix(a.Name, ".bundle")
	})
}

// Load reads a run's history from the store.
func Load(ctx context.Context, st store.Store, run *store.Run) (*History, error) {
	evs, err := st.Events(ctx, run.ID, 0)
	if err != nil {
		return nil, err
	}
	arts, err := st.Artifacts(ctx, run.ID)
	if err != nil {
		return nil, err
	}
	return Build(run, evs, arts), nil
}

// Build makes a history from a run's record, events and artifact list.
func Build(run *store.Run, evs []events.Event, arts []store.ArtifactInfo) *History {
	h := &History{Run: run, Single: !run.Blueprint, Artifacts: arts}
	byN := map[int]*Attempt{}
	var open []*Attempt // scope stages whose scope is open, innermost last
	for _, ev := range evs {
		switch d := ev.Data.(type) {
		case events.StageStartedData:
			at := byN[d.Attempt]
			if at == nil {
				at = &Attempt{N: d.Attempt}
				byN[d.Attempt] = at
				h.Attempts = append(h.Attempts, at)
			}
			at.Stage, at.Scope, at.Worker, at.Kind, at.Status, at.From = d.Stage, d.Scope, d.Worker, d.Kind, AttemptRunning, d.From
			for _, o := range open {
				if inScope(d.Scope, joinScope(o.Scope, o.Stage)) && !slices.Contains(o.Inner, d.Attempt) {
					o.Inner = append(o.Inner, d.Attempt)
				}
			}
			if d.Kind == events.KindScope {
				open = append(open, at)
			}
		case events.ScopeData:
			if ev.Type != events.ScopeExited {
				continue
			}
			if at := byN[d.Attempt]; at != nil {
				at.Status = AttemptFinished
				open = slices.DeleteFunc(open, func(o *Attempt) bool { return o.N == d.Attempt })
			}
		case events.StageFinishedData:
			if at := byN[d.Attempt]; at != nil {
				at.Status, at.Result, at.Source = AttemptFinished, d.Result, d.Source
				at.Changed, at.Discarded, at.Usage, at.Duration, at.Bundle = d.Changed, d.Discarded, d.Usage, d.Duration, d.Bundle
			}
		case events.StageFailedData:
			if at := byN[d.Attempt]; at != nil {
				at.Status, at.Usage = AttemptFailed, d.Usage
			}
			for _, o := range open {
				o.Status = AttemptFailed
			}
		case events.StageSkippedData:
			at := &Attempt{N: d.Attempt, Stage: d.Stage, Scope: d.Scope, Status: AttemptSkipped}
			if byN[d.Attempt] == nil {
				byN[d.Attempt] = at
				h.Attempts = append(h.Attempts, at)
			}
		case events.ScriptData:
			h.Scripts = append(h.Scripts, d)
		}
	}
	if h.Single {
		h.single(evs)
	}
	files := map[int]store.Attempt{}
	for _, a := range store.Attempts(arts) {
		files[a.N] = a
	}
	for _, at := range h.Attempts {
		if h.Single {
			continue
		}
		at.Files = files[at.N].Files
		if at.Files == nil {
			at.Files = map[string]string{}
		}
	}
	return h
}

// single shapes the history of a run without a blueprint: one attempt of
// the run's worker, with M1's artifact names. An M1 log has no stage events.
func (h *History) single(evs []events.Event) {
	run := h.Run
	var at *Attempt
	if len(h.Attempts) > 0 {
		at = h.Attempts[0]
		h.Attempts = h.Attempts[:1]
	} else {
		at = &Attempt{N: 1, Stage: run.Worker, Worker: run.Worker, Kind: events.KindChild, Usage: run.Usage}
		switch run.Status {
		case store.StatusSucceeded:
			at.Status = AttemptFinished
		case store.StatusFailed, store.StatusCancelled:
			at.Status = AttemptFailed
		default:
			at.Status = AttemptRunning
		}
		at.Changed = run.Delivery.Changed
		for _, ev := range evs {
			if d, ok := ev.Data.(events.ResultData); ok {
				at.Result.Summary, at.Source = d.Summary, d.Source
			}
		}
		h.Attempts = []*Attempt{at}
	}
	if at.Worker == "" {
		at.Worker = run.Worker
	}
	at.Files = map[string]string{}
	for kind, name := range map[string]string{
		store.KindTranscript: store.ArtifactTranscript,
		store.KindResult:     store.ArtifactResult,
		store.KindSetupLog:   store.ArtifactSetupLog,
	} {
		if h.HasArtifact(name) {
			at.Files[kind] = name
		}
	}
}

func joinScope(parent, stage string) string {
	if parent == "" {
		return stage
	}
	return parent + "/" + stage
}

// inScope reports whether scope is path or nested inside it.
func inScope(scope, path string) bool {
	return scope == path || strings.HasPrefix(scope, path+"/")
}

// readArtifact returns a stored artifact's contents, or nil when it is
// missing.
func readArtifact(ctx context.Context, st store.Store, runID, name string) []byte {
	if name == "" {
		return nil
	}
	rc, err := st.OpenArtifact(ctx, runID, name)
	if err != nil {
		return nil
	}
	defer func() { _ = rc.Close() }()
	b, err := io.ReadAll(rc)
	if err != nil {
		return nil
	}
	return b
}
