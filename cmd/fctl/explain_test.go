package main

import (
	"bytes"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ringmaster217/fctl/pkg/resolve"
	"github.com/ringmaster217/fctl/pkg/validate"
)

func TestFormatValue(t *testing.T) {
	repo := &resolve.RepoRef{Owner: "acme", Name: "app"}
	for _, tt := range []struct {
		name string
		in   any
		want string
	}{
		{"string", "claude-code", "claude-code"},
		{"empty string", "", `""`},
		{"list", []string{"A", "B"}, "A, B"},
		{"auth", resolve.HarnessAuth{Source: "subscription"}, "subscription"},
		{"auth secret", resolve.HarnessAuth{Source: "secret", SecretName: "CLAUDE_TOKEN"}, "secret: CLAUDE_TOKEN"},
		{"mcp", []resolve.MCPServer{
			{Name: "web", URL: "https://x.test/mcp", Env: map[string]string{"A": "b"}},
			{Name: "fs", Command: "npx", Args: []string{"-y", "fs"}},
			{Name: "bare", Command: "tool"},
		}, "web (https://x.test/mcp), fs (npx -y fs), bare (tool)"},
		{"deny all", resolve.NetworkPolicy{}, "{} (platform hosts only)"},
		{"allow", resolve.NetworkPolicy{AllowedHosts: []string{"a.test", "b.test"}}, "allow a.test, b.test"},
		{"allow deny", resolve.NetworkPolicy{AllowedHosts: []string{"a.test"}, DeniedHosts: []string{"c.test"}}, "allow a.test; deny c.test"},
		{"deny only", resolve.NetworkPolicy{DeniedHosts: []string{"c.test"}}, "deny c.test"},
		{"hooks", []resolve.Hook{{Format: "claude", Path: "h.json"}, {Format: "claude", Path: "g.json", Repository: repo}}, "claude h.json, claude g.json in acme/app"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			if got := formatValue(tt.in); got != tt.want {
				t.Errorf("formatValue = %q, want %q", got, tt.want)
			}
		})
	}
	t.Run("unknown type panics", func(t *testing.T) {
		defer func() {
			if r := recover(); r == nil || !strings.Contains(r.(string), "int") {
				t.Errorf("recover = %v", r)
			}
		}()
		formatValue(42)
	})
}

// TestFormatValueCoversSettings fails when resolve grows a value type that
// formatValue does not know.
func TestFormatValueCoversSettings(t *testing.T) {
	str := resolve.Value[string]{State: resolve.Set, Value: "x"}
	c := resolve.Config{
		Harness: resolve.Harness{
			Type: str, Model: str, ReasoningLevel: str,
			Auth: resolve.Value[resolve.HarnessAuth]{State: resolve.Set, Value: resolve.HarnessAuth{Source: "secret", SecretName: "T"}},
		},
		Runner:        str,
		Secrets:       resolve.Value[[]string]{State: resolve.Set, Value: []string{"S"}},
		MCPServers:    resolve.Value[[]resolve.MCPServer]{State: resolve.Set, Value: []resolve.MCPServer{{Name: "m", URL: "u"}}},
		NetworkPolicy: resolve.Value[resolve.NetworkPolicy]{State: resolve.Set, Value: resolve.NetworkPolicy{AllowedHosts: []string{"h"}}},
		Hooks:         resolve.Value[[]resolve.Hook]{State: resolve.Set, Value: []resolve.Hook{{Format: "f", Path: "p"}}},
		FactoryHooks:  resolve.Value[[]resolve.Hook]{State: resolve.Set, Value: []resolve.Hook{{Format: "f", Path: "p"}}},
	}
	sc := resolve.ScorerConfig{Model: str, Runner: str, Secrets: c.Secrets, MCPServers: c.MCPServers}
	for _, ss := range [][]resolve.Setting{c.Settings(), sc.Settings()} {
		for _, s := range ss {
			if s.State != resolve.Set || s.Value == nil {
				t.Fatalf("setting %s not set in the test config", s.Key)
			}
			if formatValue(s.Value) == "" {
				t.Errorf("setting %s formats as empty", s.Key)
			}
		}
	}
}

func TestExplainNoTrailingWhitespace(t *testing.T) {
	for _, tree := range []string{"valid/kitchen-sink", "valid/explain", "spec-examples/docs-blueprints"} {
		r, err := validate.Run(filepath.Join(corpus, tree))
		if err != nil {
			t.Fatal(err)
		}
		var b bytes.Buffer
		if err := writeExplainText(&b, resolve.Resolve(r.Factory), nil, nil, nil); err != nil {
			t.Fatal(err)
		}
		for i, line := range strings.Split(b.String(), "\n") {
			if strings.HasSuffix(line, " ") {
				t.Errorf("%s line %d has trailing space: %q", tree, i+1, line)
			}
		}
	}
}
