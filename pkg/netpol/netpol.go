// Package netpol holds fctl's reading of a networkPolicy: how entries are
// written, how hosts match, and what a policy allows (docs/network.md). It
// has no dependencies, so the egress proxy, the sandbox backends, resolution
// and validation all share one definition.
//
// A policy is an allowlist: allowed = platform hosts ∪ allowedHosts, minus
// deniedHosts. Entries are literal hostnames or IP addresses, matched
// exactly and case-insensitively, without a trailing dot, on any port.
package netpol

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/netip"
	"slices"
	"strings"
)

// Rules name why a host was allowed or denied, as the proxy logs them.
const (
	RulePlatform   = "platform"     // a platform host of the effective harness
	RuleAllowed    = "allowedHosts" // listed in allowedHosts
	RuleDenied     = "deniedHosts"  // listed in deniedHosts
	RuleNotListed  = "not-listed"   // in neither list
	RulePrivate    = "private"      // resolved to a loopback, link-local or unspecified address
	RuleInvalid    = "invalid"      // the request named no usable host
	RuleUnresolved = "unresolved"   // an allowed host whose name did not resolve
)

// Normalize returns the canonical form of a policy entry or a requested host:
// lower case, without one trailing dot, IPv6 without brackets. It rejects
// wildcards, schemes, paths, ports, user info and anything that is neither a
// hostname nor an IP address.
func Normalize(h string) (string, error) {
	if h == "" {
		return "", errors.New("the host is empty")
	}
	if strings.TrimSpace(h) != h || strings.ContainsAny(h, " \t\r\n") {
		return "", errors.New("hosts cannot contain spaces")
	}
	s := strings.ToLower(h)
	switch {
	case strings.Contains(s, "://"):
		return "", errors.New("write the host without a scheme (registry.npmjs.org, not https://registry.npmjs.org)")
	case strings.Contains(s, "*"):
		return "", errors.New("wildcards are not supported: list each host")
	case strings.ContainsAny(s, "/?#"):
		return "", errors.New("write the host without a path")
	case strings.Contains(s, "@"):
		return "", errors.New("write the host without user information")
	}
	if strings.HasPrefix(s, "[") {
		inner, ok := strings.CutSuffix(s[1:], "]")
		if a, err := netip.ParseAddr(inner); ok && err == nil && a.Is6() && a.Zone() == "" {
			return a.String(), nil
		}
		return "", errors.New("write the host without a port (any port matches)")
	}
	if a, err := netip.ParseAddr(s); err == nil {
		if a.Zone() != "" {
			return "", errors.New("IPv6 zones are not supported")
		}
		return a.String(), nil
	}
	if strings.Contains(s, ":") {
		return "", errors.New("write the host without a port (any port matches)")
	}
	s = strings.TrimSuffix(s, ".")
	if s == "" || len(s) > 253 {
		return "", errors.New("not a hostname")
	}
	for label := range strings.SplitSeq(s, ".") {
		if label == "" || len(label) > 63 || label[0] == '-' || label[len(label)-1] == '-' {
			return "", errors.New("not a hostname")
		}
		for _, r := range label {
			if !hostRune(r) {
				return "", fmt.Errorf("not a hostname (%q is not allowed)", r)
			}
		}
	}
	return s, nil
}

func hostRune(r rune) bool {
	return r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == '-' || r == '_'
}

// IsIP reports whether a normalized host is an IP address.
func IsIP(h string) bool {
	_, err := netip.ParseAddr(h)
	return err == nil
}

// Policy is an effective egress policy with every entry normalized.
type Policy struct {
	Platform []string `json:"platform"`               // the effective harness's platform hosts
	Allowed  []string `json:"allowedHosts,omitempty"` // allowedHosts
	Denied   []string `json:"deniedHosts,omitempty"`  // deniedHosts
}

// New normalizes, deduplicates and sorts each list. It fails on the first
// entry that does not normalize.
func New(platform, allowed, denied []string) (Policy, error) {
	var p Policy
	var err error
	if p.Platform, err = normalizeAll(platform); err != nil {
		return Policy{}, err
	}
	if p.Allowed, err = normalizeAll(allowed); err != nil {
		return Policy{}, err
	}
	if p.Denied, err = normalizeAll(denied); err != nil {
		return Policy{}, err
	}
	return p, nil
}

func normalizeAll(in []string) ([]string, error) {
	out := make([]string, 0, len(in))
	for _, h := range in {
		n, err := Normalize(h)
		if err != nil {
			return nil, fmt.Errorf("%q: %w", h, err)
		}
		out = append(out, n)
	}
	slices.Sort(out)
	return slices.Compact(out), nil
}

// Decide reports whether host may be reached and which rule decided. host
// is normalized first; one that does not normalize is denied (RuleInvalid).
// deniedHosts wins over both other lists.
func (p Policy) Decide(host string) (bool, string) {
	h, err := Normalize(host)
	if err != nil {
		return false, RuleInvalid
	}
	switch {
	case slices.Contains(p.Denied, h):
		return false, RuleDenied
	case slices.Contains(p.Platform, h):
		return true, RulePlatform
	case slices.Contains(p.Allowed, h):
		return true, RuleAllowed
	}
	return false, RuleNotListed
}

// Effective returns every host the policy allows, sorted.
func (p Policy) Effective() []string {
	var out []string
	for _, h := range slices.Concat(p.Platform, p.Allowed) {
		if !slices.Contains(p.Denied, h) {
			out = append(out, h)
		}
	}
	slices.Sort(out)
	return slices.Compact(out)
}

// Hash is a short, stable name for the policy, used in network names: two
// policies that allow and deny the same hosts share it.
func (p Policy) Hash() string {
	sum := sha256.Sum256([]byte("allow:" + strings.Join(p.Effective(), ",") + "\ndeny:" + strings.Join(p.Denied, ",")))
	return hex.EncodeToString(sum[:])[:12]
}

// RefusedAddr reports whether the proxy always refuses addr, whatever the
// policy: loopback, link-local (which includes cloud metadata at
// 169.254.169.254), unspecified and multicast addresses. Other private
// ranges (RFC 1918, ULA, CGNAT) are allowed for listed hosts, so internal
// registries work.
func RefusedAddr(addr netip.Addr) bool {
	addr = addr.Unmap()
	return !addr.IsValid() || addr.IsLoopback() || addr.IsLinkLocalUnicast() || addr.IsLinkLocalMulticast() ||
		addr.IsInterfaceLocalMulticast() || addr.IsMulticast() || addr.IsUnspecified()
}
