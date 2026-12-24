package validate

import (
	"slices"
	"strings"
	"testing"

	"github.com/ringmaster217/fctl/pkg/diag"
)

func TestNetwork(t *testing.T) {
	const (
		invalid  = "network.host-invalid"
		platform = "network.platform-host-denied"
		bare     = "network.denied-without-allowed"
		mcp      = "network.mcp-host-not-allowed"
	)
	cases := []struct {
		name     string
		files    map[string]string
		want     []string
		contains []string
	}{
		{"deny all factory", tree(map[string]string{"factory.yaml": baseFactory + "networkPolicy: {}\n"}), []string{}, nil},
		{"deny all worker", tree(map[string]string{"workers/builder/worker.md": workerMD("networkPolicy: {}\n")}), []string{}, nil},
		{"null", tree(map[string]string{"workers/builder/worker.md": workerMD("networkPolicy: null\n")}), []string{}, nil},
		{"allow list", tree(map[string]string{"factory.yaml": baseFactory + "networkPolicy:\n  allowedHosts: [api.github.com, 10.0.0.1, '[::1]', Registry.NPMJS.org.]\n"}), []string{}, nil},
		{"wildcard", tree(map[string]string{"workers/builder/worker.md": workerMD("networkPolicy:\n  allowedHosts: ['*.npmjs.org']\n")}),
			[]string{invalid + " workers/builder/worker.md:4"}, []string{"wildcards"}},
		{"scheme and port in deniedHosts", tree(map[string]string{"factory.yaml": baseFactory + "networkPolicy:\n  allowedHosts: [a.org]\n  deniedHosts: [https://b.org, c.org:443]\n"}),
			[]string{invalid + " factory.yaml:12", invalid + " factory.yaml:12"}, []string{"scheme", "port"}},
		{"platform host denied", tree(map[string]string{"workers/builder/worker.md": workerMD("networkPolicy:\n  allowedHosts: [a.org]\n  deniedHosts: [api.anthropic.com.]\n")}),
			[]string{platform + " workers/builder/worker.md:5"}, []string{"api.anthropic.com"}},
		{"platform host denied by factory", tree(map[string]string{"factory.yaml": baseFactory + "networkPolicy:\n  allowedHosts: [a.org]\n  deniedHosts: [API.ANTHROPIC.COM]\n"}),
			[]string{platform + " factory.yaml:12"}, nil},
		{"denied without allowed", tree(map[string]string{"workers/builder/worker.md": workerMD("networkPolicy:\n  deniedHosts: [evil.example]\n")}),
			[]string{bare + " workers/builder/worker.md:4"}, []string{"does nothing"}},
		{"denied with empty allowed", tree(map[string]string{"workers/builder/worker.md": workerMD("networkPolicy:\n  allowedHosts: []\n  deniedHosts: [evil.example]\n")}),
			[]string{bare + " workers/builder/worker.md:5"}, nil},
		{"mcp host not allowed", tree(map[string]string{"workers/builder/worker.md": workerMD("networkPolicy: {}\nmcpServers:\n  t:\n    url: https://mcp.example.com/sse\n")}),
			[]string{mcp + " workers/builder/worker.md:6"}, []string{"mcp.example.com", "set at workers/builder/worker.md:3"}},
		{"mcp host allowed", tree(map[string]string{"workers/builder/worker.md": workerMD("networkPolicy:\n  allowedHosts: [mcp.example.com]\nmcpServers:\n  t:\n    url: https://MCP.example.com:8443/sse\n")}), []string{}, nil},
		{"mcp host denied", tree(map[string]string{"workers/builder/worker.md": workerMD("networkPolicy:\n  allowedHosts: [mcp.example.com, a.org]\n  deniedHosts: [mcp.example.com]\nmcpServers:\n  t:\n    url: https://mcp.example.com/sse\n")}),
			[]string{mcp + " workers/builder/worker.md:8"}, nil},
		{"mcp from workerDefaults under factory policy", tree(map[string]string{"factory.yaml": strings.Replace(baseFactory, "workerDefaults:\n", "workerDefaults:\n  mcpServers:\n    t:\n      url: https://mcp.example.com\n", 1) + "networkPolicy: {}\n"}),
			[]string{mcp + " factory.yaml:9"}, nil},
		{"mcp command server", tree(map[string]string{"workers/builder/worker.md": workerMD("networkPolicy: {}\nmcpServers:\n  t:\n    command: npx\n")}), []string{}, nil},
		{"mcp without policy", tree(map[string]string{"workers/builder/worker.md": workerMD("mcpServers:\n  t:\n    url: https://mcp.example.com\n")}), []string{}, nil},
	}
	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			ds := pipelineWith(t, writeTree(t, tt.files), Network)
			got := brief(ds)
			if got == nil {
				got = []string{}
			}
			if !slices.Equal(got, tt.want) {
				t.Fatalf("diagnostics\n got: %q\nwant: %q\n%s", got, tt.want, renderDiags(t, ds))
			}
			for _, d := range ds {
				if !strings.Contains(d.Hint, "see fctl docs/network.md#") {
					t.Errorf("hint %q does not point to docs/network.md", d.Hint)
				}
			}
			for _, sub := range tt.contains {
				if !slices.ContainsFunc(ds, func(d diag.Diagnostic) bool {
					return strings.Contains(d.Message, sub) || strings.Contains(d.Hint, sub)
				}) {
					t.Errorf("no diagnostic contains %q\n%s", sub, renderDiags(t, ds))
				}
			}
		})
	}
}
