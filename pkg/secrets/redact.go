package secrets

import (
	"bytes"
	"cmp"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/url"
	"slices"
	"strings"
	"sync"
	"unicode/utf16"
	"unicode/utf8"
)

// MinMaskLen is the shortest value the masker hides. Masking shorter values
// would garble ordinary output, and they carry little entropy anyway.
const MinMaskLen = 4

// minCoreLen is the shortest base64 fragment masked for a value embedded in a
// longer encoded string.
const minCoreLen = 8

type pattern struct {
	needle []byte
	repl   []byte
}

// Masker knows the forms of every secret value to hide. It is safe for
// concurrent use.
type Masker struct {
	pats  []pattern // longest needle first
	first [256]bool // first bytes of every needle
	max   int       // longest needle
}

// NewMasker returns a masker for the given secrets. Each value is masked as
// "[redacted:<name>]" in these forms: the value itself; its standard and URL
// base64 encodings, padded and raw; the base64 fragments that appear when the
// value is encoded as part of a longer string (such as an HTTP Basic header);
// its URL query and path escapings; and its escaped forms inside a JSON
// string (as a transcript or a tool's JSON output holds it). Values shorter than MinMaskLen are
// not masked.
func NewMasker(ss []Secret) *Masker {
	m := &Masker{}
	seen := map[string]bool{}
	add := func(needle, name string) {
		if len(needle) < MinMaskLen || seen[needle] {
			return
		}
		seen[needle] = true
		m.pats = append(m.pats, pattern{needle: []byte(needle), repl: []byte("[redacted:" + name + "]")})
	}
	for _, s := range ss {
		v := s.Value
		if len(v) < MinMaskLen {
			continue
		}
		add(v, s.Name)
		for _, enc := range []*base64.Encoding{base64.StdEncoding, base64.URLEncoding, base64.RawStdEncoding, base64.RawURLEncoding} {
			add(enc.EncodeToString([]byte(v)), s.Name)
		}
		for _, core := range base64Cores(v) {
			add(core, s.Name)
		}
		add(url.QueryEscape(v), s.Name)
		add(url.PathEscape(v), s.Name)
		for _, j := range jsonForms(v) {
			add(j, s.Name)
		}
	}
	slices.SortStableFunc(m.pats, func(a, b pattern) int { return cmp.Compare(len(b.needle), len(a.needle)) })
	for _, p := range m.pats {
		m.first[p.needle[0]] = true
		m.max = max(m.max, len(p.needle))
	}
	return m
}

// jsonForms returns v as it appears inside a JSON string when the encoder
// escapes it: Go's (with and without HTML escaping) and an ASCII-only
// encoder's, such as Python's json.dumps.
func jsonForms(v string) []string {
	var out []string
	for _, html := range []bool{true, false} {
		var b bytes.Buffer
		enc := json.NewEncoder(&b)
		enc.SetEscapeHTML(html)
		_ = enc.Encode(v)
		js := strings.TrimSpace(b.String())
		out = append(out, js[1:len(js)-1])
	}
	var a strings.Builder
	for _, r := range out[1] {
		if r < utf8.RuneSelf {
			a.WriteRune(r)
			continue
		}
		for _, u := range utf16.Encode([]rune{r}) {
			fmt.Fprintf(&a, `\u%04x`, u)
		}
	}
	return append(out, a.String())
}

// base64Cores returns, for each of the three byte alignments, the part of the
// base64 encoding that depends only on v when v sits inside a longer string.
func base64Cores(v string) []string {
	var out []string
	for k := range 3 {
		buf := append(make([]byte, k), v...)
		for _, enc := range []*base64.Encoding{base64.StdEncoding, base64.URLEncoding} {
			s := enc.EncodeToString(buf)
			start := 0
			if k > 0 {
				start = 4 // the first group mixes prefix bytes with v
			}
			end := 4 * (len(buf) / 3) // the last partial group mixes v with what follows
			if end-start >= minCoreLen {
				out = append(out, s[start:end])
			}
		}
	}
	return out
}

