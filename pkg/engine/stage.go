package engine

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/ringmaster217/fctl/pkg/blueprint/walk"
	"github.com/ringmaster217/fctl/pkg/deliver"
	"github.com/ringmaster217/fctl/pkg/events"
	"github.com/ringmaster217/fctl/pkg/harness"
	"github.com/ringmaster217/fctl/pkg/resolve"
	"github.com/ringmaster217/fctl/pkg/sandbox"
	"github.com/ringmaster217/fctl/pkg/secrets"
	"github.com/ringmaster217/fctl/pkg/store"
	"github.com/ringmaster217/fctl/pkg/workspace"
)

// attemptError wraps a step error with the attempt it happened in.
type attemptError struct {
	n   int
	err error
}

func (a *attemptError) Error() string { return a.err.Error() }
func (a *attemptError) Unwrap() error { return a.err }

// attemptWorkspace is a stage attempt's workspace, kept after the attempt
// until its code is delivered or the next attempt starts.
type attemptWorkspace struct {
	n       int
	stage   string
	vols    workspace.Volumes
	changes []workspace.Change // cumulative from the bases
	result  deliver.Result
}

// stageInput is one stage attempt to run.
type stageInput struct {
	a        walk.Action
	n        int
	wp       *workerPlan
	prompt   string
	readOnly bool
	// home is the harness-state volume; resumeID the session to continue
	// (inline stages only).
	home     string
	resumeID string
	// handoff, when set, is why resumeID cannot be resumed: the stage
	// starts a fresh session with a handoff prompt instead.
	handoff string
	// fromHeads are the HEADs the attempt starts from (its thread's latest).
	fromHeads map[string]string
}

// stageOutput is what one stage attempt produced.
type stageOutput struct {
	col       deliver.Collected
	res       harness.Result
	ws        *attemptWorkspace
	bundle    string // artifact key of the new cumulative bundle; "" when the stage changed nothing
	heads     map[string]string
	changed   bool
	discarded bool
}

// attemptVolumes names the volumes of attempt n. Stages that run one at a
// time reuse the run's volume names, emptied first; parallel jobs get their
// own.
func attemptVolumes(runID string, n int, job bool, home string) workspace.Volumes {
	v := workspace.VolumesFor(runID)
	if job {
		suffix := fmt.Sprintf("-%d", n)
		v.Workspace += suffix
		v.State += suffix
		v.Out += suffix
	}
	v.Home = home
	return v
}

// artifact names an attempt's artifact. Runs without a blueprint keep M1's
// names.
func (r *run) artifact(n int, stage, kind string) string {
	if r.p.single {
		switch kind {
		case store.KindTranscript:
			return store.ArtifactTranscript
		case store.KindResult:
			return store.ArtifactResult
		case store.KindSetupLog:
			return store.ArtifactSetupLog
		case store.KindEgress:
			return store.ArtifactEgress
		}
	}
	return store.AttemptArtifact(n, stage, kind)
}

// bundleArtifact returns the artifact holding dir's bundle in the bundle set
// key: key itself with one repository, and key with the directory before
// ".bundle" with several ("003-implement.app.bundle", or M1's
// "final-app.bundle").
func bundleArtifact(key, dir string, several bool) string {
	if !several {
		return key
	}
	if key == store.ArtifactBundle {
		return "final-" + dir + ".bundle"
	}
	return strings.TrimSuffix(key, ".bundle") + "." + dir + ".bundle"
}

func shortHash(s string) string {
	h := sha256.Sum256([]byte(s))
	return hex.EncodeToString(h[:4])
}

func (r *run) writeArtifact(ctx context.Context, name string, data []byte) {
	if w, err := r.e.Store.CreateArtifact(ctx, r.rec.ID, name); err == nil {
		_, _ = w.Write(data)
		_ = w.Close()
	}
}

// storePrompt saves a blueprint stage attempt's prompt, redacted, so runs
// show and a later debugging session can see exactly what the agent got.
func (r *run) storePrompt(ctx context.Context, n int, stage, prompt string) {
	if r.p.single {
		return
	}
	r.writeArtifact(ctx, store.AttemptArtifact(n, stage, store.KindPrompt), []byte(r.masker.String(prompt)))
}

