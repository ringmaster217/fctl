// Package leaktest holds the redaction audit's canaries and scanners
// (docs/security.md): one canary per kind of secret fctl handles, the
// encodings each must survive, the channels a secret can travel through, and
// helpers that fail a test when a canary, in any form, turns up where it
// should not.
package leaktest

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"unicode/utf16"
	"unicode/utf8"
)

// Canary is a secret value planted in a test run.
type Canary struct {
	Kind  string // what kind of secret it stands for
	Name  string // the secret's name in the secrets chain
	Value string
}

// The kinds of secret fctl handles.
const (
	KindClaudeToken = "claude-code-token"
	KindGitHubToken = "github-token"
	KindWorker      = "worker-secret"
	KindScorer      = "scorer-secret"
	KindMCPEnv      = "mcp-env"
	KindMCPHeader   = "mcp-header"
	KindRegistry    = "registry-credential"
	KindScript      = "script-secret"
)

// Canaries returns one canary per kind. Each value is distinct, long enough
// to mask, and some carry characters that JSON and URLs escape, so a test
// catches a channel that writes an escaped form the masker does not know.
func Canaries() []Canary {
	return []Canary{
		{KindClaudeToken, "fctl.claude-code-token", "sk-ant-oat01-LEAKc4n4ryCl4ude0000000000000000000000000000000000000000000000000000000000000000000000-AAAAAA"},
		{KindGitHubToken, "fctl.github-token", "ghp_LEAKc4n4ryG1tHub000000000000000000"},
		{KindWorker, "WORKER_API_KEY", `wk-LEAKc4n4ryW"0rker"\<&>`},
		{KindScorer, "SCORER_API_KEY", "sc-LEAKc4n4ry/sc0rer+key=="},
		{KindMCPEnv, "MCP_ENV_TOKEN", "mcp-env-LEAKc4n4ry m1d space"},
		{KindMCPHeader, "MCP_HEADER_TOKEN", "mcp-hdr-LEAKc4n4ry%h3ader?x=1&y=2"},
		{KindRegistry, "REGISTRY_PASSWORD", "reg-LEAKc4n4ry-r3gistry-pass\u00e9"},
		{KindScript, "SCRIPT_TOKEN", "scr-LEAKc4n4ry-scr1pt\ttab"},
	}
}

// Kinds lists every kind Canaries covers.
func Kinds() []string {
	var out []string
	for _, c := range Canaries() {
		out = append(out, c.Kind)
	}
	return out
}

// Encodings returns the forms a canary must not appear in, by name: raw,
// standard and URL base64 (padded and raw), URL query and path escaping,
// and inside JSON strings, with and without HTML escaping and ASCII-only.
func Encodings(v string) map[string]string {
	out := map[string]string{"raw": v}
	for name, enc := range map[string]*base64.Encoding{"base64": base64.StdEncoding, "base64url": base64.URLEncoding,
		"base64raw": base64.RawStdEncoding, "base64urlraw": base64.RawURLEncoding} {
		out[name] = enc.EncodeToString([]byte(v))
	}
	out["query"] = url.QueryEscape(v)
	out["path"] = url.PathEscape(v)
	out["json"] = jsonInner(v, true)
	out["jsonnohtml"] = jsonInner(v, false)
	var a strings.Builder
	for _, r := range out["jsonnohtml"] {
		if r < utf8.RuneSelf {
			a.WriteRune(r)
			continue
		}
		for _, u := range utf16.Encode([]rune{r}) {
			fmt.Fprintf(&a, `\u%04x`, u)
		}
	}
	out["jsonascii"] = a.String()
	return out
}

func jsonInner(v string, html bool) string {
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(html)
	_ = enc.Encode(v)
	s := strings.TrimSpace(b.String())
	return s[1 : len(s)-1]
}

// Split returns v cut in two near its middle, to send across two writes.
func Split(v string) (string, string) {
	return v[:len(v)/2], v[len(v)/2:]
}

// Find returns the first canary form found in data, as "kind (encoding)",
// or "".
func Find(data []byte, cs []Canary) string {
	f, _ := find(data, cs)
	return f
}

