package engine

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/ringmaster217/fctl/pkg/auth"
	"github.com/ringmaster217/fctl/pkg/blueprint"
	"github.com/ringmaster217/fctl/pkg/blueprint/walk"
	"github.com/ringmaster217/fctl/pkg/deliver"
	"github.com/ringmaster217/fctl/pkg/diag"
	"github.com/ringmaster217/fctl/pkg/events"
	"github.com/ringmaster217/fctl/pkg/fault"
	"github.com/ringmaster217/fctl/pkg/forge"
	"github.com/ringmaster217/fctl/pkg/harness"
	"github.com/ringmaster217/fctl/pkg/llm"
	"github.com/ringmaster217/fctl/pkg/resolve"
	"github.com/ringmaster217/fctl/pkg/sandbox"
	"github.com/ringmaster217/fctl/pkg/secrets"
	"github.com/ringmaster217/fctl/pkg/spec"
	"github.com/ringmaster217/fctl/pkg/store"
	"github.com/ringmaster217/fctl/pkg/validate"
	"github.com/ringmaster217/fctl/pkg/workspace"
)

// plan is what the engine decided before the run starts.
type plan struct {
	lf  *validate.Result
	f   *spec.Factory
	rsl *resolve.Resolution // with the run's configuration overrides
	g   *blueprint.Graph
	// single is set for a run without a blueprint: a foreman-only factory
	// or --worker, walked as start → worker → end.
	single  bool
	root    *workerPlan // the blueprint's worker (the foreman, or --worker)
	workers map[string]*workerPlan
	mode    deliver.Mode // the run's mode: the stage level is added per stage
	repos   []workspace.Repo
	// pins are a benchmark trial's starting commits, by Repo.Dir.
	pins   map[string]string
	ident  workspace.Identity
	target forge.PR
	opts   walk.Options
	runID  string
}

// workerPlan is one worker's effective configuration for this run.
type workerPlan struct {
	name    string
	w       *resolve.Worker
	sw      *spec.Worker
	runner  workspace.Runner
	harness harness.Harness
	desc    harness.Descriptor // the harness's declaration
	token   auth.Token
	tokErr  error
	secrets map[string]string
	// canResume is set when the harness can resume a session.
	canResume bool
	// egress is the worker's effective egress (docs/network.md).
	egress resolve.Egress
}

// singleStage is the one-stage blueprint of a run without a blueprint:
// start → worker → end, with the stage named after the worker.
func singleStage(worker string) spec.Blueprint {
	var p diag.Pos
	str := func(s string) spec.Field[string] { return spec.FieldOf(s, p, p) }
	to := func(t string) spec.Field[spec.Edges] {
		return spec.FieldOf(spec.Edges{Kind: spec.EdgeSingle, Target: str(t)}, p, p)
	}
	st := &spec.Stage{Name: worker, Kind: spec.StageLeaf, Worker: str(worker), To: to(blueprint.End)}
	return spec.Blueprint{
		Worker: str(worker),
		Start:  spec.FieldOf(spec.Start{To: to(worker)}, p, p),
		Stages: spec.FieldOf(spec.Map[*spec.Stage]{{Key: worker, Value: st}}, p, p),
	}
}

// homeScopes maps each harness-state volume of the run to its scope path.
func (p *plan) homeScopes() map[string]string {
	out := map[string]string{}
	for _, sc := range p.g.Scopes() {
		out[homeVolume(p.runID, sc.Path())] = sc.Path()
	}
	return out
}

// homeVolume names the harness-state volume of the scope at path.
func homeVolume(runID, scope string) string {
	if scope == "" {
		return sandbox.VolumeName(runID, "home-root")
	}
	return sandbox.VolumeName(runID, "home-"+volumeSlug(scope))
}

// volumeSlug makes a scope path safe and unique in a volume name.
func volumeSlug(s string) string {
	safe := func(r rune) bool {
		return r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '_' || r == '-'
	}
	out := []rune{}
	for _, r := range s {
		if !safe(r) {
			r = '-'
		}
		out = append(out, r)
	}
	slug := string(out)
	if len(slug) > 40 {
		slug = slug[:40]
	}
	if slug != s {
		slug += "-" + shortHash(s)
	}
	return slug
}

