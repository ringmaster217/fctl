package corpus

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ringmaster217/fctl/pkg/diag"
)

func writeExtra(t *testing.T, text string) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, ExtraCodesFile), []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
	return dir
}

func TestExtraCodes(t *testing.T) {
	got, err := ExtraCodes(t.TempDir())
	if got != nil || err != nil {
		t.Errorf("missing file: %v, %v", got, err)
	}
	got, err = ExtraCodes(writeExtra(t, "# why\n\n  policy.webhook-will-not-fire  \npolicy.hooks-unsupported\n"))
	if err != nil || len(got) != 2 || got[0] != diag.PolicyWebhookWillNotFire || got[1] != diag.PolicyHooksUnsupported {
		t.Errorf("got %v, %v", got, err)
	}
	for name, text := range map[string]string{
		"unregistered": "policy.nope\n",
		"duplicate":    "policy.hooks-unsupported\npolicy.hooks-unsupported\n",
		"malformed":    "policy.hooks-unsupported extra\n",
	} {
		if _, err := ExtraCodes(writeExtra(t, text)); err == nil {
			t.Errorf("%s: no error", name)
		}
	}
}

func TestCheck(t *testing.T) {
	a, b := diag.PolicyHooksUnsupported, diag.PolicyWebhookWillNotFire
	for _, tt := range []struct {
		name    string
		target  diag.Code
		extras  []diag.Code
		got     []diag.Code
		problem string // substring of the only expected problem; "" for none
	}{
		{"exact", a, []diag.Code{b}, []diag.Code{a, b, a}, ""},
		{"target missing", a, nil, nil, "did not fire"},
		{"extra missing", a, []diag.Code{b}, []diag.Code{a}, "did not fire"},
		{"unexpected", a, nil, []diag.Code{a, b}, "unexpected code"},
		{"target as extra", a, []diag.Code{a}, []diag.Code{a}, "is listed in"},
		{"valid clean", "", nil, nil, ""},
		{"valid with extras", "", []diag.Code{b}, []diag.Code{b}, ""},
		{"valid unexpected", "", nil, []diag.Code{b}, "unexpected code"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			got := Check(tt.target, tt.extras, tt.got)
			if tt.problem == "" {
				if got != nil {
					t.Errorf("problems: %q", got)
				}
				return
			}
			if len(got) != 1 || !strings.Contains(got[0], tt.problem) {
				t.Errorf("problems %q, want one containing %q", got, tt.problem)
			}
		})
	}
}

func TestCorpusExtraCodesFiles(t *testing.T) {
	const root = "../../testdata/factories"
	for _, group := range []string{"valid", "spec-examples", "invalid"} {
		ents, err := os.ReadDir(filepath.Join(root, group))
		if err != nil {
			if os.IsNotExist(err) {
				continue
			}
			t.Fatal(err)
		}
		for _, e := range ents {
			if !e.IsDir() {
				continue
			}
			dir := filepath.Join(root, group, e.Name())
			t.Run(group+"/"+e.Name(), func(t *testing.T) {
				codes, err := ExtraCodes(dir)
				if err != nil {
					t.Fatal(err)
				}
				if group != "invalid" {
					for _, c := range codes {
						if info, _ := diag.Lookup(c); info.Severity != diag.Warning {
							t.Errorf("%s: %s is not a warning", group, c)
						}
					}
					return
				}
				for _, p := range []string{"tree.", "parse.", "schema."} {
					if strings.HasPrefix(e.Name(), p) && codes != nil {
						t.Errorf("%s trees may not have %s", p+"*", ExtraCodesFile)
					}
				}
			})
		}
	}
}
