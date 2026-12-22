package engine

import (
	"context"
	"fmt"
	"maps"
	"strings"

	"github.com/ringmaster217/fctl/pkg/blueprint/walk"
	"github.com/ringmaster217/fctl/pkg/deliver"
	"github.com/ringmaster217/fctl/pkg/events"
	"github.com/ringmaster217/fctl/pkg/sandbox"
	"github.com/ringmaster217/fctl/pkg/spec"
	"github.com/ringmaster217/fctl/pkg/store"
	"github.com/ringmaster217/fctl/pkg/workspace"
)

// stageMode resolves a blueprint stage's delivery mode: the flag, the
// stage's x-fctl.delivery (or its nearest enclosing scope stage's), the
// stage worker's, the factory default.
func (p *plan) stageMode(req TaskRequest, stage string) deliver.Mode {
	if p.single || stage == "" {
		return p.mode
	}
	s, _ := p.g.StageByName(stage)
	if s == nil {
		return p.mode
	}
	in := deliver.ModeInput{Flag: req.Deliver, PR: req.PR, Factory: p.f.XFctl()}
	for at := s; at != nil; {
		if d := p.f.StageXFctl(at).Delivery; d.IsSet() {
			in.Stage = d
			break
		}
		sc := p.g.Parent(at)
		if sc == nil {
			break
		}
		at = sc.ScopeStage()
	}
	if name, ok := p.g.Worker(s); ok {
		if sw, ok := p.f.Worker(name); ok {
			in.Worker = p.f.WorkerXFctl(sw)
		}
	}
	m, err := deliver.ResolveMode(in)
	if err != nil {
		return p.mode // the run's flags already resolved without error
	}
	if m.Mode == spec.DeliveryUpdatePR {
		m.PR = p.mode.PR
	}
	return m
}

// deliver delivers after a stage, or closes the run with a report.
func (r *run) deliver(ctx context.Context, a walk.Action) error {
	n := a.Attempt
	r.phase(ctx, events.PhaseDeliver, n)
	m := r.p.stageMode(r.req, a.Stage)
	r.mu.Lock()
	heads := r.w.Heads()
	earlier := r.w.Deliveries()
	r.mu.Unlock()
	note := ""
	if a.Final && !r.p.single && len(heads) > 0 {
		// The walk ended with changes no stage's mode delivered.
		m = deliver.Mode{Mode: spec.DeliveryReport, Source: m.Source}
	}
	ws := r.live
	if !r.p.single && len(heads) > 0 && (ws == nil || !maps.Equal(liveHeads(ws), heads)) && m.Mode != spec.DeliveryReport {
		// The latest workspace is gone (a resumed run) or is not at the
		// walk's latest commits (a readOnly stage ran last): rebuild one
		// from the latest bundle.
		rws, err := r.restoreForDelivery(ctx, n)
		if err != nil {
			return &attemptError{n: n, err: fail(ReasonDelivery, events.PhaseDeliver, err)}
		}
		ws = rws
	}
	req := deliver.Request{
		RunID: r.rec.ID, Mode: m.Mode, Repos: r.p.repos, Bases: r.bases(),
		Task: r.req.Task, Factory: r.rec.Factory, FactoryCommit: r.rec.FactoryCommit, FactoryDirty: r.rec.FactoryDirty,
		OutDir: r.req.OutDir, PR: m.PR, Token: r.e.GitHubToken, Image: r.e.HelperImage, Mask: r.masker.String,
		Stage: a.Stage,
	}
	for _, d := range earlier {
		req.Earlier = append(req.Earlier, deliver.EarlierPRs(d.PRs, d.Branches)...)
		if d.Outcome == deliver.OutcomeExported {
			req.Overwrite = true
		}
	}
	if ws != nil {
		req.Changes, req.Result, req.Volumes = ws.changes, ws.result, ws.vols
	}
	if res, ok := r.latestResult(a.Stage); ok && (ws == nil || ws.stage != a.Stage) {
		req.Result = deliver.Result{Summary: res.Result.Summary}
		if res.Result.PRTitle != "" {
			req.Result.PR = &deliver.PRText{Title: res.Result.PRTitle, Body: res.Result.PRBody}
		}
	}
	if !r.p.single && m.Mode == spec.DeliveryReport && len(heads) > 0 {
		note = "changes were made but never delivered: no stage after them delivers code (report mode); the bundle is kept with the run"
	}
	d := &deliver.Deliverer{Backend: r.e.Backend, Forge: r.e.Forge}
	del, err := d.Deliver(ctx, req)
	if note != "" && !strings.Contains(del.Note, "never delivered") {
		del.Note = note
	}
	if ws != r.live {
		r.removeWorkspace(ctx, ws)
	}
	r.mu.Lock()
	changed := r.rec.Delivery.Changed
	r.rec.Delivery = del
	r.rec.Delivery.Changed = del.Changed || changed || len(heads) > 0
	if !r.p.single {
		r.rec.Deliveries = append(r.rec.Deliveries, store.StageDelivery{Stage: a.Stage, Attempt: n, Mode: string(m.Mode), Delivery: del})
	}
	r.mu.Unlock()
	data := events.DeliveryData{Mode: string(m.Mode), Outcome: del.Outcome, PRs: del.PRs, Branches: del.Branches, PatchDir: del.PatchDir,
		Stage: a.Stage, Attempt: n, Note: del.Note}
	if !r.p.single {
		data.ModeSource = m.Source
	}
	if err != nil {
		data.Error = err.Error()
	}
	r.emit(ctx, events.DeliveryDone, data)
	if err != nil {
		return &attemptError{n: n, err: fail(ReasonDelivery, events.PhaseDeliver, err)}
	}
	r.phaseDone(ctx, events.PhaseDeliver, n, del.Outcome)
	r.save(ctx)
	return nil
}