// plan validates, resolves, builds the walk, picks the workers and mode, and
// runs preflight.
func (e *Engine) plan(ctx context.Context, r *run, req TaskRequest) (*plan, error) {
	res, err := validate.Run(req.FactoryDir)
	if err != nil {
		return nil, err
	}
	if res.Summary.Errors > 0 {
		return nil, &InvalidFactoryError{Result: res}
	}
	f := res.Factory
	rsl := resolve.Resolve(f)
	if o := req.Overrides; o != nil {
		if rsl, err = resolve.ApplyOverrides(rsl, o.Configuration, ResolveOverrides(o)); err != nil {
			return nil, fmt.Errorf("%w: %w", ErrUsage, err)
		}
	}
	p := &plan{lf: res, f: f, rsl: rsl, workers: map[string]*workerPlan{}, runID: r.rec.ID}

	var rootName string
	if req.Worker != "" {
		if _, ok := rsl.Worker(req.Worker); !ok {
			return nil, fmt.Errorf("%w: no worker %q", ErrUsage, req.Worker)
		}
		rootName, p.single = req.Worker, true
	} else if bp, ok := f.Blueprint(); ok {
		p.g = blueprint.New(bp)
		name, ok := p.g.Root().Worker().Get()
		if !ok {
			return nil, fmt.Errorf("%w: the blueprint names no worker", ErrUsage)
		}
		rootName = name
	} else {
		w, ok := rsl.Foreman()
		if !ok {
			return nil, fmt.Errorf("%w: the factory has no single foreman; pass --worker <name>", ErrUsage)
		}
		rootName, p.single = w.Name, true
	}
	if p.single {
		if req.Stage != "" || req.StartAt != "" || len(req.Skip) > 0 {
			why := "this factory has no blueprint"
			if req.Worker != "" {
				why = "--worker runs one worker alone"
			}
			return nil, fmt.Errorf("%w: --stage, --start-at and --skip pick stages of a blueprint, but %s", ErrUsage, why)
		}
		p.g = blueprint.New(singleStage(rootName))
	}

	// Every worker the walk can reach.
	names := []string{rootName}
	for _, s := range p.g.Stages() {
		if w, ok := p.g.Worker(s); ok && !slices.Contains(names, w) {
			names = append(names, w)
		}
	}
	for _, sc := range p.g.Scopes() {
		if w, ok := sc.Worker().Get(); ok && !slices.Contains(names, w) {
			names = append(names, w)
		}
	}
	var repos []resolve.Repository
	for _, n := range names {
		w, ok := rsl.Worker(n)
		if !ok {
			return nil, fmt.Errorf("the blueprint names worker %q, which does not exist", n)
		}
		sw, _ := f.Worker(n)
		p.workers[n] = &workerPlan{name: n, w: w, sw: sw}
		for _, rp := range w.Config.Repositories {
			if !slices.ContainsFunc(repos, func(x resolve.Repository) bool {
				return strings.EqualFold(x.Owner, rp.Owner) && strings.EqualFold(x.Name, rp.Name)
			}) {
				repos = append(repos, rp)
			}
		}
	}
	p.root = p.workers[rootName]
	if repos, err = pinnedRepos(f, repos, req.Pins); err != nil {
		return nil, err
	}
	if i := req.Issue; i != nil {
		if e.Forge == nil {
			return nil, fault.New(fault.GitHubTokenMissing, forge.TokenMissingHint, fmt.Errorf("working issue %s needs a GitHub token", i))
		}
		var ok bool
		if repos, ok = withDeclared(f, repos, i.Owner, i.Name); !ok {
			return nil, fmt.Errorf("%w: issue %s is in a repository the factory does not declare", ErrUsage, i)
		}
	}
	mode, err := deliver.ResolveMode(deliver.ModeInput{Flag: req.Deliver, PR: req.PR, Worker: f.WorkerXFctl(p.root.sw), Factory: f.XFctl()})
	if err != nil {
		return nil, err
	}
	if r.benchReport {
		mode.Source = deliver.SourceBench
	}
	if req.Issue != nil && mode.Mode == spec.DeliveryUpdatePR {
		return nil, fmt.Errorf("%w: a run for an issue opens its own pull request; it cannot use update-pr", ErrUsage)
	}
	p.mode = mode
	p.opts = walk.Options{VisitLimit: f.XFctl().StageVisitLimit(), Stage: req.Stage, StartAt: req.StartAt, Skip: req.Skip, Delivers: func(stage string) bool {
		return p.stageMode(req, stage).Mode != spec.DeliveryReport
	}}
	if r.w, err = walk.New(p.g, p.opts); err != nil {
		return nil, fmt.Errorf("%w: %w", ErrUsage, err)
	}

	if r.resume != nil {
		if err := r.replay(p); err != nil {
			return nil, err
		}
	} else {
		// Mask from the first event: run.started carries the task.
		r.masker = secrets.NewMasker(FactorySecrets(e.Secrets, e.Harnesses, f, rsl, e.getenv, e.GitHubToken))
		r.emit(ctx, events.RunStarted, events.RunStartedData{Factory: f.Manifest().Name.Value(), Worker: rootName, Mode: string(mode.Mode), ModeSource: mode.Source, Task: req.Task, Blueprint: !p.single})
	}
	r.phase(ctx, events.PhasePreflight, 0)

	for _, n := range names {
		if err := e.workerPlan(f, p.workers[n]); err != nil {
			return nil, err
		}
	}
	nameID := events.NameID(r.rec.ID)
	p.repos = workspace.Layout(repos)
	for i := range p.repos {
		p.repos[i].WorkBranch = workspace.BranchName(nameID, req.Task)
		if e.RepoURL != nil {
			p.repos[i].URL = e.RepoURL(p.repos[i].Owner, p.repos[i].Name)
		}
		for name, sha := range req.Pins {
			if strings.EqualFold(name, p.repos[i].FullName()) {
				if p.pins == nil {
					p.pins = map[string]string{}
				}
				p.pins[p.repos[i].Dir] = sha
			}
		}
	}
	if mode.Mode == spec.DeliveryUpdatePR {
		if err := e.targetPR(ctx, p); err != nil {
			return nil, err
		}
	}

	// Secrets to mask: every worker's, and both tokens.
	masked := []secrets.Secret{{Name: secrets.GitHubToken, Value: e.GitHubToken}}
	var secretNames []string
	for _, n := range names {
		wp := p.workers[n]
		masked = append(masked, secrets.Secret{Name: wp.desc.TokenSecret, Value: wp.token.Value})
		for _, sn := range wp.w.Config.Secrets.Value {
			if !slices.Contains(secretNames, sn) {
				secretNames = append(secretNames, sn)
			}
			if s, ok, err := e.Secrets.Get(sn); err == nil && ok {
				wp.secrets[sn] = s.Value
				masked = append(masked, s)
			}
		}
		if sn := wp.runner.RegistrySecret; sn != "" {
			if s, ok, err := e.Secrets.Get(sn); err == nil && ok {
				masked = append(masked, secrets.WithParts(s)...)
			}
		}
	}
	// Everything else the factory can reach: the scoring pass stores
	// judges' reasons through this masker too.
	masked = append(masked, FactorySecrets(e.Secrets, e.Harnesses, f, rsl, e.getenv, e.GitHubToken)...)
	r.masker = secrets.NewMasker(masked)

	// One token check per distinct harness and token; the first is the root
	// worker's, whose model call stays up for the router.
	var checks []auth.HarnessCheck
	var runners []workspace.Runner // the runner each check's model call uses
	seen := map[string]int{}
	for _, n := range names {
		wp := p.workers[n]
		key := wp.desc.Type + "\x00" + wp.token.Value
		if wp.tokErr != nil {
			key = wp.desc.Type + "\x00\x00" + wp.tokErr.Error()
		}
		i, ok := seen[key]
		if !ok {
			hc := auth.HarnessCheck{Harness: wp.desc, Token: wp.token, Err: wp.tokErr}
			if len(checks) > 0 {
				hc.Worker = n
			}
			i, seen[key] = len(checks), len(checks)
			checks, runners = append(checks, hc), append(runners, wp.runner)
		}
		checks[i].Secrets = append(checks[i].Secrets, wp.w.Config.Secrets.Value...)
	}
	pre := &auth.Preflight{Forge: e.Forge, Secrets: e.Secrets, Now: e.Now, Delivery: e.GitHubToken, Model: func(ctx context.Context, h harness.Descriptor, token string) (llm.Completer, error) {
		if e.Model == nil {
			return nil, errors.New("no model backend")
		}
		rn := p.root.runner
		if i := slices.IndexFunc(checks, func(c auth.HarnessCheck) bool { return c.Harness.Type == h.Type && c.Token.Value == token }); i >= 0 {
			rn = runners[i]
		}
		m, err := e.Model(ctx, ModelRequest{RunID: r.rec.ID, Harness: h.Type, Runner: rn, Token: token, Egress: e.platformOnly(p, h.Type)})
		if err != nil {
			return nil, err
		}
		if h.Type != p.root.desc.Type || token != p.root.token.Value {
			return m, nil // preflight closes it
		}
		// The run keeps the model for its router and closes it when it
		// ends; preflight gets a view it cannot close.
		r.model = m
		return keepOpen{m}, nil
	}}
	report := pre.Run(ctx, auth.Request{Harnesses: checks, GitHub: e.GitHubToken != "" && e.Forge != nil,
		Repos: p.repos, Push: deliver.PushesToGitHub(mode.Mode), Secrets: secretNames})
	if p.hasPolicy() {
		report = append(report, e.egressCheck(ctx))
	}
	identity := e.Identity
	if identity == nil {
		identity = workspace.HostIdentity
	}
	id, err := identity(ctx)
	if err != nil {
		report = append(report, auth.Check{Name: "git identity", Detail: err.Error()})
	} else {
		p.ident = id
	}
	if report.Err() != nil {
		var failed []string
		for _, c := range report {
			if !c.OK {
				failed = append(failed, c.Name)
			}
		}
		r.emit(ctx, events.PhaseFailed, events.PhaseData{Phase: events.PhasePreflight, Error: "check failed: " + strings.Join(failed, ", ")})
		return nil, &PreflightError{Report: report}
	}
	r.phaseDone(ctx, events.PhasePreflight, 0, "")
	return p, nil
}

