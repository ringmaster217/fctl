package resolve

import (
	"slices"

	"github.com/ringmaster217/fctl/pkg/blueprint"
	"github.com/ringmaster217/fctl/pkg/spec"
)

// Resolve computes the effective configuration of every worker, automation and
// scorer in f, with the source of every value. f must be non-nil. Only trust
// the result for a factory with no error diagnostics; on others it never
// panics but leaves what it cannot decide unresolved.
func Resolve(f *spec.Factory) *Resolution {
	r := &Resolution{Workers: []*Worker{}, Automations: []*Automation{}, Scorers: []*Scorer{}}
	m := f.Manifest() // may be nil
	skills := f.Skills()
	byName := map[string]*Worker{}
	workers := f.Workers()
	for _, w := range workers {
		rw := resolveWorker(m, w, skills)
		r.Workers = append(r.Workers, rw)
		byName[w.Name] = rw
	}
	foreman := soleForeman(workers)
	var g *blueprint.Graph
	if bp, ok := f.Blueprint(); ok {
		g = blueprint.New(bp)
	}
	for _, a := range f.Automations() {
		r.Automations = append(r.Automations, resolveAutomation(m, a, byName, foreman, g))
	}
	for _, s := range f.Scorers() {
		r.Scorers = append(r.Scorers, resolveScorer(m, s))
	}
	return r
}

// soleForeman returns the only foreman, or nil when there are none or several.
func soleForeman(workers []*spec.Worker) *spec.Worker {
	var found *spec.Worker
	for _, w := range workers {
		if !w.IsForeman() {
			continue
		}
		if found != nil {
			return nil
		}
		found = w
	}
	return found
}

func resolveWorker(m *spec.Manifest, w *spec.Worker, skills []spec.Entry) *Worker {
	var c Config
	if m != nil {
		if wd, ok := m.WorkerDefaults.Get(); ok {
			c.Harness = applySelection(c.Harness, wd.Model, wd.Harness, LevelWorkerDefaults)
			c.Runner = nullable(c.Runner, wd.Runner, LevelWorkerDefaults, same[string])
			c.Secrets = collection(c.Secrets, wd.Secrets, LevelWorkerDefaults, strs, emptyStrs)
			c.MCPServers = collection(c.MCPServers, wd.MCPServers, LevelWorkerDefaults, mcpServers, emptyMCP)
			c.Hooks = collection(c.Hooks, wd.Hooks, LevelWorkerDefaults, hooks, emptyHooks)
		}
		// Factory top level. Top-level secrets and mcpServers are not
		// inherited (docs/resolution.md). To change the mcpServers reading,
		// apply m.MCPServers with LevelFactory here, before workerDefaults.
		c.NetworkPolicy = nullable(c.NetworkPolicy, m.NetworkPolicy, LevelFactory, networkPolicy)
		c.FactoryHooks = collection(c.FactoryHooks, m.Hooks, LevelFactory, hooks, emptyHooks)
	}
	c.Harness = applySelection(c.Harness, w.Model, w.Harness, LevelWorker)
	c.Runner = nullable(c.Runner, w.Runner, LevelWorker, same[string])
	c.Secrets = collection(c.Secrets, w.Secrets, LevelWorker, strs, emptyStrs)
	c.MCPServers = collection(c.MCPServers, w.MCPServers, LevelWorker, mcpServers, emptyMCP)
	c.NetworkPolicy = nullable(c.NetworkPolicy, w.NetworkPolicy, LevelWorker, networkPolicy)
	c.Hooks = collection(c.Hooks, w.Hooks, LevelWorker, hooks, emptyHooks)
	c.RequiredRepos = requiredRepos(w.RequiredRepos, LevelWorker)
	c.Repositories = repositories(m, c.RequiredRepos)
	c.Skills = skillsFor(skills, w.Name)
	return &Worker{Name: w.Name, Path: w.Path, Role: w.Role(), Extends: w.Extends.Value(), Config: c}
}

func resolveAutomation(m *spec.Manifest, a *spec.Automation, byName map[string]*Worker, foreman *spec.Worker, g *blueprint.Graph) *Automation {
	out := &Automation{Name: a.Name, Path: a.Path, Enabled: a.Enabled.Or(true)}
	if st, ok := a.Stage.Get(); ok { // stage wins if both are (invalidly) set
		out.Target = Target{Kind: TargetStage, Name: st, Source: sourceOf(LevelAutomation, a.Stage)}
		if g != nil {
			if s, ok := g.StageByName(st); ok {
				out.Target.StageWorker, _ = g.Worker(s) // "" for imported scopes
			}
		}
		return out // no cascade (SPEC §5.4: stage targets declare no overrides)
	}
	out.Target = Target{Kind: TargetWorker}
	if wn, ok := a.Worker.Get(); ok {
		out.Target.Name, out.Target.Source = wn, sourceOf(LevelAutomation, a.Worker)
	} else if foreman != nil {
		out.Target.Name = foreman.Name
		out.Target.Source = Source{Level: LevelDefault, Pos: foreman.WorkerRole.KeyPos()}
	}
	w, ok := byName[out.Target.Name]
	if !ok {
		return out // Config stays nil
	}
	c := w.Config // struct copy; slices below are rebuilt or cloned, never appended to in place
	c.Harness = applySelection(c.Harness, a.Model, a.Harness, LevelAutomation)
	c.Runner = nullable(c.Runner, a.Runner, LevelAutomation, same[string])
	c.Secrets = collection(c.Secrets, a.Secrets, LevelAutomation, strs, emptyStrs)
	c.MCPServers = collection(c.MCPServers, a.MCPServers, LevelAutomation, mcpServers, emptyMCP)
	c.RequiredRepos = slices.Concat(w.Config.RequiredRepos, requiredRepos(a.RequiredRepos, LevelAutomation))
	if c.RequiredRepos == nil {
		c.RequiredRepos = []RequiredRepo{}
	}
	c.Repositories = repositories(m, c.RequiredRepos)
	c.Skills = slices.Clone(w.Config.Skills)
	if c.Skills == nil {
		c.Skills = []Skill{}
	}
	out.Config = &c
	return out
}

func resolveScorer(m *spec.Manifest, s *spec.Scorer) *Scorer {
	var c ScorerConfig
	if m != nil {
		if sd, ok := m.ScorerDefaults.Get(); ok {
			c.Model = nullable(c.Model, sd.Model, LevelScorerDefaults, same[string])
			c.Runner = nullable(c.Runner, sd.Runner, LevelScorerDefaults, same[string])
			c.Secrets = collection(c.Secrets, sd.Secrets, LevelScorerDefaults, strs, emptyStrs)
			c.MCPServers = collection(c.MCPServers, sd.MCPServers, LevelScorerDefaults, mcpServers, emptyMCP)
		}
	}
	c.Model = nullable(c.Model, s.Model, LevelScorer, same[string])
	c.Runner = nullable(c.Runner, s.Runner, LevelScorer, same[string])
	c.Secrets = collection(c.Secrets, s.Secrets, LevelScorer, strs, emptyStrs)
	c.MCPServers = collection(c.MCPServers, s.MCPServers, LevelScorer, mcpServers, emptyMCP)
	return &Scorer{Slug: s.Slug, Name: s.Name.Value(), Path: s.Path, Config: c}
}
