package validate

import (
	"fmt"
	"slices"

	"github.com/ringmaster217/fctl/pkg/diag"
	"github.com/ringmaster217/fctl/pkg/spec"
)

// repoUse is one reference to a factory repository.
type repoUse struct {
	what string // "requiredRepos entry" or "hook repository"
	ref  spec.RepoRef
}

const (
	useRequired = "requiredRepos entry"
	useHook     = "hook repository"
)

// repoUses lists every reference: factory hooks, workerDefaults hooks, each
// worker's requiredRepos and hooks, each automation's requiredRepos.
func repoUses(env *checkEnv) []repoUse {
	var out []repoUse
	hooks := func(f spec.Field[[]spec.HookSource]) {
		for _, h := range f.Value() {
			if r, ok := h.Repository.Get(); ok {
				out = append(out, repoUse{useHook, r})
			}
		}
	}
	required := func(f spec.Field[[]spec.RepoRef]) {
		for _, r := range f.Value() {
			out = append(out, repoUse{useRequired, r})
		}
	}
	hooks(env.manifest.Hooks)
	if wd, ok := env.manifest.WorkerDefaults.Get(); ok {
		hooks(wd.Hooks)
	}
	for _, w := range env.f.Workers() {
		required(w.RequiredRepos)
		hooks(w.Hooks)
	}
	for _, a := range env.f.Automations() {
		required(a.RequiredRepos)
	}
	return out
}

// repoLookup is what factory.yaml declares for one owner/name.
type repoLookup struct {
	forges []string // distinct effective forges, sorted; "" = unknown forge
	found  bool
}

func lookupRepo(m *spec.Manifest, ref spec.RepoRef) repoLookup {
	single := ""
	if fs := m.CodeForges.Value(); len(fs) == 1 {
		single = fs[0].Value()
	}
	want, hasForge := ref.CodeForge.Get()
	var l repoLookup
	for _, r := range m.Repositories.Value() {
		if r.Owner.Value() != ref.Owner.Value() || r.Name.Value() != ref.Name.Value() {
			continue
		}
		eff := r.CodeForge.Or(single) // effective forge
		if !contains(l.forges, eff) {
			l.forges = append(l.forges, eff)
		}
		if !hasForge || eff == want || eff == "" { // an unknown forge matches any
			l.found = true
		}
	}
	slices.Sort(l.forges)
	return l
}

func repoDisplay(owner, name string) string { return owner + "/" + name }

func refDisplay(r spec.RepoRef) string { return repoDisplay(r.Owner.Value(), r.Name.Value()) }

// displayForges quotes each forge; an unknown forge shows as (no codeForge).
func displayForges(forges []string) []string {
	out := make([]string, len(forges))
	for i, f := range forges {
		if f == "" {
			out[i] = "(no codeForge)"
		} else {
			out[i] = fmt.Sprintf("%q", f)
		}
	}
	return out
}

func forgeOptions(forges []string) []string {
	var out []string
	for _, f := range forges {
		if f != "" {
			out = append(out, "codeForge: "+f)
		}
	}
	return out
}

// checkRepositoryForges reports repository entries without codeForge when
// codeForges lists several forges.
func checkRepositoryForges(env *checkEnv, c *diag.Collector) {
	forges := env.manifest.CodeForges.Value()
	if len(forges) < 2 {
		return
	}
	var opts []string
	for _, f := range forges {
		opts = append(opts, "codeForge: "+f.Value())
	}
	for _, r := range env.manifest.Repositories.Value() {
		if r.CodeForge.IsSet() {
			continue
		}
		c.Add(diag.Diagnostic{
			Code:    diag.RepoForgeMissing,
			Pos:     r.Pos,
			Message: fmt.Sprintf("repository %q must declare codeForge, because codeForges lists more than one forge", repoDisplay(r.Owner.Value(), r.Name.Value())),
			Hint:    "add " + orList(opts),
		})
	}
}

// checkRepoRefsDeclared reports repository references that match nothing.
func checkRepoRefsDeclared(env *checkEnv, c *diag.Collector) {
	var declared []string
	for _, r := range env.manifest.Repositories.Value() {
		declared = append(declared, repoDisplay(r.Owner.Value(), r.Name.Value()))
	}
	slices.Sort(declared)
	declared = slices.Compact(declared)
	for _, u := range repoUses(env) {
		l := lookupRepo(env.manifest, u.ref)
		if l.found {
			continue
		}
		name := refDisplay(u.ref)
		msg := fmt.Sprintf("%s %q matches no repository in factory.yaml", u.what, name)
		if forge, ok := u.ref.CodeForge.Get(); ok {
			msg = fmt.Sprintf("%s %q on %q matches no repository in factory.yaml", u.what, name, forge)
		}
		var hint string
		if len(l.forges) > 0 {
			hint = fmt.Sprintf("factory.yaml declares %q on %s", name, andList(displayForges(l.forges)))
		} else {
			hint = notFoundHint(name, declared, "add it to repositories in factory.yaml")
		}
		c.Add(diag.Diagnostic{Code: diag.RepoNotDeclared, Pos: u.ref.Pos, Message: msg, Hint: hint})
	}
}

// checkRepoRefsUnambiguous reports references without codeForge whose
// owner/name sits on several forges.
func checkRepoRefsUnambiguous(env *checkEnv, c *diag.Collector) {
	for _, u := range repoUses(env) {
		if u.ref.CodeForge.IsSet() {
			continue
		}
		l := lookupRepo(env.manifest, u.ref)
		if len(l.forges) < 2 {
			continue
		}
		c.Add(diag.Diagnostic{
			Code:    diag.RepoAmbiguous,
			Pos:     u.ref.Pos,
			Message: fmt.Sprintf("%s %q is ambiguous: factory.yaml declares it on %s", u.what, refDisplay(u.ref), andList(displayForges(l.forges))),
			Hint:    "add " + orList(forgeOptions(l.forges)),
		})
	}
}
