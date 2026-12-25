package netpol

import (
	"net/netip"
	"slices"
	"strings"
	"testing"
)

func TestNormalize(t *testing.T) {
	ok := map[string]string{
		"registry.npmjs.org":    "registry.npmjs.org",
		"Registry.NPMJS.org.":   "registry.npmjs.org",
		"10.0.0.5":              "10.0.0.5",
		"2001:DB8::1":           "2001:db8::1",
		"[2001:db8::1]":         "2001:db8::1",
		"my_host.internal":      "my_host.internal",
		"localhost":             "localhost",
		"xn--bcher-kva.example": "xn--bcher-kva.example",
	}
	for in, want := range ok {
		got, err := Normalize(in)
		if err != nil || got != want {
			t.Errorf("Normalize(%q) = %q, %v; want %q", in, got, err, want)
		}
	}
	bad := map[string]string{
		"":                               "empty",
		"*.npmjs.org":                    "wildcard",
		"https://x.org":                  "scheme",
		"x.org:443":                      "port",
		"[2001:db8::1]:443":              "port",
		"x.org/path":                     "path",
		"user@x.org":                     "user",
		" x.org":                         "spaces",
		"a..b":                           "hostname",
		"-a.org":                         "hostname",
		"a.org-":                         "hostname",
		".":                              "hostname",
		"exa mple.org":                   "spaces",
		"bücher.example":                 "hostname",
		"fe80::1%eth0":                   "zone",
		strings.Repeat("a", 64) + ".org": "hostname",
	}
	for in, want := range bad {
		_, err := Normalize(in)
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("Normalize(%q) error = %v; want one mentioning %q", in, err, want)
		}
	}
}

func TestDecide(t *testing.T) {
	p, err := New([]string{"api.anthropic.com"}, []string{"registry.npmjs.org", "Example.com", "10.1.2.3"}, []string{"example.com"})
	if err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		host string
		ok   bool
		rule string
	}{
		{"api.anthropic.com", true, RulePlatform},
		{"API.anthropic.com.", true, RulePlatform},
		{"registry.npmjs.org", true, RuleAllowed},
		{"example.com", false, RuleDenied},
		{"10.1.2.3", true, RuleAllowed},
		{"pypi.org", false, RuleNotListed},
		{"sub.registry.npmjs.org", false, RuleNotListed},
		{"x.org:443", false, RuleInvalid},
	}
	for _, c := range cases {
		ok, rule := p.Decide(c.host)
		if ok != c.ok || rule != c.rule {
			t.Errorf("Decide(%q) = %v, %s; want %v, %s", c.host, ok, rule, c.ok, c.rule)
		}
	}
	if got := p.Effective(); !slices.Equal(got, []string{"10.1.2.3", "api.anthropic.com", "registry.npmjs.org"}) {
		t.Errorf("Effective() = %v", got)
	}
}

func TestDenyAll(t *testing.T) {
	p, _ := New([]string{"api.anthropic.com"}, nil, nil)
	if ok, _ := p.Decide("registry.npmjs.org"); ok {
		t.Error("{} allowed a non-platform host")
	}
	if ok, _ := p.Decide("api.anthropic.com"); !ok {
		t.Error("{} denied the platform host")
	}
}

func TestHash(t *testing.T) {
	a, _ := New([]string{"api.anthropic.com"}, []string{"b.org", "a.org"}, nil)
	b, _ := New([]string{"api.anthropic.com"}, []string{"A.org", "b.org."}, nil)
	c, _ := New([]string{"api.anthropic.com"}, []string{"a.org"}, nil)
	if a.Hash() != b.Hash() {
		t.Error("equal policies hash differently")
	}
	if a.Hash() == c.Hash() {
		t.Error("different policies hash the same")
	}
	if len(a.Hash()) != 12 {
		t.Errorf("hash %q is not 12 characters", a.Hash())
	}
}

func TestRefusedAddr(t *testing.T) {
	for s, want := range map[string]bool{
		"127.0.0.1": true, "::1": true, "169.254.169.254": true, "fe80::1": true, "0.0.0.0": true,
		"::ffff:127.0.0.1": true, "224.0.0.1": true,
		"10.0.0.1": false, "192.168.1.1": false, "100.64.0.1": false, "fd00::1": false, "93.184.216.34": false,
	} {
		if got := RefusedAddr(netip.MustParseAddr(s)); got != want {
			t.Errorf("RefusedAddr(%s) = %v; want %v", s, got, want)
		}
	}
}
