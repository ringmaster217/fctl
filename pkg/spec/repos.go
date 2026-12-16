package spec

// EffectiveForge returns r's code forge: its codeForge, else the only entry of
// codeForges, else "" (unknown).
func (m *Manifest) EffectiveForge(r Repository) string {
	if f, ok := r.CodeForge.Get(); ok {
		return f
	}
	if fs := m.CodeForges.Value(); len(fs) == 1 {
		return fs[0].Value()
	}
	return ""
}

// MatchRepos returns, in order, the indexes of the repositories entries that a
// reference to owner/name matches (SPEC §5.1). codeForge is "" when the
// reference names no forge, which matches every forge; otherwise it matches
// entries on that forge and entries whose forge is unknown.
func (m *Manifest) MatchRepos(owner, name, codeForge string) []int {
	var out []int
	for i, r := range m.Repositories.Value() {
		if r.Owner.Value() != owner || r.Name.Value() != name {
			continue
		}
		eff := m.EffectiveForge(r)
		if codeForge == "" || eff == codeForge || eff == "" {
			out = append(out, i)
		}
	}
	return out
}