// pinnedRepos adds each pinned repository the workers do not already
// clone: a declared deferred repository, cloned for this trial. A pin on a
// repository the factory does not declare is refused (validation reports it
// as policy.bench-pin-repo-undeclared).
func pinnedRepos(f *spec.Factory, repos []resolve.Repository, pins map[string]string) ([]resolve.Repository, error) {
	names := slices.Sorted(maps.Keys(pins))
	for _, name := range names {
		owner, repo, ok := cutRepo(name)
		if !ok {
			return nil, fmt.Errorf("%w: pin %q does not name a repository as owner/name", ErrUsage, name)
		}
		if repos, ok = withDeclared(f, repos, owner, repo); !ok {
			return nil, fmt.Errorf("%w: the benchmark pins %s, which the factory does not declare", ErrUsage, name)
		}
	}
	return repos, nil
}

// withDeclared adds the declared repository owner/repo to repos, unless it
// is there already. It reports false when the factory does not declare it.
func withDeclared(f *spec.Factory, repos []resolve.Repository, owner, repo string) ([]resolve.Repository, bool) {
	if slices.ContainsFunc(repos, func(x resolve.Repository) bool {
		return strings.EqualFold(x.Owner, owner) && strings.EqualFold(x.Name, repo)
	}) {
		return repos, true
	}
	for _, d := range f.Manifest().Repositories.Value() {
		if strings.EqualFold(d.Owner.Value(), owner) && strings.EqualFold(d.Name.Value(), repo) {
			// Not deferred for this run: it clones it.
			return append(repos, resolve.Repository{Owner: d.Owner.Value(), Name: d.Name.Value(), CodeForge: d.CodeForge.Value(),
				Declared: resolve.Source{Level: resolve.LevelFactory, Pos: d.Pos}}), true
		}
	}
	return repos, false
}

