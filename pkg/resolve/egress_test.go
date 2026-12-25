package resolve_test

import (
	"slices"
	"testing"

	"github.com/ringmaster217/fctl/pkg/resolve"
)

var platform = []string{"api.anthropic.com"}

func hosts(hs []resolve.EgressHost) []string {
	var out []string
	for _, h := range hs {
		out = append(out, h.Host)
	}
	return out
}

func TestEgress(t *testing.T) {
	noFactoryPolicy := func(t *testing.T) string {
		return swap(t, baseFactory, "networkPolicy:\n  allowedHosts: [factory.example.com]\n", "")
	}
	factoryPolicy := func(p string) func(t *testing.T) string {
		return func(t *testing.T) string {
			return swap(t, baseFactory, "networkPolicy:\n  allowedHosts: [factory.example.com]\n", p)
		}
	}
	tests := []struct {
		name        string
		factory     func(t *testing.T) string
		worker      string
		full        bool
		allowed     []string
		denied      []string
		policyLevel resolve.Level
	}{
		{name: "no policy anywhere", factory: noFactoryPolicy, full: true},
		{name: "null with nothing above", factory: noFactoryPolicy, worker: "networkPolicy: null\n", full: true},
		{name: "deny all", factory: noFactoryPolicy, worker: "networkPolicy: {}\n",
			allowed: platform, policyLevel: resolve.LevelWorker},
		{name: "allow only", factory: noFactoryPolicy, worker: "networkPolicy:\n  allowedHosts: [Registry.npmjs.org., pypi.org]\n",
			allowed: []string{"api.anthropic.com", "registry.npmjs.org", "pypi.org"}, policyLevel: resolve.LevelWorker},
		{name: "deny only", factory: noFactoryPolicy, worker: "networkPolicy:\n  deniedHosts: [evil.example]\n",
			allowed: platform, denied: []string{"evil.example"}, policyLevel: resolve.LevelWorker},
		{name: "allow and deny", factory: noFactoryPolicy, worker: "networkPolicy:\n  allowedHosts: [a.org, b.org]\n  deniedHosts: [b.org]\n",
			allowed: []string{"api.anthropic.com", "a.org"}, denied: []string{"b.org"}, policyLevel: resolve.LevelWorker},
		{name: "inherits from the factory",
			allowed: []string{"api.anthropic.com", "factory.example.com"}, policyLevel: resolve.LevelFactory},
		{name: "null inherits from the factory", worker: "networkPolicy: null\n",
			allowed: []string{"api.anthropic.com", "factory.example.com"}, policyLevel: resolve.LevelFactory},
		{name: "worker {} under a factory allowlist", worker: "networkPolicy: {}\n",
			allowed: platform, policyLevel: resolve.LevelWorker},
		{name: "factory deny all", factory: factoryPolicy("networkPolicy: {}\n"),
			allowed: platform, policyLevel: resolve.LevelFactory},
		{name: "invalid entries are left out", factory: noFactoryPolicy, worker: "networkPolicy:\n  allowedHosts: ['*.npmjs.org', ok.org]\n",
			allowed: []string{"api.anthropic.com", "ok.org"}, policyLevel: resolve.LevelWorker},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			files := map[string]string{"workers/builder/worker.md": builder(tt.worker)}
			if tt.factory != nil {
				files["factory.yaml"] = tt.factory(t)
			}
			res := resolve.Resolve(load(t, writeTree(t, tree(files))))
			w, _ := res.Worker("builder")
			e := w.Config.Egress(platform)
			if e.Full != tt.full {
				t.Fatalf("Full = %v; want %v", e.Full, tt.full)
			}
			if tt.full {
				if _, ok := e.Netpol(); ok {
					t.Error("Netpol() on full egress returned a policy")
				}
				return
			}
			if got := hosts(e.Allowed); !slices.Equal(got, tt.allowed) {
				t.Errorf("allowed = %v; want %v", got, tt.allowed)
			}
			if got := hosts(e.Denied); !slices.Equal(got, tt.denied) {
				t.Errorf("denied = %v; want %v", got, tt.denied)
			}
			if e.Policy.Level != tt.policyLevel {
				t.Errorf("policy level = %s; want %s", e.Policy.Level, tt.policyLevel)
			}
			if !e.Allowed[0].Platform || e.Allowed[0].Source.Level != resolve.LevelHarness {
				t.Errorf("first allowed host %+v is not the harness's platform host", e.Allowed[0])
			}
			p, ok := e.Netpol()
			if !ok {
				t.Fatal("Netpol() returned no policy")
			}
			if got := p.Effective(); len(got) != len(tt.allowed) {
				t.Errorf("Netpol().Effective() = %v; want %v", got, tt.allowed)
			}
		})
	}
}

func TestFactoryNetworkPolicyAndPlatformOnly(t *testing.T) {
	f := load(t, writeTree(t, tree(nil)))
	e := resolve.EgressOf(resolve.FactoryNetworkPolicy(f), platform)
	if e.Full || !slices.Equal(hosts(e.Allowed), []string{"api.anthropic.com", "factory.example.com"}) {
		t.Errorf("judge egress = %+v", e)
	}
	po := resolve.PlatformOnly(platform)
	if po.Full || !slices.Equal(hosts(po.Allowed), platform) || len(po.Denied) != 0 {
		t.Errorf("PlatformOnly = %+v", po)
	}
}
