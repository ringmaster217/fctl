package secrets

import (
	"bytes"
	"testing"

	"github.com/ringmaster217/fctl/internal/leaktest"
)

// TestMaskerCanaries: every canary, in every encoding the audit checks,
// is masked by String and by a Redactor that receives it in two writes.
func TestMaskerCanaries(t *testing.T) {
	cs := leaktest.Canaries()
	var ss []Secret
	for _, c := range cs {
		ss = append(ss, Secret{Name: c.Name, Value: c.Value})
	}
	m := NewMasker(ss)
	for _, c := range cs {
		for enc, v := range leaktest.Encodings(c.Value) {
			in := "before " + v + " after"
			leaktest.Scan(t, c.Kind+" "+enc+" via String", []byte(m.String(in)), cs)
			var b bytes.Buffer
			r := m.Writer(&b)
			a, z := leaktest.Split(in)
			_, _ = r.Write([]byte(a))
			_, _ = r.Write([]byte(z))
			_ = r.Close()
			leaktest.Scan(t, c.Kind+" "+enc+" via two writes", b.Bytes(), cs)
		}
	}
}

// A registry credential is masked whole and by its token alone, which a
// registry error can quote (redaction audit regression).
func TestWithParts(t *testing.T) {
	m := NewMasker(WithParts(Secret{Name: "REG", Value: "ci-bot:tok-12345678"}))
	if got := m.String("auth ci-bot:tok-12345678, then password tok-12345678"); got != "auth [redacted:REG], then password [redacted:REG]" {
		t.Errorf("%q", got)
	}
	if got := WithParts(Secret{Name: "X", Value: "no-colon-here"}); len(got) != 1 {
		t.Errorf("%+v", got)
	}
}