// cutRepo splits "owner/name" at its last slash (owners may contain one).
func cutRepo(s string) (owner, name string, ok bool) {
	i := strings.LastIndex(s, "/")
	if i <= 0 || i == len(s)-1 {
		return "", "", false
	}
	return s[:i], s[i+1:], true
}

// ResolveOverrides converts a run's stored configuration overrides for
// resolve.ApplyOverrides.
func ResolveOverrides(o *store.Overrides) []resolve.WorkerOverride {
	if o == nil {
		return nil
	}
	var out []resolve.WorkerOverride
	for _, w := range o.Workers {
		ro := resolve.WorkerOverride{Worker: w.Worker}
		if w.Harness != nil {
			ho := &resolve.HarnessOverride{Type: w.Harness.Type, Model: w.Harness.Model}
			if a := w.Harness.Auth; a != nil {
				ho.Auth = &resolve.HarnessAuth{Source: a.Source, SecretName: a.SecretName}
			}
			ro.Harness = ho
		} else {
			m := w.Model
			ro.Model = &m
		}
		out = append(out, ro)
	}
	return out
}

// StoreOverrides converts a configuration's overrides for a run record.
func StoreOverrides(name string, ovs []resolve.WorkerOverride) *store.Overrides {
	o := &store.Overrides{Configuration: name}
	for _, w := range ovs {
		so := store.WorkerOverride{Worker: w.Worker}
		if w.Model != nil {
			so.Model = *w.Model
		}
		if h := w.Harness; h != nil {
			so.Harness = &store.HarnessOverride{Type: h.Type, Model: h.Model}
			if h.Auth != nil {
				so.Harness.Auth = &store.HarnessAuth{Source: h.Auth.Source, SecretName: h.Auth.SecretName}
			}
		}
		o.Workers = append(o.Workers, so)
	}
	return o
}

