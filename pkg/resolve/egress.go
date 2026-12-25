package resolve

import (
	"github.com/ringmaster217/fctl/pkg/netpol"
	"github.com/ringmaster217/fctl/pkg/spec"
)

// LevelHarness is the source of a platform host: the effective harness's
// adapter declares it (harness.Descriptor.PlatformHosts).
const LevelHarness Level = "harness"

// EgressHost is one host in an effective egress, with where it came from.
type EgressHost struct {
	Host   string `json:"host"` // normalized (netpol.Normalize)
	Source Source `json:"source"`
	// Platform marks a platform host of the effective harness.
	Platform bool `json:"platform,omitempty"`
}

// Egress is what a container may reach (docs/network.md). Full is true when
// no networkPolicy applies: the container has full egress and no proxy.
// Otherwise the container reaches Allowed only: the platform hosts and
// allowedHosts, minus deniedHosts.
type Egress struct {
	Full    bool         `json:"full"`
	Policy  Source       `json:"policy"`            // the networkPolicy that applies; zero when Full
	Allowed []EgressHost `json:"allowed,omitempty"` // platform hosts first, then allowedHosts in written order
	Denied  []EgressHost `json:"denied,omitempty"`  // deniedHosts in written order
}

// EgressOf computes the effective egress of a networkPolicy value under a
// harness with the given platform hosts. Entries that do not normalize are
// left out (validation reports them as network.host-invalid).
func EgressOf(p Value[NetworkPolicy], platformHosts []string) Egress {
	if p.State != Set {
		return Egress{Full: true}
	}
	e := Egress{Policy: p.Source}
	denied := map[string]bool{}
	for _, h := range p.Value.DeniedHosts {
		n, err := netpol.Normalize(h)
		if err != nil || denied[n] {
			continue
		}
		denied[n] = true
		e.Denied = append(e.Denied, EgressHost{Host: n, Source: p.Source})
	}
	seen := map[string]bool{}
	add := func(h string, src Source, platform bool) {
		n, err := netpol.Normalize(h)
		if err != nil || seen[n] || denied[n] {
			return
		}
		seen[n] = true
		e.Allowed = append(e.Allowed, EgressHost{Host: n, Source: src, Platform: platform})
	}
	for _, h := range platformHosts {
		add(h, Source{Level: LevelHarness}, true)
	}
	for _, h := range p.Value.AllowedHosts {
		add(h, p.Source, false)
	}
	return e
}

// Egress is c's effective egress under a harness with the given platform
// hosts.
func (c *Config) Egress(platformHosts []string) Egress {
	return EgressOf(c.NetworkPolicy, platformHosts)
}

// Netpol returns the policy the egress proxy enforces, or false when Full.
func (e Egress) Netpol() (netpol.Policy, bool) {
	if e.Full {
		return netpol.Policy{}, false
	}
	var plat, allowed, denied []string
	for _, h := range e.Allowed {
		if h.Platform {
			plat = append(plat, h.Host)
		} else {
			allowed = append(allowed, h.Host)
		}
	}
	for _, h := range e.Denied {
		denied = append(denied, h.Host)
	}
	p, _ := netpol.New(plat, allowed, denied) // already normalized
	return p, true
}

// FactoryNetworkPolicy is factory.yaml's top-level networkPolicy, the policy
// a sandboxed judge runs under (scorers declare none).
func FactoryNetworkPolicy(f *spec.Factory) Value[NetworkPolicy] {
	var v Value[NetworkPolicy]
	if m := f.Manifest(); m != nil {
		v = nullable(v, m.NetworkPolicy, LevelFactory, networkPolicy)
	}
	return v
}

// PlatformOnly is the egress of a container that may reach only the platform
// hosts, such as the utility container behind the router and classification
// judges.
func PlatformOnly(platformHosts []string) Egress {
	return EgressOf(Value[NetworkPolicy]{State: Set, Source: Source{Level: LevelDefault}}, platformHosts)
}
