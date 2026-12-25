package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	fixtures "github.com/ringmaster217/fctl/internal/corpus"
	"github.com/ringmaster217/fctl/pkg/diag"
)

const corpus = "../../testdata/factories"

func runValidate(t *testing.T, args ...string) (code int, stdout, stderr string) {
	t.Helper()
	var out, errb bytes.Buffer
	code = run(args, strings.NewReader(""), &out, &errb)
	return code, out.String(), errb.String()
}

func TestValidateValidCorpus(t *testing.T) {
	for _, group := range []string{"valid", "spec-examples"} {
		dirs, err := os.ReadDir(filepath.Join(corpus, group))
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			t.Fatal(err)
		}
		for _, d := range dirs {
			if !d.IsDir() {
				continue
			}
			t.Run(group+"/"+d.Name(), func(t *testing.T) {
				dir := filepath.Join(corpus, group, d.Name())
				code, stdout, stderr := runValidate(t, "--output", "json", "validate", "--factory", dir)
				if code != 0 {
					t.Fatalf("code=%d stdout=%q stderr=%q", code, stdout, stderr)
				}
				var got struct {
					Summary struct {
						Valid  bool `json:"valid"`
						Errors int  `json:"errors"`
					} `json:"summary"`
					Diagnostics []struct {
						Code     string `json:"code"`
						Severity string `json:"severity"`
					} `json:"diagnostics"`
				}
				if err := json.Unmarshal([]byte(stdout), &got); err != nil {
					t.Fatalf("stdout is not JSON: %v\n%s", err, stdout)
				}
				if !got.Summary.Valid || got.Summary.Errors != 0 {
					t.Errorf("summary = %+v", got.Summary)
				}
				var codes []diag.Code
				for _, d := range got.Diagnostics {
					if d.Severity != "warning" {
						t.Errorf("%s has severity %q", d.Code, d.Severity)
					}
					codes = append(codes, diag.Code(d.Code))
				}
				extras, err := fixtures.ExtraCodes(dir)
				if err != nil {
					t.Fatal(err)
				}
				for _, p := range fixtures.Check("", extras, codes) {
					t.Error(p)
				}
			})
		}
	}
}

func TestValidatePolicyError(t *testing.T) {
	code, stdout, stderr := runValidate(t, "validate", "--factory", filepath.Join(corpus, "invalid", "policy.hooks-unsupported"))
	if code != 1 || !strings.Contains(stdout, "error[policy.hooks-unsupported]") || !strings.Contains(stdout, "docs/v1-support.md#hooks") {
		t.Fatalf("code=%d stdout=%q stderr=%q", code, stdout, stderr)
	}
}

func TestValidatePolicyWarning(t *testing.T) {
	code, stdout, stderr := runValidate(t, "validate", "--factory", filepath.Join(corpus, "invalid", "policy.automation-will-not-fire"))
	if code != 0 || !strings.Contains(stdout, "warning[policy.automation-will-not-fire]") {
		t.Fatalf("code=%d stdout=%q stderr=%q", code, stdout, stderr)
	}
}

func TestValidateXFctlError(t *testing.T) {
	code, stdout, stderr := runValidate(t, "validate", "--factory", filepath.Join(corpus, "invalid", "xfctl.delivery-update-pr"))
	if code != 1 || !strings.Contains(stdout, "error[xfctl.delivery-update-pr]") {
		t.Fatalf("code=%d stdout=%q stderr=%q", code, stdout, stderr)
	}
}

func TestValidateXFctlValid(t *testing.T) {
	code, stdout, stderr := runValidate(t, "validate", "--factory", filepath.Join(corpus, "valid", "x-fctl"))
	if code != 0 || strings.Contains(stdout, "xfctl.") {
		t.Fatalf("code=%d stdout=%q stderr=%q", code, stdout, stderr)
	}
}

func TestValidateInvariant(t *testing.T) {
	code, stdout, stderr := runValidate(t, "validate", "--factory", filepath.Join(corpus, "invalid", "runner.not-found"))
	if code != 1 || !strings.Contains(stdout, "error[runner.not-found]") {
		t.Fatalf("code=%d stdout=%q stderr=%q", code, stdout, stderr)
	}
}

func TestValidateWarningOnly(t *testing.T) {
	code, stdout, stderr := runValidate(t, "validate", "--factory", filepath.Join(corpus, "invalid", "automation.schedule-name-duplicate"))
	if code != 0 || !strings.Contains(stdout, "warning[automation.schedule-name-duplicate]") {
		t.Fatalf("code=%d stdout=%q stderr=%q", code, stdout, stderr)
	}
}