func (r *run) readArtifact(ctx context.Context, name string) ([]byte, error) {
	rc, err := r.e.Store.OpenArtifact(ctx, r.rec.ID, name)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rc.Close() }()
	return io.ReadAll(rc)
}

// resetVolumes empties and creates an attempt's workspace, state and out
// volumes, and creates its home volume if needed.
func (r *run) resetVolumes(ctx context.Context, v workspace.Volumes, keepHome bool) error {
	for _, n := range []string{v.Workspace, v.State, v.Out} {
		if err := r.e.Backend.RemoveVolume(ctx, n); err != nil {
			return err
		}
		if err := r.e.Backend.CreateVolume(ctx, sandbox.Volume{Name: n, RunID: r.rec.ID}); err != nil {
			return err
		}
	}
	if err := r.e.Backend.CreateVolume(ctx, sandbox.Volume{Name: v.Home, RunID: r.rec.ID, Keep: keepHome}); err != nil {
		return err
	}
	r.mu.Lock()
	r.homes[v.Home] = true
	r.mu.Unlock()
	return nil
}

// removeWorkspace removes a finished attempt's workspace, state and out
// volumes (kept with --keep-sandbox).
func (r *run) removeWorkspace(ctx context.Context, ws *attemptWorkspace) {
	if ws == nil || r.req.KeepSandbox {
		return
	}
	c := context.WithoutCancel(ctx)
	for _, n := range []string{ws.vols.Workspace, ws.vols.State, ws.vols.Out} {
		_ = r.e.Backend.RemoveVolume(c, n)
	}
}

// pull pulls a runner image once per run.
func (r *run) pull(ctx context.Context, rn workspace.Runner) error {
	r.mu.Lock()
	done := r.pulled[rn.Image+"|"+rn.Platform]
	r.mu.Unlock()
	if done {
		return nil
	}
	lookup := func(name string) (string, error) {
		ss, err := secrets.Require(r.e.Secrets, []string{name})
		if err != nil {
			return "", err
		}
		return ss[0].Value, nil
	}
	if err := rn.Pull(ctx, r.e.Backend, lookup); err != nil {
		return err
	}
	r.mu.Lock()
	r.pulled[rn.Image+"|"+rn.Platform] = true
	r.mu.Unlock()
	return nil
}

// prepare makes a harness available for a platform once per run.
func (r *run) prepare(ctx context.Context, h harness.Harness, platform string) (harness.Install, error) {
	key := h.Type() + "|" + platform
	r.mu.Lock()
	inst, ok := r.prepared[key]
	r.mu.Unlock()
	if ok {
		return inst, nil
	}
	inst, err := h.Prepare(ctx, r.e.Backend, platform)
	if err != nil {
		return inst, err
	}
	r.mu.Lock()
	r.prepared[key] = inst
	r.mu.Unlock()
	return inst, nil
}

// restores returns how each repository starts: from the latest bundle when
// it changed, else from its base commit. Nil before the first clone.
func (r *run) restores(ctx context.Context, from string) (map[string]workspace.Restore, error) {
	bases := r.bases()
	if len(bases) == 0 {
		return nil, nil
	}
	out := map[string]workspace.Restore{}
	several := len(bases) > 1
	for _, b := range bases {
		rs := workspace.Restore{Base: b.SHA}
		if from != "" {
			data, err := r.readArtifact(ctx, bundleArtifact(from, b.Dir, several))
			switch {
			case err == nil:
				rs.Bundle = data
			case !errors.Is(err, os.ErrNotExist) && !errors.Is(err, store.ErrNotFound):
				return nil, fmt.Errorf("reading the bundle %s: %w", from, err)
			}
		}
		out[b.Dir] = rs
	}
	return out, nil
}

// restoreRepos are the repositories for a clone restored from bundles: on
// the branch the first stage was cloned from.
func (r *run) restoreRepos() []workspace.Repo {
	repos := slices.Clone(r.p.repos)
	for i := range repos {
		for _, b := range r.bases() {
			if b.Dir == repos[i].Dir && repos[i].Branch == "" {
				repos[i].Branch = b.Branch
			}
		}
	}
	return repos
}

func (r *run) bases() []store.Base {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.rec.Bases
}

