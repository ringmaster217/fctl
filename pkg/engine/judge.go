package engine

import (
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path"

	"github.com/ringmaster217/fctl/pkg/auth"
	"github.com/ringmaster217/fctl/pkg/deliver"
	"github.com/ringmaster217/fctl/pkg/events"
	"github.com/ringmaster217/fctl/pkg/harness"
	"github.com/ringmaster217/fctl/pkg/resolve"
	"github.com/ringmaster217/fctl/pkg/sandbox"
	"github.com/ringmaster217/fctl/pkg/score"
	"github.com/ringmaster217/fctl/pkg/secrets"
	"github.com/ringmaster217/fctl/pkg/spec"
	"github.com/ringmaster217/fctl/pkg/store"
	"github.com/ringmaster217/fctl/pkg/workspace"
)

// JudgeAgents runs sandboxed judges for one factory: score.AgentRunner.
// A judge session starts from the target's bundle on the scorer's runner,
// runs the runner's setupCommands with the scorer's secrets, and runs the
// foreman's harness with the scorer's model, secrets and MCP servers. It
// never gets the GitHub token, nothing it changes is kept, and it does not
// touch the judged run's record, events or totals: its containers and
// volumes carry an ID of their own and are removed when it returns.
type JudgeAgents struct {
	E   *Engine
	F   *spec.Factory
	Res *resolve.Resolution
}

var _ score.AgentRunner = (*JudgeAgents)(nil)