// Empty reports whether the masker hides nothing.
func (m *Masker) Empty() bool { return m == nil || len(m.pats) == 0 }

// String returns s with every secret form replaced.
func (m *Masker) String(s string) string {
	if m.Empty() {
		return s
	}
	return string(m.Bytes([]byte(s)))
}

// Bytes returns b with every secret form replaced. It returns b itself when
// nothing matched.
func (m *Masker) Bytes(b []byte) []byte {
	if m.Empty() {
		return b
	}
	out, n := m.scan(b, true)
	if n == len(b) && out == nil {
		return b
	}
	return out
}

// scan masks b. With final false it stops at the first position where a
// needle could still begin and extend past the end of b, and returns how many
// bytes of b it consumed; the rest must be held back until more data arrives.
// out is nil when nothing was replaced and everything was consumed.
func (m *Masker) scan(b []byte, final bool) (out []byte, consumed int) {
	var w bytes.Buffer
	replaced := false
	last := 0 // start of the not-yet-copied run
	i := 0
outer:
	for i < len(b) {
		if !m.first[b[i]] {
			i++
			continue
		}
		rest := b[i:]
		for _, p := range m.pats {
			if bytes.HasPrefix(rest, p.needle) {
				w.Write(b[last:i])
				w.Write(p.repl)
				replaced = true
				i += len(p.needle)
				last = i
				continue outer
			}
		}
		if !final && len(rest) < m.max {
			for _, p := range m.pats {
				if len(rest) < len(p.needle) && bytes.HasPrefix(p.needle, rest) {
					break outer // a needle may complete in the next write
				}
			}
		}
		i++
	}
	if !replaced && i == len(b) {
		return nil, len(b)
	}
	w.Write(b[last:i])
	return w.Bytes(), i
}

// Writer returns a Redactor that masks everything written through it before
// passing it to w.
func (m *Masker) Writer(w io.Writer) *Redactor { return &Redactor{m: m, w: w} }

// Redactor is an io.WriteCloser that masks secrets on their way to another
// writer. A value split across two writes is still masked: the redactor holds
// back a possible partial match (at most the longest form's length minus one
// byte) until the next write or Close. Close flushes what is held and does
// not close the underlying writer. It is safe for concurrent use.
type Redactor struct {
	m   *Masker
	w   io.Writer
	mu  sync.Mutex
	buf []byte
}

// Write masks p and writes what is safe to write. It reports len(p) on
// success, even though some bytes may still be held back.
func (r *Redactor) Write(p []byte) (int, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.m.Empty() {
		return r.w.Write(p)
	}
	r.buf = append(r.buf, p...)
	out, n := r.m.scan(r.buf, false)
	if out == nil {
		out = r.buf[:n]
	}
	if len(out) > 0 {
		if _, err := r.w.Write(out); err != nil {
			return 0, err
		}
	}
	r.buf = append(r.buf[:0], r.buf[n:]...)
	return len(p), nil
}

// Flush writes what is held back, masking complete matches.
func (r *Redactor) Flush() error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.buf) == 0 {
		return nil
	}
	out := r.m.Bytes(r.buf)
	r.buf = r.buf[:0]
	_, err := r.w.Write(out)
	return err
}

// Close flushes. It does not close the underlying writer.
func (r *Redactor) Close() error { return r.Flush() }

// Find returns the names of the secrets whose forms appear in b, each
// once, in the order of the masker's patterns. The delivery check uses it
// on the lines a push would add.
func (m *Masker) Find(b []byte) []string {
	if m.Empty() {
		return nil
	}
	var out []string
	for _, p := range m.pats {
		name := strings.TrimSuffix(strings.TrimPrefix(string(p.repl), "[redacted:"), "]")
		if !slices.Contains(out, name) && bytes.Contains(b, p.needle) {
			out = append(out, name)
		}
	}
	return out
}