// boxRequest is a container to start on a fresh workspace: an agent's or a
// script's.
type boxRequest struct {
	n        int
	name     string // the stage (or gate) the setup log is named for
	wp       *workerPlan
	from     string // the bundle to restore; "" for the bases
	vols     workspace.Volumes
	keepHome bool
	// agent prepares the harness and mounts its install; a script's
	// container gets neither.
	agent bool
	// quiet emits no phase events (a gate's script, which belongs to an
	// attempt whose phases already ran).
	quiet bool
	// ref and gate name the stage attempt (and script gate) for egress
	// events.
	ref  events.StageRef
	gate string
}

// box is a started container on a fresh, set-up workspace.
type box struct {
	sb      sandbox.Sandbox
	workDir string
	inst    harness.Install
}

// openBox clones (or restores) a fresh workspace and starts a container on
// it from the worker's runner, after setupCommands. The caller removes the
// container.
func (r *run) openBox(ctx context.Context, br boxRequest) (*box, error) {
	n, wp, vols := br.n, br.wp, br.vols
	phase := func(p events.Phase) {
		if !br.quiet {
			r.phase(ctx, p, n)
		}
	}
	done := func(p events.Phase, note string) {
		if !br.quiet {
			r.phaseDone(ctx, p, n, note)
		}
	}

	// Clone.
	phase(events.PhaseClone)
	if err := r.resetVolumes(ctx, vols, br.keepHome); err != nil {
		return nil, fail(ReasonSandbox, events.PhaseClone, err)
	}
	if err := r.pull(ctx, wp.runner); err != nil {
		return nil, fail(ReasonSandbox, events.PhaseClone, err)
	}
	restore, err := r.restores(ctx, br.from)
	if err != nil {
		return nil, fail(ReasonClone, events.PhaseClone, err)
	}
	first := restore == nil
	if first && len(r.p.pins) > 0 {
		// A benchmark trial's first clone starts pinned repositories at
		// their commits; the bases it records keep them there.
		restore = map[string]workspace.Restore{}
		for dir, sha := range r.p.pins {
			restore[dir] = workspace.Restore{Base: sha, Pinned: true}
		}
	}
	repos := r.p.repos
	if restore != nil {
		repos = r.restoreRepos()
	}
	bases, err := workspace.Clone(ctx, r.e.Backend, workspace.CloneRequest{RunID: r.rec.ID, Volumes: vols, Repos: repos, Token: r.e.GitHubToken,
		Image: r.e.HelperImage, Restore: restore})
	if err != nil {
		return nil, fail(ReasonClone, events.PhaseClone, err)
	}
	if first {
		if r.req.Bench != nil {
			for i := range bases {
				_, pinned := r.p.pins[bases[i].Dir]
				bases[i].Unpinned = !pinned
			}
		}
		// The first clone records the bases. Parallel jobs that clone
		// together keep the first one's.
		r.mu.Lock()
		if len(r.rec.Bases) == 0 {
			r.rec.Bases = bases
		}
		r.mu.Unlock()
		r.save(ctx)
	}
	done(events.PhaseClone, plural(len(bases), "repository", "repositories"))

	// Setup, in the agent (or script) container.
	phase(events.PhaseSetup)
	b := &box{workDir: workspace.WorkDir(r.p.repos)}
	env := map[string]string{}
	mounts := []sandbox.Mount{
		{Volume: vols.Workspace, Target: workspace.WorkspaceRoot},
		{Volume: vols.Home, Target: sandbox.Home},
		{Volume: vols.State, Target: workspace.StateRoot},
		{Volume: vols.Out, Target: path.Dir(deliver.ResultPath)},
	}
	if br.agent {
		if b.inst, err = r.prepare(ctx, wp.harness, wp.runner.Platform); err != nil {
			return nil, fail(ReasonSandbox, events.PhaseSetup, err)
		}
		maps.Copy(env, b.inst.Env)
		mounts = append(mounts, b.inst.Mounts...)
	}
	maps.Copy(env, r.p.ident.Env())
	container := events.EgressScript
	if br.agent {
		container = events.EgressAgent
	}
	b.sb, err = r.e.Backend.Start(ctx, sandbox.Spec{RunID: r.rec.ID, Role: sandbox.RoleAgent, Image: wp.runner.Image, Platform: wp.runner.Platform,
		Mounts: mounts, Env: env, WorkDir: b.workDir, Limits: wp.runner.Limits, Egress: r.egressSpec(ctx, wp, br.ref, br.name, br.gate, container)})
	if err != nil {
		return nil, fail(ReasonSandbox, events.PhaseSetup, err)
	}
	ok := false
	defer func() {
		if !ok {
			_ = b.sb.Remove(context.WithoutCancel(ctx))
		}
	}()
	if err := workspace.PreflightImage(ctx, b.sb, wp.runner.Image, wp.desc.Name, b.inst.Binary); err != nil {
		return nil, fail(ReasonSandbox, events.PhaseSetup, err)
	}
	logw, err := r.e.Store.CreateArtifact(ctx, r.rec.ID, r.artifact(n, br.name, store.KindSetupLog))
	if err != nil {
		return nil, fail(ReasonSandbox, events.PhaseSetup, err)
	}
	skipped, err := workspace.RunSetup(ctx, workspace.SetupRequest{Sandbox: b.sb, Commands: wp.runner.Setup, WorkDir: b.workDir, Env: r.setupEnv(wp, br.agent), Log: logw,
		OnLine: func(c workspace.SetupCommand, stream, line string) {
			r.emit(ctx, events.SetupOutput, events.OutputData{Index: c.Index, Command: c.Command, Stream: stream, Line: line, Attempt: n})
		}})
	_ = logw.Close()
	if err != nil {
		return nil, fail(ReasonSetup, events.PhaseSetup, err)
	}
	note := plural(len(wp.runner.Setup), "command", "commands")
	if skipped {
		note = "skipped: setup already done"
	}
	done(events.PhaseSetup, note)
	ok = true
	return b, nil
}

