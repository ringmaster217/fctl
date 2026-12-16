package resolve

import "github.com/ringmaster217/fctl/pkg/spec"

func requiredRepos(f spec.Field[[]spec.RepoRef], level Level) []RequiredRepo {
	out := []RequiredRepo{}
	for _, r := range f.Value() {
		out = append(out, RequiredRepo{RepoRef: repoRef(r), Source: Source{Level: level, Pos: r.Pos}})
	}
	return out
}

// repositories returns the repositories prepared for a run: every
// non-deferred declaration plus every declaration matched by req, in
// factory.yaml order. req lists the worker's entries before the automation's.
func repositories(m *spec.Manifest, req []RequiredRepo) []Repository {
	out := []Repository{}
	if m == nil {
		return out
	}
	decl := m.Repositories.Value()
	requiredBy := make([][]Source, len(decl))
	for _, rr := range req {
		for _, i := range m.MatchRepos(rr.Owner, rr.Name, rr.CodeForge) {
			requiredBy[i] = append(requiredBy[i], rr.Source)
		}
	}
	for i, r := range decl {
		deferred := r.Deferred.Or(false)
		if deferred && len(requiredBy[i]) == 0 {
			continue // deferred repositories are prepared only when listed (SPEC §5.1)
		}
		out = append(out, Repository{
			Owner: r.Owner.Value(), Name: r.Name.Value(), CodeForge: m.EffectiveForge(r),
			Deferred: deferred, Declared: Source{Level: LevelFactory, Pos: r.Pos}, RequiredBy: requiredBy[i],
		})
	}
	return out
}