func TestValidateInvalidFactory(t *testing.T) {
	dir := filepath.Join(corpus, "invalid", "schema.unknown-key")
	code, stdout, stderr := runValidate(t, "validate", "--factory", dir)
	if code != 1 || !strings.Contains(stdout, "error[schema.unknown-key]") {
		t.Fatalf("code=%d stdout=%q stderr=%q", code, stdout, stderr)
	}
	if stderr != "" {
		t.Errorf("stderr = %q, want empty", stderr)
	}
	if !strings.Contains(stdout, "invalid: 1 error, 0 warnings in ") {
		t.Errorf("stdout %q lacks the summary line", stdout)
	}
}

func TestValidateJSON(t *testing.T) {
	dir := filepath.Join(corpus, "invalid", "schema.unknown-key")
	code, stdout, _ := runValidate(t, "--output", "json", "validate", "--factory", dir)
	if code != 1 {
		t.Fatalf("code = %d", code)
	}
	var got struct {
		Summary struct {
			Valid  bool `json:"valid"`
			Errors int  `json:"errors"`
		} `json:"summary"`
		Diagnostics []struct {
			Code string `json:"code"`
		} `json:"diagnostics"`
	}
	if err := json.Unmarshal([]byte(stdout), &got); err != nil {
		t.Fatalf("stdout is not JSON: %v\n%s", err, stdout)
	}
	if got.Summary.Valid || got.Summary.Errors != 1 {
		t.Errorf("summary = %+v", got.Summary)
	}
	var keys map[string]json.RawMessage
	if err := json.Unmarshal([]byte(stdout), &keys); err != nil {
		t.Fatal(err)
	}
	if _, ok := keys["explain"]; ok {
		t.Error("explain key present without --explain")
	}
	if len(got.Diagnostics) != 1 || got.Diagnostics[0].Code != "schema.unknown-key" {
		t.Errorf("diagnostics = %+v", got.Diagnostics)
	}
}

func TestValidateMissingDirectory(t *testing.T) {
	code, stdout, stderr := runValidate(t, "validate", "--factory", filepath.Join(t.TempDir(), "nope"))
	if code != 2 || stdout != "" || stderr == "" {
		t.Fatalf("code=%d stdout=%q stderr=%q", code, stdout, stderr)
	}
}

// TestValidateInvalidCorpus runs the CLI on every invalid fixture: stdout
// starts with expected.txt, the exit code is 1 when the target or an extra
// code is an error (else 0), and --strict always exits 1.
func TestValidateInvalidCorpus(t *testing.T) {
	dirs, err := os.ReadDir(filepath.Join(corpus, "invalid"))
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range dirs {
		if !d.IsDir() {
			continue
		}
		t.Run(d.Name(), func(t *testing.T) {
			dir := filepath.Join(corpus, "invalid", d.Name())
			want, err := os.ReadFile(filepath.Join(dir, "expected.txt"))
			if err != nil {
				t.Fatal(err)
			}
			extras, err := fixtures.ExtraCodes(dir)
			if err != nil {
				t.Fatal(err)
			}
			wantExit := 0
			for _, c := range append([]diag.Code{diag.Code(d.Name())}, extras...) {
				if info, ok := diag.Lookup(c); ok && info.Severity == diag.Error {
					wantExit = 1
				}
			}
			code, stdout, stderr := runValidate(t, "validate", "--factory", dir)
			if code != wantExit {
				t.Errorf("exit = %d, want %d", code, wantExit)
			}
			if stderr != "" {
				t.Errorf("stderr = %q", stderr)
			}
			rest, ok := strings.CutPrefix(stdout, string(want)+"\n")
			if !ok {
				t.Fatalf("stdout does not start with expected.txt\n--- want ---\n%s--- got ---\n%s", want, stdout)
			}
			prefix := "valid: "
			if wantExit == 1 {
				prefix = "invalid: "
			}
			if !strings.HasPrefix(rest, prefix) {
				t.Errorf("summary line = %q, want prefix %q", rest, prefix)
			}
			if code, _, _ := runValidate(t, "validate", "--strict", "--factory", dir); code != 1 {
				t.Errorf("--strict exit = %d, want 1", code)
			}
		})
	}
}