// setupEnv is the environment of setup commands: the worker's secrets, and
// for a script's container never a token (see scriptEnv).
func (r *run) setupEnv(wp *workerPlan, agent bool) map[string]string {
	if agent {
		return wp.secrets
	}
	return r.scriptEnv(wp)
}

// stageRun runs one attempt of a leaf stage: clone, setup, agent, commit.
// The workspace is kept in the output for delivery; the caller removes it.
func (r *run) stageRun(ctx context.Context, in stageInput) (out stageOutput, err error) {
	n, stage, wp := in.n, in.a.Stage, in.wp
	vols := attemptVolumes(r.rec.ID, n, in.a.Concurrent, in.home)
	ws := &attemptWorkspace{n: n, stage: stage, vols: vols}
	out.ws = ws
	ok := false
	defer func() {
		if !ok {
			r.removeWorkspace(ctx, ws)
		}
		if err != nil {
			err = &attemptError{n: n, err: err}
		}
	}()
	b, err := r.openBox(ctx, boxRequest{n: n, name: stage, wp: wp, from: in.a.From, vols: vols, keepHome: in.a.StageKind == events.KindInline, agent: true,
		ref: events.StageRef{Stage: stage, Scope: in.a.Scope, Attempt: n}})
	if err != nil {
		return out, err
	}
	sb, workDir := b.sb, b.workDir
	removed := false
	removeAgent := func() {
		if !removed {
			removed = true
			_ = sb.Remove(context.WithoutCancel(ctx))
		}
	}
	defer removeAgent()

	// Agent.
	r.phase(ctx, events.PhaseAgent, n)
	sreq, err := r.sessionRequest(wp, in.prompt, workDir)
	if err != nil {
		return out, fail(ReasonAgent, events.PhaseAgent, err)
	}
	tw, err := r.e.Store.CreateArtifact(ctx, r.rec.ID, r.artifact(n, stage, store.KindTranscript))
	if err != nil {
		return out, fail(ReasonAgent, events.PhaseAgent, err)
	}
	sreq.Transcript = tw
	res, agentErr := r.session(ctx, in, vols, sb, sreq)
	_ = tw.Close()
	out.res = res
	r.mu.Lock()
	r.rec.SessionID, r.rec.Turns = res.SessionID, res.Turns
	if res.Usage.Total() > 0 || res.Usage.CostUSD > 0 {
		r.rec.Usage = r.usageDone.Add(res.Usage)
	}
	r.mu.Unlock()
	r.save(ctx)
	if agentErr != nil {
		return out, failAgent(ctx, wp.desc, agentErr)
	}
	raw, readErr := readResult(ctx, sb)
	col := deliver.Collect(raw, readErr, res.FinalMessage)
	if readErr == nil {
		r.writeArtifact(ctx, r.artifact(n, stage, store.KindResult), raw)
	}
	out.col, ws.result = col, col.Result
	r.mu.Lock()
	r.rec.ResultSource, r.rec.ResultNote = col.Source, col.Note
	r.mu.Unlock()
	r.emit(ctx, events.ResultCollected, events.ResultData{Summary: col.Result.Summary, Source: col.Source, Note: col.Note, Attempt: n})
	r.phaseDone(ctx, events.PhaseAgent, n, "")
	r.keepGateFiles(ctx, sb, workDir, n, stage, col.Result.Artifacts)
	removeAgent()

	// Commit.
	r.phase(ctx, events.PhaseCommit, n)
	if err := r.commit(ctx, in, &out); err != nil {
		return out, err
	}
	ok = true
	return out, nil
}

