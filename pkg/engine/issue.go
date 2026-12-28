package engine

import (
	"context"
	"fmt"
	"slices"
	"time"

	"github.com/ringmaster217/fctl/pkg/backlog"
	"github.com/ringmaster217/fctl/pkg/blueprint/walk"
	"github.com/ringmaster217/fctl/pkg/events"
	"github.com/ringmaster217/fctl/pkg/store"
)

// issueTimeout bounds writing back to an issue, which happens even after
// cancellation.
const issueTimeout = 30 * time.Second

func issueRef(i *store.IssueRef) backlog.Ref {
	return backlog.Ref{Owner: i.Owner, Name: i.Name, Number: i.Number}
}

// source names what an issue comment about stage speaks for: the stage, its
// worker and the worker's model. With no stage, or without a blueprint, it is
// the run's worker.
func (r *run) source(stage string) backlog.Source {
	src := backlog.Source{RunID: r.rec.ID, Worker: r.rec.Worker}
	if stage != "" && !r.p.single {
		src.Stage = stage
		if s, _ := r.p.g.StageByName(stage); s != nil {
			if w, ok := r.p.g.Worker(s); ok {
				src.Worker = w
			}
		}
	}
	if wp := r.p.workers[src.Worker]; wp != nil {
		src.Model = wp.w.Config.Harness.Model.Value
	}
	return src
}

// recordSource is source for a run known only by its record, which names no
// model, nor the worker a blueprint stage ran on.
func recordSource(rec *store.Run) backlog.Source {
	if rec.Blueprint && rec.Stage != "" {
		return backlog.Source{RunID: rec.ID, Stage: rec.Stage}
	}
	return backlog.Source{RunID: rec.ID, Worker: rec.Worker}
}

// claimIssue marks the run's issue as running before the run is recorded,
// so a token that cannot write to issues stops it with nothing started.
func (r *run) claimIssue(ctx context.Context) error {
	i := r.rec.Issue
	if err := backlog.SetStatus(ctx, r.e.Forge, issueRef(i), i.Label, backlog.Running); err != nil {
		return fmt.Errorf("claiming issue %s: %w", i, err)
	}
	r.emit(ctx, events.IssueUpdated, events.IssueData{Issue: i.String(), Status: string(backlog.Running)})
	if err := r.e.Forge.CreateIssueComment(ctx, i.Owner, i.Name, i.Number, r.masker.String(backlog.StartedComment(r.source("")))); err != nil {
		r.emit(ctx, events.IssueUpdated, events.IssueData{Issue: i.String(), Status: string(backlog.Running), Error: err.Error()})
	}
	return nil
}

// abandonIssue marks a claimed issue failed when its run could not be
// recorded.
func (r *run) abandonIssue(ctx context.Context, cause error) {
	if i := r.rec.Issue; i != nil {
		r.markIssue(ctx, backlog.Failed, backlog.FailedComment(r.source(""), i.Label, "", cause.Error(), ""))
	}
}

// reportIssue writes how the run stopped to its issue: done, failed, or the
// question of the gate it waits at.
func (r *run) reportIssue(ctx context.Context) {
	rec := r.rec
	if rec.Issue == nil {
		return
	}
	switch rec.Status {
	case store.StatusSucceeded:
		r.markIssue(ctx, backlog.Done, backlog.DoneComment(r.source(rec.Stage), prURLs(rec), rec.Delivery.Report, rec.Delivery.Note))
	case store.StatusAwaitingGate:
		r.mu.Lock()
		open, ok := r.w.OpenGate()
		var latest walk.Result
		if ok {
			latest, _ = r.w.Latest(open.Stage)
		}
		r.mu.Unlock()
		if !ok {
			return
		}
		g, _ := r.gateSpec(open.Stage, open.Gate)
		// Masked before the comment is cut to size, so a cut cannot leave
		// part of a secret behind.
		var files []backlog.File
		for _, f := range r.gateFiles(context.WithoutCancel(ctx), latest) {
			files = append(files, backlog.File{Name: f.Name, Value: f.Value, Artifact: f.Artifact, Text: f.Text})
		}
		r.markIssue(ctx, backlog.Waiting, backlog.GateComment(backlog.Gate{Source: r.source(open.Stage), Name: open.Gate,
			Attempt: open.Attempt, Prompt: g.Prompt.Value(), Outputs: g.Outputs.Value(), Summary: r.masker.String(latest.Result.Summary),
			Questions: events.MaskQuestions(latest.Result.Questions, r.masker.String), Files: files, PRs: prURLs(rec)}))
	default:
		r.markIssue(ctx, backlog.Failed, backlog.FailedComment(r.source(rec.Stage), rec.Issue.Label, rec.Reason, rec.Error, rec.Hint))
	}
}

// markIssue sets the issue's status label and adds comment, if there is
// one. Failures are reported as events and never change the run.
func (r *run) markIssue(ctx context.Context, s backlog.Status, comment string) {
	i := r.rec.Issue
	if i == nil || r.e.Forge == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), issueTimeout)
	defer cancel()
	d := events.IssueData{Issue: i.String(), Status: string(s)}
	err := backlog.SetStatus(ctx, r.e.Forge, issueRef(i), i.Label, s)
	if err == nil && comment != "" {
		err = r.e.Forge.CreateIssueComment(ctx, i.Owner, i.Name, i.Number, r.masker.String(comment))
	}
	if err != nil {
		d.Error = err.Error()
	}
	r.emit(ctx, events.IssueUpdated, d)
}

// cancelIssue marks a cancelled run's issue failed, so the backlog does not
// pick it up again until someone removes the label.
func (e *Engine) cancelIssue(ctx context.Context, rec *store.Run, comment bool) {
	i := rec.Issue
	if i == nil || e.Forge == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), issueTimeout)
	defer cancel()
	err := backlog.SetStatus(ctx, e.Forge, issueRef(i), i.Label, backlog.Failed)
	if err == nil && comment {
		// rec.Error was masked when the store saved it.
		err = e.Forge.CreateIssueComment(ctx, i.Owner, i.Name, i.Number,
			backlog.FailedComment(recordSource(rec), i.Label, rec.Reason, rec.Error, rec.Hint))
	}
	d := events.IssueData{Issue: i.String(), Status: string(backlog.Failed)}
	if err != nil {
		d.Error = err.Error()
	}
	if evs, err := e.Store.Events(ctx, rec.ID, 0); err == nil && len(evs) > 0 {
		e.Bus.Continue(rec.ID, evs[len(evs)-1].Seq)
		_ = e.Store.AppendEvents(ctx, e.Bus.Publish(events.Event{Type: events.IssueUpdated, RunID: rec.ID, Data: d}))
	}
}

// prURLs returns every pull request the run delivered to.
func prURLs(rec *store.Run) []string {
	var out []string
	add := func(prs []string) {
		for _, p := range prs {
			if !slices.Contains(out, p) {
				out = append(out, p)
			}
		}
	}
	for _, d := range rec.Deliveries {
		add(d.Delivery.PRs)
	}
	add(rec.Delivery.PRs)
	return out
}
