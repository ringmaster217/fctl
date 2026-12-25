package secrets

import (
	"bytes"
	"encoding/base64"
	"errors"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ringmaster217/fctl/internal/fsperm"
)

func envOf(m map[string]string) EnvProvider {
	return EnvProvider{
		LookupEnv: func(k string) (string, bool) { v, ok := m[k]; return v, ok },
		Environ: func() []string {
			var out []string
			for k, v := range m {
				out = append(out, k+"="+v)
			}
			return out
		},
	}
}

func TestEnvName(t *testing.T) {
	for in, want := range map[string]string{
		"API_KEY":                "FCTL_SECRET_API_KEY",
		"github_pat":             "FCTL_SECRET_GITHUB_PAT",
		"fctl.claude-code-token": "FCTL_SECRET_FCTL_CLAUDE_CODE_TOKEN",
	} {
		if got := EnvName(in); got != want {
			t.Errorf("EnvName(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestChainOrderEnvWins(t *testing.T) {
	dir := t.TempDir()
	fp := FileProvider{Path: filepath.Join(dir, "secrets.yaml")}
	if err := fp.Set("API_KEY", "from-file"); err != nil {
		t.Fatal(err)
	}
	if err := fp.Set("ONLY_FILE", "file-only"); err != nil {
		t.Fatal(err)
	}
	env := envOf(map[string]string{"FCTL_SECRET_API_KEY": "from-env", "API_KEY": "host-env-ignored"})
	c := Chain{env, fp}
	s, ok, err := c.Get("API_KEY")
	if err != nil || !ok || s.Value != "from-env" || s.Source != "env FCTL_SECRET_API_KEY" {
		t.Errorf("Get(API_KEY) = %+v %v %v", s, ok, err)
	}
	s, ok, _ = c.Get("ONLY_FILE")
	if !ok || s.Value != "file-only" || !strings.HasPrefix(s.Source, "file ") || s.StoredAt.IsZero() {
		t.Errorf("Get(ONLY_FILE) = %+v %v", s, ok)
	}
	if _, ok, _ := c.Get("NOPE"); ok {
		t.Error("found a missing secret")
	}
	list, err := c.List()
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, s := range list {
		names = append(names, s.Name+"@"+strings.Fields(s.Source)[0])
	}
	if got := strings.Join(names, ","); got != "API_KEY@env,ONLY_FILE@file" {
		t.Errorf("List = %s", got)
	}
	if _, err := Require(c, []string{"API_KEY", "X", "Y"}); !errors.Is(err, ErrMissing) || !strings.Contains(err.Error(), "X, Y") {
		t.Errorf("Require: %v", err)
	}
	if got, err := Require(c, []string{"ONLY_FILE"}); err != nil || got[0].Value != "file-only" {
		t.Errorf("Require: %v %v", got, err)
	}
}

func TestEmptyEnvValueIsUnset(t *testing.T) {
	if _, ok, _ := envOf(map[string]string{"FCTL_SECRET_A": ""}).Get("A"); ok {
		t.Error("empty variable counted as set")
	}
}

func TestFileProviderModeRefusal(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "secrets.yaml")
	fp := FileProvider{Path: p, Now: func() time.Time { return time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC) }}
	if err := fp.Set("A", "value-a"); err != nil {
		t.Fatal(err)
	}
	fi, _ := os.Stat(p)
	if fi.Mode().Perm() != 0o600 {
		t.Errorf("mode %o", fi.Mode().Perm())
	}
	s, _, _ := fp.Get("A")
	if !s.StoredAt.Equal(time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)) {
		t.Errorf("StoredAt %v", s.StoredAt)
	}
	// A looser mode is repaired, with a warning, before the file is read.
	var warned []string
	oldWarn := fsperm.Warn
	fsperm.Warn = func(m string) { warned = append(warned, m) }
	defer func() { fsperm.Warn = oldWarn }()
	for _, mode := range []os.FileMode{0o640, 0o604, 0o660} {
		warned = nil
		if err := os.Chmod(p, mode); err != nil {
			t.Fatal(err)
		}
		if s, _, err := fp.Get("A"); err != nil || s.Value != "value-a" {
			t.Errorf("mode %o: %+v %v", mode, s, err)
		}
		if fi, _ := os.Stat(p); fi.Mode().Perm() != 0o600 || len(warned) != 1 || !strings.Contains(warned[0], "changed it to 0600") {
			t.Errorf("mode %o: now %o, warnings %q", mode, fi.Mode().Perm(), warned)
		}
	}
	_ = os.Chmod(p, 0o600)
	if ok, err := fp.Remove("A"); !ok || err != nil {
		t.Errorf("Remove = %v %v", ok, err)
	}
	if ok, _ := fp.Remove("A"); ok {
		t.Error("removed twice")
	}
	if _, ok, err := (FileProvider{Path: filepath.Join(dir, "none.yaml")}).Get("A"); ok || err != nil {
		t.Errorf("missing file: %v %v", ok, err)
	}
	if err := fp.Set("E", ""); err == nil {
		t.Error("stored an empty value")
	}
}

