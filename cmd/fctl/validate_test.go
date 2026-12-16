package main

import (
	"bytes"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
)

const corpus = "../../testdata/factories"

func runValidate(t *testing.T, args ...string) (code int, stdout, stderr string) {
	t.Helper()
	var out, errb bytes.Buffer
	code = run(args, strings.NewReader(""), &out, &errb)
	return code, out.String(), errb.String()
}

func TestValidateValidFactory(t *testing.T) {
	code, stdout, stderr := runValidate(t, "validate", "--factory", filepath.Join(corpus, "valid", "tree-all-kinds"))
	if code != 0 || stdout != "" {
		t.Fatalf("code=%d stdout=%q stderr=%q", code, stdout, stderr)
	}
}

func TestValidateInvalidFactory(t *testing.T) {
	dir := filepath.Join(corpus, "invalid", "schema.unknown-key")
	code, stdout, stderr := runValidate(t, "validate", "--factory", dir)
	if code != 1 || !strings.Contains(stdout, "error[schema.unknown-key]") {
		t.Fatalf("code=%d stdout=%q stderr=%q", code, stdout, stderr)
	}
	if !strings.Contains(stderr, "1 errors") {
		t.Errorf("stderr %q does not give the error count", stderr)
	}
}

func TestValidateJSON(t *testing.T) {
	dir := filepath.Join(corpus, "invalid", "schema.unknown-key")
	code, stdout, _ := runValidate(t, "--output", "json", "validate", "--factory", dir)
	if code != 1 {
		t.Fatalf("code = %d", code)
	}
	var got struct {
		Diagnostics []struct {
			Code string `json:"code"`
		} `json:"diagnostics"`
	}
	if err := json.Unmarshal([]byte(stdout), &got); err != nil {
		t.Fatalf("stdout is not JSON: %v\n%s", err, stdout)
	}
	if len(got.Diagnostics) != 1 || got.Diagnostics[0].Code != "schema.unknown-key" {
		t.Errorf("diagnostics = %+v", got.Diagnostics)
	}
}

func TestValidateMissingDirectory(t *testing.T) {
	code, _, stderr := runValidate(t, "validate", "--factory", filepath.Join(t.TempDir(), "nope"))
	if code != 2 {
		t.Fatalf("code = %d, stderr %q", code, stderr)
	}
}
