package engine

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/ringmaster217/fctl/pkg/blueprint/walk"
	"github.com/ringmaster217/fctl/pkg/deliver"
	"github.com/ringmaster217/fctl/pkg/events"
	"github.com/ringmaster217/fctl/pkg/sandbox"
	"github.com/ringmaster217/fctl/pkg/spec"
	"github.com/ringmaster217/fctl/pkg/store"
	"github.com/ringmaster217/fctl/pkg/workspace"
)

// SourceScript is the result source of a script stage.
const SourceScript = "script"

// scriptEnv is a script's environment: the worker's secrets, never the
// Claude Code or GitHub token, whatever a secret is called.
func (r *run) scriptEnv(wp *workerPlan) map[string]string {
	env := map[string]string{}
	for k, v := range wp.secrets {
		if v == "" || v == wp.token.Value || v == r.e.GitHubToken {
			continue
		}
		env[k] = v
	}
	return env
}

// scriptVolumes names the volumes of a script run for attempt n: its own,
// so the stage's kept workspace and other jobs' stay untouched.
func scriptVolumes(runID string, n int, gate string) workspace.Volumes {
	suffix := fmt.Sprintf("-%d-script", n)
	if gate != "" {
		suffix = fmt.Sprintf("-%d-gate-%s", n, shortHash(gate))
	}
	v := workspace.VolumesFor(runID)
	v.Workspace += suffix
	v.State += suffix
	v.Out += suffix
	v.Home = sandbox.VolumeName(runID, "home"+suffix)
	return v
}

// runScript runs a stage's script (gate "") or a gate's on a fresh
// workspace from a.From, with a.Worker's runner and secrets, and emits its
// output and ScriptFinished. Changes the script makes are thrown away.
func (r *run) runScript(ctx context.Context, a walk.Action, n int, gate string, sc spec.Script, timeout time.Duration) (events.ScriptData, error) {
	ref := events.StageRef{Stage: a.Stage, Scope: a.Scope, Attempt: n}
	wp := r.p.workers[a.Worker]
	if wp == nil {
		return events.ScriptData{}, fmt.Errorf("stage %s names worker %q, which the run did not plan", a.Stage, a.Worker)
	}
	req := workspace.ScriptRequest{Timeout: timeout, Env: r.scriptEnv(wp)}
	switch sc.Kind {
	case spec.ScriptInline:
		req.Inline = sc.Command.Value()
	case spec.ScriptFile:
		p := filepath.Join(r.p.f.Root(), filepath.FromSlash(sc.File.Value()))
		data, err := os.ReadFile(p)
		if err != nil {
			return events.ScriptData{}, fail(ReasonSetup, "", fmt.Errorf("reading the script %s: %w", sc.File.Value(), err))
		}
		fi, err := os.Stat(p)
		if err != nil {
			return events.ScriptData{}, fail(ReasonSetup, "", err)
		}
		req.File, req.Name, req.Mode = data, filepath.Base(p), int64(fi.Mode().Perm())
	default:
		return events.ScriptData{}, fmt.Errorf("stage %s has no script", a.Stage)
	}
	name := a.Stage
	if gate != "" {
		name = gate
	}
	vols := scriptVolumes(r.rec.ID, n, gate)
	defer func() {
		r.removeWorkspace(ctx, &attemptWorkspace{vols: vols})
		if !r.req.KeepSandbox {
			_ = r.e.Backend.RemoveVolume(context.WithoutCancel(ctx), vols.Home)
		}
	}()
	b, err := r.openBox(ctx, boxRequest{n: n, name: name, wp: wp, from: a.From, vols: vols, quiet: gate != "", ref: ref, gate: gate})
	if err != nil {
		return events.ScriptData{}, err
	}
	defer func() {
		_ = b.sb.Remove(context.WithoutCancel(ctx))
		r.collectEgress(ctx)
	}()
	logName := r.artifact(n, name, store.KindScriptLog)
	logw, err := r.e.Store.CreateArtifact(ctx, r.rec.ID, logName)
	if err != nil {
		return events.ScriptData{}, fail(ReasonSandbox, "", err)
	}
	req.Sandbox, req.WorkDir, req.Log = b.sb, b.workDir, logw
	req.OnLine = func(stream, line string) {
		r.emit(ctx, events.ScriptOutput, events.ScriptOutputData{StageRef: ref, Gate: gate, Stream: stream, Line: line})
	}
	res, err := workspace.RunScript(ctx, req)
	_ = logw.Close()
	if err != nil {
		return events.ScriptData{}, fail(ReasonSandbox, "", err)
	}
	d := events.ScriptData{StageRef: ref, Gate: gate, ExitCode: res.ExitCode, Tail: res.Tail, Duration: res.Duration.Milliseconds(),
		TimedOut: res.TimedOut, Log: logName}
	r.emit(ctx, events.ScriptFinished, d)
	return d, nil
}

// scriptStage runs a script stage's attempt n: no agent, and the bundle
// stays as it was.
func (r *run) scriptStage(ctx context.Context, a walk.Action, n int) (stageOutput, error) {
	s := r.stageSpec(a.Stage)
	sc, ok := r.p.g.Script(s)
	if !ok {
		return stageOutput{}, fmt.Errorf("stage %s is not a script stage", a.Stage)
	}
	d, err := r.runScript(ctx, a, n, "", sc, spec.StageXFctlOf(s.Ext).ScriptTimeout())
	if err != nil {
		return stageOutput{}, err
	}
	return stageOutput{col: deliver.Collected{Result: deliver.Result{Summary: scriptSummary(d)}, Source: SourceScript}}, nil
}

// scriptGate runs a gate's script on the code as its stage left it.
func (r *run) scriptGate(ctx context.Context, a walk.Action) error {
	g, ok := r.gateSpec(a.Stage, a.Gate)
	if !ok {
		return fmt.Errorf("stage %s has no gate %s", a.Stage, a.Gate)
	}
	sc, ok := r.p.g.GateScript(g)
	if !ok {
		return fmt.Errorf("gate %s of stage %s has no script", a.Gate, a.Stage)
	}
	if _, err := r.runScript(ctx, a, a.Attempt, a.Gate, sc, spec.GateXFctlOf(g.Ext).ScriptTimeout()); err != nil {
		return err
	}
	r.save(ctx)
	return nil
}

func scriptSummary(d events.ScriptData) string {
	if d.TimedOut {
		return fmt.Sprintf("The script timed out and was stopped (exit code %d).", d.ExitCode)
	}
	return fmt.Sprintf("The script exited %d.", d.ExitCode)
}