func TestValidEnvName(t *testing.T) {
	for _, ok := range []string{"A", "_x", "API_KEY_2"} {
		if !ValidEnvName(ok) {
			t.Errorf("%q rejected", ok)
		}
	}
	for _, bad := range []string{"", "2A", "github-token", "fctl.github-token", "a b"} {
		if ValidEnvName(bad) {
			t.Errorf("%q accepted", bad)
		}
	}
	if !IsInternal(GitHubToken) || !IsInternal(ClaudeCodeToken) || IsInternal("GITHUB_TOKEN") {
		t.Error("IsInternal")
	}
}

const tok = "sk-ant-oat01-SECRETVALUE+/=abc123"

func masker() *Masker {
	return NewMasker([]Secret{{Name: "claude", Value: tok}, {Name: "gh", Value: "ghp_abcdefghijklmnop"}, {Name: "short", Value: "abc"}})
}

func TestMaskerForms(t *testing.T) {
	m := masker()
	forms := map[string]string{
		"plain":       tok,
		"std64":       base64.StdEncoding.EncodeToString([]byte(tok)),
		"url64":       base64.URLEncoding.EncodeToString([]byte(tok)),
		"raw64":       base64.RawStdEncoding.EncodeToString([]byte(tok)),
		"query":       url.QueryEscape(tok),
		"path":        url.PathEscape(tok),
		"basicHeader": base64.StdEncoding.EncodeToString([]byte("x-access-token:ghp_abcdefghijklmnop")),
		"embedded1":   base64.StdEncoding.EncodeToString([]byte("a" + tok + "zz")),
		"embedded2":   base64.URLEncoding.EncodeToString([]byte("ab:" + tok + "q")),
	}
	for name, form := range forms {
		got := m.String("before " + form + " after")
		if !strings.Contains(got, "[redacted:") {
			t.Errorf("%s: not masked: %s", name, got)
		}
		for _, leak := range []string{"SECRETVALUE", "abcdefghijklmnop", form} {
			if strings.Contains(got, leak) {
				t.Errorf("%s: %q still visible in %s", name, leak, got)
			}
		}
	}
	if got := m.String("abc is short"); got != "abc is short" {
		t.Errorf("short value masked: %s", got)
	}
	if got := m.String("nothing here"); got != "nothing here" {
		t.Error(got)
	}
	if got := m.String("x" + tok + "y"); got != "x[redacted:claude]y" {
		t.Errorf("got %q", got)
	}
	var nilM *Masker
	if nilM.String("a") != "a" || !nilM.Empty() {
		t.Error("nil masker")
	}
}

func TestRedactorSplitWrites(t *testing.T) {
	m := masker()
	in := "line one " + tok + " middle ghp_abcdefghijklmnop end " + tok
	// Every split point, including inside each secret.
	for cut := range len(in) + 1 {
		var out bytes.Buffer
		r := m.Writer(&out)
		if _, err := r.Write([]byte(in[:cut])); err != nil {
			t.Fatal(err)
		}
		if _, err := r.Write([]byte(in[cut:])); err != nil {
			t.Fatal(err)
		}
		if err := r.Close(); err != nil {
			t.Fatal(err)
		}
		want := "line one [redacted:claude] middle [redacted:gh] end [redacted:claude]"
		if out.String() != want {
			t.Fatalf("cut %d: got %q", cut, out.String())
		}
	}
	// One byte at a time.
	var out bytes.Buffer
	r := m.Writer(&out)
	for i := range len(in) {
		_, _ = r.Write([]byte{in[i]})
	}
	_ = r.Close()
	if strings.Contains(out.String(), "SECRET") {
		t.Errorf("byte-at-a-time leak: %q", out.String())
	}
}

func TestRedactorHoldsBackOnlyPossibleMatches(t *testing.T) {
	m := masker()
	var out bytes.Buffer
	r := m.Writer(&out)
	_, _ = r.Write([]byte("hello world\n"))
	if out.String() != "hello world\n" {
		t.Errorf("held back plain text: %q", out.String())
	}
	_, _ = r.Write([]byte("tail sk-ant"))
	if strings.Contains(out.String(), "sk-ant") {
		t.Error("emitted a possible secret prefix early")
	}
	_ = r.Close()
	if !strings.HasSuffix(out.String(), "tail sk-ant") {
		t.Errorf("Close did not flush: %q", out.String())
	}
}

func TestRedactorEmptyMasker(t *testing.T) {
	var out bytes.Buffer
	r := NewMasker(nil).Writer(&out)
	_, _ = r.Write([]byte("abc"))
	if out.String() != "abc" {
		t.Error("empty masker held data")
	}
}
