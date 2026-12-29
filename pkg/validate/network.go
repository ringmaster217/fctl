package validate

import (
	"fmt"
	"net/url"
	"slices"

	"github.com/ringmaster217/fctl/pkg/diag"
	"github.com/ringmaster217/fctl/pkg/harness"
	"github.com/ringmaster217/fctl/pkg/netpol"
	"github.com/ringmaster217/fctl/pkg/resolve"
	"github.com/ringmaster217/fctl/pkg/spec"
)

// NetworkNote is the page that explains network policies. Every network.*
// hint points to a section of it.
const NetworkNote = "docs/network.md"

// Network checks every networkPolicy against fctl's reading of it
// (docs/network.md): entries must be literal hostnames or IP addresses, a
// policy may not deny a platform host, a bare deniedHosts list does nothing,
// and a worker's url MCP servers should be reachable under its policy. f must
// come from spec.Assemble.
func Network(f *spec.Factory, c *diag.Collector) {
	m := f.Manifest()
	res := resolve.Resolve(f)
	// The factory's policy reaches every worker that inherits it and every
	// sandboxed judge, which runs on the foreman's harness.
	factoryPlatform := harness.Builtin.PlatformHosts(harness.Default)
	if fw, ok := res.Foreman(); ok {
		factoryPlatform = platformHostsOf(&fw.Config)
	}
	for _, w := range res.Workers {
		if src := w.Config.NetworkPolicy.Source; src.Level == resolve.LevelFactory {
			factoryPlatform = append(factoryPlatform, platformHostsOf(&w.Config)...)
		}
	}
	if m != nil {
		checkPolicy(c, m.NetworkPolicy, factoryPlatform)
	}
	for _, w := range f.Workers() {
		rw, ok := res.Worker(w.Name)
		if !ok {
			continue
		}
		checkPolicy(c, w.NetworkPolicy, platformHostsOf(&rw.Config))
	}
	for _, w := range res.Workers {
		checkMCPHosts(c, f, w)
	}
}

func platformHostsOf(cfg *resolve.Config) []string {
	t := harness.Default
	if cfg.Harness.Type.State == resolve.Set && cfg.Harness.Type.Value != "" {
		t = cfg.Harness.Type.Value
	}
	return harness.Builtin.PlatformHosts(t)
}

func addNetwork(c *diag.Collector, code diag.Code, pos diag.Pos, msg, fix, anchor string) {
	c.Add(diag.Diagnostic{Code: code, Pos: pos, Message: msg, Hint: fmt.Sprintf("%s; see fctl %s#%s", fix, NetworkNote, anchor)})
}

func checkPolicy(c *diag.Collector, f spec.Field[spec.NetworkPolicy], platform []string) {
	np, ok := f.Get()
	if !ok {
		return
	}
	entries := func(list spec.Field[[]spec.Field[string]], key string) []spec.Field[string] {
		var out []spec.Field[string]
		for _, e := range list.Value() {
			if _, err := netpol.Normalize(e.Value()); err != nil {
				addNetwork(c, diag.NetworkHostInvalid, e.Pos(),
					fmt.Sprintf("networkPolicy.%s entry %q: %v", key, e.Value(), err),
					"write a literal hostname or IP address, such as registry.npmjs.org; any port matches", "host-matching")
				continue
			}
			out = append(out, e)
		}
		return out
	}
	entries(np.AllowedHosts, "allowedHosts")
	denied := entries(np.DeniedHosts, "deniedHosts")
	plat, _ := netpol.New(platform, nil, nil)
	for _, e := range denied {
		h, _ := netpol.Normalize(e.Value())
		if slices.Contains(plat.Platform, h) {
			addNetwork(c, diag.NetworkPlatformHostDenied, e.Pos(),
				fmt.Sprintf("networkPolicy.deniedHosts denies %s, a platform host the harness needs to reach its model", h),
				"remove it from deniedHosts: agents cannot run without their platform hosts", "platform-hosts")
		}
	}
	if len(np.DeniedHosts.Value()) > 0 && len(np.AllowedHosts.Value()) == 0 {
		addNetwork(c, diag.NetworkDeniedWithoutAllowed, np.DeniedHosts.KeyPos(),
			"networkPolicy has deniedHosts but no allowedHosts, so it allows only platform hosts and the deniedHosts list does nothing",
			"list the hosts to allow in allowedHosts, or remove deniedHosts (a policy is an allowlist)", "what-a-policy-allows")
	}
}

// checkMCPHosts warns about each url MCP server of w whose host w's
// effective policy does not allow. command servers run inside the sandbox
// under the same policy, so there is nothing to check for them.
func checkMCPHosts(c *diag.Collector, f *spec.Factory, w *resolve.Worker) {
	e := w.Config.Egress(platformHostsOf(&w.Config))
	pol, ok := e.Netpol()
	if !ok || w.Config.MCPServers.State != resolve.Set {
		return
	}
	for _, s := range w.Config.MCPServers.Value {
		if s.URL == "" {
			continue
		}
		u, err := url.Parse(s.URL)
		if err != nil || u.Hostname() == "" {
			continue
		}
		if allowed, _ := pol.Decide(u.Hostname()); allowed {
			continue
		}
		host, _ := netpol.Normalize(u.Hostname())
		if host == "" {
			host = u.Hostname()
		}
		addNetwork(c, diag.NetworkMCPHostNotAllowed, mcpURLPos(f, w, s.Name),
			fmt.Sprintf("worker %q has MCP server %q at %s, but its networkPolicy (%s) does not allow that host", w.Name, s.Name, host, policyWhere(e.Policy)),
			fmt.Sprintf("add %s to allowedHosts, or the session cannot reach the server", host), "mcp-servers")
	}
}

func policyWhere(src resolve.Source) string {
	if src.File == "" {
		return string(src.Level)
	}
	return fmt.Sprintf("set at %s:%d", src.File, src.Line)
}

// mcpURLPos finds where the url of w's effective MCP server name was
// written, falling back to the mcpServers key.
func mcpURLPos(f *spec.Factory, w *resolve.Worker, name string) diag.Pos {
	v := w.Config.MCPServers
	var servers spec.Map[spec.MCPServer]
	switch v.Source.Level {
	case resolve.LevelWorker:
		for _, sw := range f.Workers() {
			if sw.Name == w.Name {
				servers = sw.MCPServers.Value()
			}
		}
	case resolve.LevelWorkerDefaults:
		if m := f.Manifest(); m != nil {
			servers = m.WorkerDefaults.Value().MCPServers.Value()
		}
	}
	if e, ok := servers.Lookup(name); ok && e.Value.URL.IsSet() {
		return e.Value.URL.Pos()
	}
	return v.Source.Pos
}
