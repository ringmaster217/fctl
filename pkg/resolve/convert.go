package resolve

import "github.com/ringmaster217/fctl/pkg/spec"

// The conversions copy: nothing they return aliases spec data.

func strs(in []spec.Field[string]) []string {
	out := make([]string, len(in))
	for i, s := range in {
		out[i] = s.Value()
	}
	return out
}

func strMap(f spec.Field[spec.Map[spec.Field[string]]]) map[string]string {
	m, ok := f.Get()
	if !ok {
		return nil
	}
	out := make(map[string]string, len(m))
	for _, e := range m {
		out[e.Key] = e.Value.Value()
	}
	return out
}

func mcpServers(in spec.Map[spec.MCPServer]) []MCPServer {
	out := make([]MCPServer, 0, len(in))
	for _, e := range in {
		s := e.Value
		ms := MCPServer{
			Name:    e.Key,
			Command: s.Command.Value(),
			URL:     s.URL.Value(),
			Env:     strMap(s.Env),
			Headers: strMap(s.Headers),
		}
		if a, ok := s.Args.Get(); ok {
			ms.Args = strs(a)
		}
		out = append(out, ms)
	}
	return out
}

func networkPolicy(p spec.NetworkPolicy) NetworkPolicy {
	var out NetworkPolicy
	if a, ok := p.AllowedHosts.Get(); ok {
		out.AllowedHosts = strs(a)
	}
	if d, ok := p.DeniedHosts.Get(); ok {
		out.DeniedHosts = strs(d)
	}
	return out
}

func harnessAuth(a spec.HarnessAuth) HarnessAuth {
	return HarnessAuth{Source: a.Source.Value(), SecretName: a.SecretName.Value()}
}

func repoRef(r spec.RepoRef) RepoRef {
	return RepoRef{Owner: r.Owner.Value(), Name: r.Name.Value(), CodeForge: r.CodeForge.Value()}
}

func hooks(in []spec.HookSource) []Hook {
	out := make([]Hook, 0, len(in))
	for _, h := range in {
		x := Hook{
			Format:        h.Format.Value(),
			Path:          h.Path.Value(),
			Strict:        h.Strict.Or(false),
			OnAsk:         h.OnAsk.Or("deny"),
			AllowDeferred: h.AllowDeferred.Or(false),
		}
		if r, ok := h.Repository.Get(); ok {
			rr := repoRef(r)
			x.Repository = &rr
		}
		out = append(out, x)
	}
	return out
}
