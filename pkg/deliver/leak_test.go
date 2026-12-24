package deliver

import (
	"strings"
	"testing"
)

// A title is masked before it is clipped, so a secret cut by the clip is
// not left half visible (redaction audit regression).
func TestTitleMasksBeforeClipping(t *testing.T) {
	secret := "ghp_" + strings.Repeat("A", 200)
	req := Request{Result: Result{PR: &PRText{Title: "Fix " + secret}}, Mask: func(s string) string {
		return strings.ReplaceAll(s, secret, "[redacted:GH]")
	}}
	if got := Title(req); got != "Fix [redacted:GH]" {
		t.Errorf("title %q", got)
	}
	req.Result = Result{Summary: "Done " + secret}
	if got := Title(req); got != "Done [redacted:GH]" {
		t.Errorf("summary title %q", got)
	}
}