func (r *run) latestResult(stage string) (walk.Result, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.w.Latest(stage)
}

// liveHeads are the commits a kept workspace's changes end at.
func liveHeads(ws *attemptWorkspace) map[string]string {
	out := map[string]string{}
	for _, c := range ws.changes {
		if c.Changed {
			out[c.Dir] = c.Head
		}
	}
	return out
}

// restoreForDelivery clones a workspace from the walk's latest bundle and
// commits it, which yields the cumulative changes to deliver.
func (r *run) restoreForDelivery(ctx context.Context, n int) (*attemptWorkspace, error) {
	r.removeWorkspace(ctx, r.live)
	r.live = nil
	vols := attemptVolumes(r.rec.ID, n, false, "")
	for _, v := range []string{vols.Workspace, vols.State, vols.Out} {
		if err := r.e.Backend.RemoveVolume(ctx, v); err != nil {
			return nil, err
		}
		if err := r.e.Backend.CreateVolume(ctx, sandbox.Volume{Name: v, RunID: r.rec.ID}); err != nil {
			return nil, err
		}
	}
	ws := &attemptWorkspace{n: n, vols: vols}
	r.mu.Lock()
	from := r.w.Bundle()
	r.mu.Unlock()
	restore, err := r.restores(ctx, from)
	if err != nil {
		r.removeWorkspace(ctx, ws)
		return nil, err
	}
	if _, err := workspace.Clone(ctx, r.e.Backend, workspace.CloneRequest{RunID: r.rec.ID, Volumes: vols, Repos: r.restoreRepos(),
		Token: r.e.GitHubToken, Image: r.e.HelperImage, Restore: restore}); err != nil {
		r.removeWorkspace(ctx, ws)
		return nil, fmt.Errorf("restoring the workspace to deliver: %w", err)
	}
	changes, err := workspace.Commit(ctx, r.e.Backend, workspace.CommitRequest{RunID: r.rec.ID, Volumes: vols, Bases: r.bases(),
		Identity: r.p.ident, Image: r.e.HelperImage})
	if err != nil {
		r.removeWorkspace(ctx, ws)
		return nil, fmt.Errorf("restoring the workspace to deliver: %w", err)
	}
	ws.changes = changes
	return ws, nil
}

// noteUndelivered records, when a blueprint run ends, that changes made
// after its last delivery were never delivered.
func (r *run) noteUndelivered() {
	if r.p.single {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if !r.w.Undelivered() || len(r.w.Deliveries()) == 0 {
		return
	}
	const note = "changes made after the last delivery were never delivered (the stages that made them ran in report mode); the bundle is kept with the run"
	if !strings.Contains(r.rec.Delivery.Note, "never delivered") {
		r.rec.Delivery.Note = joinNote(r.rec.Delivery.Note, note)
	}
}

func joinNote(a, b string) string {
	if a == "" {
		return b
	}
	return a + "; " + b
}