// RunAgent implements score.AgentRunner.
func (j *JudgeAgents) RunAgent(ctx context.Context, req score.AgentRequest) (out score.AgentResult, err error) {
	e := j.E
	run := req.Run
	if run == nil || len(run.Bases) == 0 {
		return out, errors.New("the run recorded no starting commits, so there is no code to judge")
	}
	sr, ok := j.F.Runner(req.Runner)
	if !ok {
		return out, fmt.Errorf("runner %q does not exist", req.Runner)
	}
	rn, err := workspace.RunnerFor(sr)
	if err != nil {
		return out, err
	}
	fw, ok := j.Res.Foreman()
	if !ok {
		return out, errors.New("the factory has no single foreman, whose harness a judge uses")
	}
	h, err := e.Harnesses.Lookup(fw.Config.Harness.Type.Value)
	if err != nil {
		return out, err
	}
	var a resolve.HarnessAuth
	if fw.Config.Harness.Auth.State == resolve.Set {
		a = fw.Config.Harness.Auth.Value
	}
	desc := e.Harnesses.DescribeOrDefault(fw.Config.Harness.Type.Value)
	tok, err := auth.HarnessToken(desc, a, e.Secrets, e.getenv)
	if err != nil {
		return out, err
	}
	scorerSecrets, err := secrets.Require(e.Secrets, req.Secrets)
	if err != nil {
		return out, err
	}
	env := map[string]string{}
	masked := []secrets.Secret{{Name: desc.TokenSecret, Value: tok.Value}, {Name: secrets.GitHubToken, Value: e.GitHubToken}}
	for _, s := range scorerSecrets {
		env[s.Name] = s.Value
		masked = append(masked, s)
	}
	if rn.RegistrySecret != "" {
		if s, ok, err := e.Secrets.Get(rn.RegistrySecret); err == nil && ok {
			masked = append(masked, secrets.WithParts(s)...)
		}
	}
	masker := secrets.NewMasker(masked)

	// The judge's own ID labels its containers and volumes.
	jid := events.NewRunID(e.now())
	vols := workspace.VolumesFor(jid)
	defer func() {
		sctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), sweepTimeout)
		defer cancel()
		_ = e.Backend.Sweep(sctx, jid)
	}()
	if err := vols.Create(ctx, e.Backend, jid); err != nil {
		return out, err
	}
	lookup := func(name string) (string, error) {
		ss, err := secrets.Require(e.Secrets, []string{name})
		if err != nil {
			return "", err
		}
		return ss[0].Value, nil
	}
	if err := rn.Pull(ctx, e.Backend, lookup); err != nil {
		return out, err
	}

	// Clone at the target's code.
	repos := make([]workspace.Repo, 0, len(run.Bases))
	restore := map[string]workspace.Restore{}
	several := len(run.Bases) > 1
	for _, b := range run.Bases {
		owner, name, ok := cutRepo(b.Repo)
		if !ok {
			return out, fmt.Errorf("the run's base %q is not owner/name", b.Repo)
		}
		url := workspace.GitHubURL(owner, name)
		if e.RepoURL != nil {
			url = e.RepoURL(owner, name)
		}
		repos = append(repos, workspace.Repo{Owner: owner, Name: name, Dir: b.Dir, URL: url, Branch: b.Branch})
		rs := workspace.Restore{Base: b.SHA}
		if req.From != "" {
			rc, err := e.Store.OpenArtifact(ctx, run.ID, bundleArtifact(req.From, b.Dir, several))
			switch {
			case err == nil:
				rs.Bundle, err = io.ReadAll(rc)
				_ = rc.Close()
				if err != nil {
					return out, err
				}
			case !errors.Is(err, os.ErrNotExist) && !errors.Is(err, store.ErrNotFound):
				return out, fmt.Errorf("reading the bundle %s: %w", req.From, err)
			}
		}
		restore[b.Dir] = rs
	}
	if _, err := workspace.Clone(ctx, e.Backend, workspace.CloneRequest{RunID: jid, Volumes: vols, Repos: repos, Token: e.GitHubToken,
		Image: e.HelperImage, Platform: rn.Platform, Restore: restore}); err != nil {
		return out, fmt.Errorf("cloning the target's code: %w", err)
	}

	// The judge's container: no GitHub token, the scorer's secrets.
	inst, err := h.Prepare(ctx, e.Backend, rn.Platform)
	if err != nil {
		return out, err
	}
	workDir := workspace.WorkDir(repos)
	cenv := map[string]string{}
	maps.Copy(cenv, inst.Env)
	mounts := []sandbox.Mount{
		{Volume: vols.Workspace, Target: workspace.WorkspaceRoot},
		{Volume: vols.Home, Target: sandbox.Home},
		{Volume: vols.State, Target: workspace.StateRoot},
		{Volume: vols.Out, Target: path.Dir(deliver.ResultPath)},
	}
	mounts = append(mounts, inst.Mounts...)
	// A judge runs under factory.yaml's top-level networkPolicy (scorers
	// declare none); its decisions go next to its transcript.
	var eg *sandbox.Egress
	if pol, ok := resolve.EgressOf(resolve.FactoryNetworkPolicy(j.F), e.Harnesses.PlatformHosts(fw.Config.Harness.Type.Value)).Netpol(); ok {
		eg = &sandbox.Egress{Policy: pol, Tag: req.Artifact + "." + store.KindEgress}
	}
	sb, err := e.Backend.Start(ctx, sandbox.Spec{RunID: jid, Role: sandbox.RoleAgent, Image: rn.Image, Platform: rn.Platform,
		Mounts: mounts, Env: cenv, WorkDir: workDir, Limits: rn.Limits, Egress: eg})
	if err != nil {
		return out, err
	}
	defer func() {
		_ = sb.Remove(context.WithoutCancel(ctx))
		if eg == nil {
			return
		}
		if hosts := e.judgeEgress(ctx, run.ID, jid, eg.Tag); len(hosts) > 0 && err != nil {
			err = fmt.Errorf("%w (%s)", err, DenialNote(hosts))
		}
	}()
	if err := workspace.PreflightImage(ctx, sb, rn.Image, desc.Name, inst.Binary); err != nil {
		return out, err
	}
	artifact := func(kind string) (io.WriteCloser, error) {
		w, err := e.Store.CreateArtifact(ctx, run.ID, req.Artifact+"."+kind)
		if err != nil {
			return nil, err
		}
		return redacted{masker.Writer(w), w}, nil
	}
	logw, err := artifact(store.KindSetupLog)
	if err != nil {
		return out, err
	}
	_, err = workspace.RunSetup(ctx, workspace.SetupRequest{Sandbox: sb, Commands: rn.Setup, WorkDir: workDir, Env: env, Log: logw})
	_ = logw.Close()
	if err != nil {
		return out, fmt.Errorf("the runner's setup: %w", err)
	}

	var mcp []harness.MCPServer
	for _, m := range req.MCPServers {
		mcp = append(mcp, harness.MCPServer{Name: m.Name, Command: m.Command, Args: m.Args, Env: m.Env, URL: m.URL, Headers: m.Headers})
	}
	tw, err := artifact(store.KindTranscript)
	if err != nil {
		return out, err
	}
	defer func() { _ = tw.Close() }()
	sreq := harness.SessionRequest{SystemPrompt: req.System, Prompt: req.Prompt, Model: req.Model, MCPServers: mcp, WorkDir: workDir,
		Env: env, Credential: tok.Value, Transcript: tw}
	for turn := 0; turn < 2; turn++ {
		res, err := judgeSession(ctx, h, sb, sreq)
		out.Usage, out.Turns = out.Usage.Add(res.Usage), out.Turns+res.Turns
		if err != nil {
			return out, err
		}
		out.Answer, out.ReadErr = readResult(ctx, sb)
		if out.ReadErr != nil {
			out.Answer = nil
		}
		cerr := req.Check(out.Answer, out.ReadErr)
		if cerr == nil || turn == 1 || res.SessionID == "" {
			break
		}
		out.Retried = true
		sreq.ResumeID, sreq.Prompt = res.SessionID, fixPrompt(req, cerr)
	}
	if out.Answer != nil {
		if w, err := artifact(store.KindResult); err == nil {
			_, _ = w.Write(out.Answer)
			_ = w.Close()
		}
	}
	return out, nil
}

// fixPrompt asks a judge for its answer again, in the request's words when
// it has some.
func fixPrompt(req score.AgentRequest, err error) string {
	if req.Fix != nil {
		return req.Fix(err)
	}
	return fmt.Sprintf("Your answer in %s is not usable: %v. Write it again as JSON with a \"label\" from the rubric and a short \"reason\".", deliver.ResultPath, err)
}

// judgeSession runs one judge session and drains its events.
func judgeSession(ctx context.Context, h harness.Harness, sb sandbox.Sandbox, req harness.SessionRequest) (harness.Result, error) {
	s, err := h.Start(ctx, sb, req)
	if err != nil {
		return harness.Result{}, err
	}
	for range s.Events() {
	}
	return s.Wait()
}

// redacted masks secrets on the way to an artifact and closes both.
type redacted struct {
	r *secrets.Redactor
	w io.WriteCloser
}

func (r redacted) Write(p []byte) (int, error) { return r.r.Write(p) }
func (r redacted) Close() error {
	err := r.r.Close()
	if cerr := r.w.Close(); err == nil {
		err = cerr
	}
	return err
}