// find is Find that also returns where in data the form starts.
func find(data []byte, cs []Canary) (string, int) {
	for _, c := range cs {
		encs := Encodings(c.Value)
		names := make([]string, 0, len(encs))
		for n := range encs {
			names = append(names, n)
		}
		slices.Sort(names)
		for _, n := range names {
			if i := bytes.Index(data, []byte(encs[n])); i >= 0 {
				return c.Kind + " (" + n + ")", i
			}
		}
		// A distinctive piece of the value: catches a value cut short, or
		// escaped in a way no encoding above covers.
		if i := bytes.Index(data, []byte(marker(c.Value))); i >= 0 {
			return c.Kind + " (fragment)", i
		}
	}
	return "", -1
}

// marker is the part of a canary that is unique to it: "LEAKc4n4ry" plus
// the next six bytes.
func marker(v string) string {
	i := strings.Index(v, "LEAKc4n4ry")
	if i < 0 {
		return v
	}
	end := min(len(v), i+len("LEAKc4n4ry")+6)
	return v[i:end]
}

// Scan fails t when data holds any form of any canary; where names it.
func Scan(t testing.TB, where string, data []byte, cs []Canary) {
	t.Helper()
	if f, i := find(data, cs); f != "" {
		from, to := max(0, i-60), min(len(data), i+40)
		t.Errorf("leak: %s holds the %s canary: …%q…", where, f, data[from:to])
	}
}

// ScanDir scans every file under dir, the state directory or a factory.
func ScanDir(t testing.TB, dir string, cs []Canary) {
	t.Helper()
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		b, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(dir, p)
		Scan(t, rel, b, cs)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

// The channels a secret can travel through, as docs/security.md lists them.
const (
	ChanAgentMessage  = "agent messages"
	ChanToolInput     = "tool input"
	ChanToolOutput    = "tool output"
	ChanTranscript    = "harness transcript"
	ChanResultJSON    = "result.json"
	ChanPR            = "PR title and body"
	ChanSetupOutput   = "setup output"
	ChanScriptOutput  = "script output"
	ChanGatePrompt    = "gate prompts"
	ChanGateAnswer    = "gate answers"
	ChanRouterReason  = "router reasons"
	ChanJudgeReason   = "judge reasons"
	ChanPhaseError    = "phase errors"
	ChanTask          = "task text"
	ChanPrompt        = "stage prompts"
	ChanBenchAdd      = "bench add task files"
	ChanBenchReport   = "bench reports"
	ChanProxyLog      = "egress proxy log"
	ChanLiveOutput    = "fctl stdout and stderr"
	ChanJSONOutput    = "--output json"
	ChanStateDir      = "state directory"
	ChanJudgeArtifact = "judge transcripts"
	ChanIssueComment  = "issue comments"
)

// Channels is the inventory: every channel docs/security.md lists.
var Channels = []string{
	ChanAgentMessage, ChanToolInput, ChanToolOutput, ChanTranscript, ChanResultJSON, ChanPR,
	ChanSetupOutput, ChanScriptOutput, ChanGatePrompt, ChanGateAnswer, ChanRouterReason, ChanJudgeReason,
	ChanPhaseError, ChanTask, ChanPrompt, ChanBenchAdd, ChanBenchReport, ChanProxyLog,
	ChanLiveOutput, ChanJSONOutput, ChanStateDir, ChanJudgeArtifact, ChanIssueComment,
}

// Coverage records which channels a test pushed canaries through.
type Coverage struct {
	mu  sync.Mutex
	got map[string]bool
}

// Cover marks channels as exercised.
func (c *Coverage) Cover(chans ...string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.got == nil {
		c.got = map[string]bool{}
	}
	for _, ch := range chans {
		c.got[ch] = true
	}
}

// Check fails t for every channel in the inventory no case covered, and for
// every covered name the inventory lacks.
func (c *Coverage) Check(t testing.TB) {
	t.Helper()
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, ch := range Channels {
		if !c.got[ch] {
			t.Errorf("leak test: no case pushes canaries through the %q channel", ch)
		}
	}
	for ch := range c.got {
		if !slices.Contains(Channels, ch) {
			t.Errorf("leak test: channel %q is not in the inventory", ch)
		}
	}
}
