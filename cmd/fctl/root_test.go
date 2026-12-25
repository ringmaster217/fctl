package main

import (
	"bytes"
	"errors"
	"strings"
	"testing"

	"github.com/spf13/cobra"
)

func TestRun(t *testing.T) {
	tests := []struct {
		name       string
		args       []string
		wantCode   int
		wantStdout string
		wantStderr string
	}{
		{"help", []string{"--help"}, 0, "--factory", ""},
		{"help lists output flag", []string{"--help"}, 0, "--output", ""},
		{"help lists graph", []string{"--help"}, 0, "graph", ""},
		{"help lists init", []string{"--help"}, 0, "init", ""},
		{"no args prints help", nil, 0, "Usage:", ""},
		{"version", []string{"--version"}, 0, "fctl version", ""},
		{"unknown flag", []string{"--bogus"}, 2, "", "unknown flag"},
		{"unknown subcommand", []string{"nope"}, 2, "", "unknown command"},
		{"bad output", []string{"--output", "yaml"}, 2, "", `invalid --output "yaml"`},
		{"json output ok", []string{"--output", "json"}, 0, "", ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var stdout, stderr bytes.Buffer
			code := run(tt.args, strings.NewReader(""), &stdout, &stderr)
			if code != tt.wantCode {
				t.Errorf("exit code = %d, want %d\nstderr: %s", code, tt.wantCode, stderr.String())
			}
			if !strings.Contains(stdout.String(), tt.wantStdout) {
				t.Errorf("stdout %q missing %q", stdout.String(), tt.wantStdout)
			}
			if !strings.Contains(stderr.String(), tt.wantStderr) {
				t.Errorf("stderr %q missing %q", stderr.String(), tt.wantStderr)
			}
		})
	}
}

func TestExitCode(t *testing.T) {
	plain := errors.New("boom")
	tests := []struct {
		name string
		err  error
		want int
	}{
		{"nil", nil, 0},
		{"invalid factory", invalidFactory(plain), 1},
		{"wrapped invalid factory", errors.Join(errors.New("ctx"), invalidFactory(plain)), 1},
		{"invalid reported", invalidFactoryReported(), 1},
		{"plain error", plain, 2},
		{"failed", failed(plain), 1},
		{"failed reported", failed(errReported), 1},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := exitCode(tt.err); got != tt.want {
				t.Errorf("exitCode = %d, want %d", got, tt.want)
			}
		})
	}
}

// TestSubcommandErrorsMapToExitCodes checks the contract end to end through run.
func TestSubcommandErrorsMapToExitCodes(t *testing.T) {
	for name, tc := range map[string]struct {
		err  error
		want int
	}{
		"invalid": {invalidFactory(errors.New("bad")), 1},
		"plain":   {errors.New("internal"), 2},
	} {
		t.Run(name, func(t *testing.T) {
			cmd, _ := newRootCmd(strings.NewReader(""), &bytes.Buffer{}, &bytes.Buffer{})
			cmd.AddCommand(&cobra.Command{Use: "fail", RunE: func(*cobra.Command, []string) error { return tc.err }})
			cmd.SetArgs([]string{"fail"})
			if got := exitCode(cmd.Execute()); got != tc.want {
				t.Errorf("exit code = %d, want %d", got, tc.want)
			}
		})
	}
}

func TestReportedErrorPrintsNothing(t *testing.T) {
	var stderr bytes.Buffer
	if code := finish(invalidFactoryReported(), &stderr); code != 1 || stderr.Len() != 0 {
		t.Errorf("code=%d stderr=%q", code, stderr.String())
	}
	stderr.Reset()
	if code := finish(invalidFactory(errors.New("bad")), &stderr); code != 1 || !strings.Contains(stderr.String(), "bad") {
		t.Errorf("code=%d stderr=%q", code, stderr.String())
	}
}

func TestFailedPrintsItsMessage(t *testing.T) {
	var stderr bytes.Buffer
	if code := finish(failed(errors.New("x")), &stderr); code != 1 || stderr.String() != "fctl: x\n" {
		t.Errorf("code=%d stderr=%q", code, stderr.String())
	}
	stderr.Reset()
	if code := finish(failed(errReported), &stderr); code != 1 || stderr.Len() != 0 {
		t.Errorf("code=%d stderr=%q", code, stderr.String())
	}
}
