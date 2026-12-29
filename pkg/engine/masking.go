package engine

import (
	"github.com/ringmaster217/fctl/pkg/auth"
	"github.com/ringmaster217/fctl/pkg/harness"
	"github.com/ringmaster217/fctl/pkg/resolve"
	"github.com/ringmaster217/fctl/pkg/secrets"
	"github.com/ringmaster217/fctl/pkg/spec"
	"github.com/ringmaster217/fctl/pkg/workspace"
)

// FactorySecrets returns every secret value a run of f can hold, for its
// masker (docs/security.md#channels): the GitHub token, every stored harness
// token, each worker's harness token (through its harness.auth) and secrets, the scorers'
// secrets, and each runner's registry credential with its token part.
// fctl score uses it too, so a judge that quotes any of them is masked.
// Values the provider does not have are left out.
func FactorySecrets(p secrets.Provider, reg *harness.Registry, f *spec.Factory, res *resolve.Resolution, getenv func(string) string, githubToken string) []secrets.Secret {
	out := []secrets.Secret{{Name: secrets.GitHubToken, Value: githubToken}}
	get := func(name string) {
		if s, ok, err := p.Get(name); err == nil && ok {
			out = append(out, secrets.WithParts(s)...)
		}
	}
	for _, h := range reg.Declared() {
		if h.TokenSecret == "" {
			continue
		}
		if s, ok, err := p.Get(h.TokenSecret); err == nil && ok {
			out = append(out, s)
		}
	}
	if res != nil {
		for _, w := range res.Workers {
			var a resolve.HarnessAuth
			if w.Config.Harness.Auth.State == resolve.Set {
				a = w.Config.Harness.Auth.Value
			}
			h := reg.DescribeOrDefault(w.Config.Harness.Type.Value)
			if tok, err := auth.HarnessToken(h, a, p, getenv); err == nil {
				out = append(out, secrets.Secret{Name: h.TokenSecret, Value: tok.Value})
			}
			for _, n := range w.Config.Secrets.Value {
				get(n)
			}
		}
	}
	if f != nil {
		for _, sc := range f.Scorers() {
			for _, n := range sc.Secrets.Value() {
				get(n.Value())
			}
		}
		for _, rn := range f.Runners() {
			if rc, err := workspace.RunnerFor(rn); err == nil && rc.RegistrySecret != "" {
				get(rc.RegistrySecret)
			}
		}
	}
	return out
}