// commit commits what the agent left, records the cumulative changes and,
// unless the stage is readOnly, stores the bundle.
func (r *run) commit(ctx context.Context, in stageInput, out *stageOutput) error {
	n, stage := in.n, in.a.Stage
	bases := r.bases()
	changes, err := workspace.Commit(ctx, r.e.Backend, workspace.CommitRequest{RunID: r.rec.ID, Volumes: out.ws.vols, Bases: bases, Identity: r.p.ident, Image: r.e.HelperImage,
		From: in.fromHeads})
	if err != nil {
		return fail(ReasonCommit, events.PhaseCommit, err)
	}
	heads := map[string]string{}
	for _, c := range changes {
		if c.Changed {
			heads[c.Dir] = c.Head
		}
	}
	out.changed = !maps.Equal(heads, in.fromHeads)
	note := fmt.Sprintf("%d of %s changed", countChanged(changes), plural(len(changes), "repository", "repositories"))
	switch {
	case in.readOnly:
		out.discarded = out.changed
		out.ws.changes = nil
		if out.changed {
			note += "; discarded: the stage is read-only"
		}
	default:
		out.ws.changes = changes
		out.heads = heads
		if out.changed {
			r.storeBundles(ctx, n, stage, changes, out)
		}
	}
	r.mu.Lock()
	r.rec.Delivery.Changed = len(heads) > 0 && !in.readOnly || r.rec.Delivery.Changed
	r.mu.Unlock()
	r.phaseDone(ctx, events.PhaseCommit, n, note)
	return nil
}

// storeBundles saves the cumulative bundles and patches: the attempt's own
// (in blueprint runs) and the run's final.bundle and changes.patch.
func (r *run) storeBundles(ctx context.Context, n int, stage string, changes []workspace.Change, out *stageOutput) {
	key := store.ArtifactBundle
	if !r.p.single {
		key = store.AttemptArtifact(n, stage, store.KindBundle)
	}
	var diff []byte
	for _, c := range changes {
		if len(c.Diff) > 0 {
			if len(changes) > 1 {
				diff = append(diff, "# "+c.Repo+" ("+c.Dir+")\n"...)
			}
			diff = append(diff, c.Diff...)
		}
	}
	if !r.p.single && len(diff) > 0 {
		r.writeArtifact(ctx, store.AttemptArtifact(n, stage, store.KindDiff), diff)
	}
	for _, c := range changes {
		if !c.Changed {
			continue
		}
		if !r.p.single {
			r.writeArtifact(ctx, bundleArtifact(key, c.Dir, len(changes) > 1), c.Bundle)
		}
		bname, pname := deliver.LocalFiles(c, countChanged(changes) > 1)
		r.writeArtifact(ctx, bname, c.Bundle)
		r.writeArtifact(ctx, pname, c.Patch)
	}
	out.bundle = key
}

func plural(n int, one, many string) string {
	if n == 1 {
		return "1 " + one
	}
	return fmt.Sprintf("%d %s", n, many)
}