// workerPlan fills in wp's runner, harness and token.
func (e *Engine) workerPlan(f *spec.Factory, wp *workerPlan) error {
	w := wp.w
	sr, ok := f.Runner(w.Config.Runner.Value)
	if !ok {
		return fmt.Errorf("worker %s's runner %q does not exist", w.Name, w.Config.Runner.Value)
	}
	var err error
	if wp.runner, err = workspace.RunnerFor(sr); err != nil {
		return err
	}
	if wp.harness, err = e.Harnesses.Lookup(w.Config.Harness.Type.Value); err != nil {
		return err
	}
	wp.desc = e.Harnesses.DescribeOrDefault(w.Config.Harness.Type.Value)
	wp.canResume = wp.desc.Capabilities.Resume
	wp.egress = w.Config.Egress(e.Harnesses.PlatformHosts(w.Config.Harness.Type.Value))
	var a resolve.HarnessAuth
	if w.Config.Harness.Auth.State == resolve.Set {
		a = w.Config.Harness.Auth.Value
	}
	wp.token, wp.tokErr = auth.HarnessToken(wp.desc, a, e.Secrets, e.getenv)
	wp.secrets = map[string]string{}
	return nil
}

// targetPR resolves --pr and points the PR's repository at its head branch.
func (e *Engine) targetPR(ctx context.Context, p *plan) error {
	ref, err := p.mode.PR.Resolve(p.repos)
	if err != nil {
		return err
	}
	p.mode.PR = ref
	if e.Forge == nil {
		return fault.New(fault.GitHubTokenMissing, forge.TokenMissingHint, errors.New("--deliver update-pr needs a GitHub token"))
	}
	repo, err := e.Forge.Repo(ctx, ref.Owner, ref.Name)
	if err != nil {
		return err
	}
	pr, err := e.Forge.PullRequest(ctx, ref.Owner, ref.Name, ref.Number)
	if err != nil {
		return err
	}
	if err := forge.CheckUpdatePR(repo, pr); err != nil {
		return err
	}
	p.target = pr
	for i := range p.repos {
		if strings.EqualFold(p.repos[i].Owner, ref.Owner) && strings.EqualFold(p.repos[i].Name, ref.Name) {
			p.repos[i].Branch, p.repos[i].WorkBranch = pr.HeadRef, ""
		}
	}
	return nil
}

// keepOpen hides a completer's Close, so preflight, which closes the
// completer it is given, leaves the run's utility container running for the
// router.
type keepOpen struct{ llm.Completer }

// closeModel gives back the run's utility container, if preflight started
// one. It runs however the run ends, --keep-sandbox included.
func (r *run) closeModel(ctx context.Context) {
	if c, ok := r.model.(interface{ Close(context.Context) error }); ok {
		_ = c.Close(context.WithoutCancel(ctx))
	}
	r.model = nil
}