func countChanged(cs []workspace.Change) int {
	n := 0
	for _, c := range cs {
		if c.Changed {
			n++
		}
	}
	return n
}

// failAgent is a failed agent session on harness h.
func failAgent(ctx context.Context, h harness.Descriptor, err error) error {
	return &stepError{reason: agentReason(ctx, err), phase: events.PhaseAgent, err: err, harness: h}
}

func agentReason(ctx context.Context, err error) string {
	switch {
	case errors.Is(err, harness.ErrTimeout), errors.Is(ctx.Err(), context.DeadlineExceeded):
		return ReasonTimeout
	case errors.Is(err, harness.ErrAuth):
		return ReasonAuth
	case errors.Is(err, harness.ErrRateLimit):
		return ReasonRateLimit
	}
	return ReasonAgent
}

// agent runs the session and forwards its events.
func (r *run) agent(ctx context.Context, h harness.Harness, sb sandbox.Sandbox, req harness.SessionRequest, n int) (harness.Result, error) {
	s, err := h.Start(ctx, sb, req)
	if err != nil {
		return harness.Result{}, err
	}
	for ev := range s.Events() {
		switch ev.Kind {
		case harness.EventInit:
			r.mu.Lock()
			r.rec.SessionID = ev.SessionID
			r.mu.Unlock()
		case harness.EventMessage:
			r.emit(ctx, events.HarnessMessage, events.MessageData{Role: ev.Role, Text: ev.Text, Attempt: n})
		case harness.EventToolStarted:
			r.emit(ctx, events.ToolStarted, events.ToolData{ID: ev.Tool.ID, Name: ev.Tool.Name, Input: ev.Tool.Input, Attempt: n})
		case harness.EventToolFinished:
			r.emit(ctx, events.ToolFinished, events.ToolData{ID: ev.Tool.ID, Name: ev.Tool.Name, Output: ev.Tool.Output, IsError: ev.Tool.IsError, Attempt: n})
		case harness.EventUsage:
			r.mu.Lock()
			r.rec.Usage, r.rec.Turns = r.usageDone.Add(ev.Usage), ev.Turns
			r.mu.Unlock()
			r.emit(ctx, events.UsageUpdated, events.UsageData{Usage: ev.Usage, Turns: ev.Turns, Attempt: n})
		}
	}
	return s.Wait()
}

// session runs an attempt's agent session. An inline stage resumes its
// scope's session; when it cannot, or the harness finds no such session, it
// starts a fresh one whose prompt begins with a handoff.
func (r *run) session(ctx context.Context, in stageInput, vols workspace.Volumes, sb sandbox.Sandbox, sreq harness.SessionRequest) (harness.Result, error) {
	n := in.n
	ref := events.StageRef{Stage: in.a.Stage, Scope: in.a.Scope, Attempt: n}
	handoff := func(reason string) error {
		r.emit(ctx, events.SessionHandoff, events.SessionData{StageRef: ref, SessionID: in.resumeID, Reason: reason})
		pre, err := r.handoffPrompt(ctx, in, vols, reason)
		if err != nil {
			return err
		}
		sreq.ResumeID, sreq.Prompt = "", pre+in.prompt
		r.storePrompt(ctx, n, in.a.Stage, sreq.Prompt)
		return nil
	}
	if in.resumeID == "" {
		return r.agent(ctx, in.wp.harness, sb, sreq, n)
	}
	if in.handoff != "" {
		if err := handoff(in.handoff); err != nil {
			return harness.Result{}, err
		}
		return r.agent(ctx, in.wp.harness, sb, sreq, n)
	}
	sreq.ResumeID = in.resumeID
	res, err := r.agent(ctx, in.wp.harness, sb, sreq, n)
	if !errors.Is(err, harness.ErrResumeFailed) {
		if err == nil || res.Turns > 0 {
			r.emit(ctx, events.SessionResumed, events.SessionData{StageRef: ref, SessionID: in.resumeID})
		}
		return res, err
	}
	if herr := handoff(events.HandoffResumeFailed); herr != nil {
		return res, herr
	}
	again, err := r.agent(ctx, in.wp.harness, sb, sreq, n)
	again.Usage = again.Usage.Add(res.Usage)
	return again, err
}

// handoffPrompt builds the preamble of a fresh session that replaces a
// scope's session: the task, the previous stage's result, the outputs so
// far and the diff since the task began.
func (r *run) handoffPrompt(ctx context.Context, in stageInput, vols workspace.Volumes, reason string) (string, error) {
	diff, err := workspace.Diff(ctx, r.e.Backend, workspace.DiffRequest{RunID: r.rec.ID, Volumes: vols, Bases: r.bases(),
		Image: r.e.HelperImage, Max: MaxDiffBytes})
	if err != nil {
		return "", err
	}
	hi := HandoffInput{Task: r.req.Task, Diff: diff, Reason: handoffReasons[reason], ResultArtifact: r.resultArtifact}
	r.mu.Lock()
	hi.Outputs, hi.DiffArtifact = r.w.Results(), r.w.Bundle()
	r.mu.Unlock()
	for i := len(hi.Outputs) - 1; i >= 0; i-- {
		if o := hi.Outputs[i]; o.Attempt < in.n {
			hi.Previous = &o
			break
		}
	}
	return HandoffPrompt(hi), nil
}

// handoffReasons explain a handoff in its prompt.
var handoffReasons = map[string]string{
	events.HandoffResumeFailed: "the harness no longer had it",
	events.HandoffNoResume:     "this harness cannot resume sessions",
	events.HandoffNoSession:    "its saved state is gone",
}

// readResult copies result.json out of the agent container.
func readResult(ctx context.Context, sb sandbox.Sandbox) ([]byte, error) {
	rc, err := sb.CopyOut(ctx, deliver.ResultPath)
	if err != nil {
		return nil, err
	}
	return sandbox.ReadTarFile(rc, "", deliver.MaxResultSize+1)
}

// sessionRequest builds the harness request from the worker.
func (r *run) sessionRequest(wp *workerPlan, prompt, workDir string) (harness.SessionRequest, error) {
	w := wp.w
	var mcp []harness.MCPServer
	for _, m := range w.Config.MCPServers.Value {
		mcp = append(mcp, harness.MCPServer{Name: m.Name, Command: m.Command, Args: m.Args, Env: m.Env, URL: m.URL, Headers: m.Headers})
	}
	skills, err := loadSkills(r.p.f.Root(), w.Config.Skills)
	if err != nil {
		return harness.SessionRequest{}, err
	}
	return harness.SessionRequest{
		SystemPrompt: wp.sw.Body,
		Prompt:       prompt,
		Model:        w.Config.Harness.Model.Value,
		Reasoning:    w.Config.Harness.ReasoningLevel.Value,
		MCPServers:   mcp,
		Skills:       skills,
		WorkDir:      workDir,
		Env:          wp.secrets,
		Credential:   wp.token.Value,
	}, nil
}

// maxSkillBytes bounds one skill directory.
const maxSkillBytes = 8 << 20

// loadSkills reads each skill's directory (the folder holding SKILL.md),
// skipping symlinks.
func loadSkills(root string, skills []resolve.Skill) ([]harness.SkillDir, error) {
	var out []harness.SkillDir
	for _, s := range skills {
		dir := filepath.Join(root, filepath.FromSlash(path.Dir(s.Source.File)))
		var files []sandbox.File
		var total int64
		err := filepath.WalkDir(dir, func(p string, d os.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.Type()&os.ModeSymlink != 0 || !d.Type().IsRegular() {
				return nil
			}
			info, err := d.Info()
			if err != nil {
				return err
			}
			if total += info.Size(); total > maxSkillBytes {
				return fmt.Errorf("skill %s is larger than %d MB", s.Name, maxSkillBytes>>20)
			}
			data, err := os.ReadFile(p)
			if err != nil {
				return err
			}
			rel, _ := filepath.Rel(dir, p)
			files = append(files, sandbox.File{Path: filepath.ToSlash(rel), Data: data, Mode: 0o644})
			return nil
		})
		if err != nil {
			return nil, fmt.Errorf("reading skill %s: %w", s.Name, err)
		}
		out = append(out, harness.SkillDir{Name: s.Name, Files: files})
	}
	return out, nil
}

// elapsed returns the milliseconds from t to now.
func elapsed(now, t time.Time) int64 { return now.Sub(t).Milliseconds() }
