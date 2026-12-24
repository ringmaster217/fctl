package main

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/google/go-github/v93/github"

	"github.com/ringmaster217/fctl/internal/golden"
	"github.com/ringmaster217/fctl/pkg/auth"
	"github.com/ringmaster217/fctl/pkg/deliver"
	"github.com/ringmaster217/fctl/pkg/engine"
	"github.com/ringmaster217/fctl/pkg/fault"
	"github.com/ringmaster217/fctl/pkg/forge"
	"github.com/ringmaster217/fctl/pkg/sandbox/docker"
	"github.com/ringmaster217/fctl/pkg/store"
	"github.com/ringmaster217/fctl/pkg/store/sqlite"
	"github.com/ringmaster217/fctl/pkg/workspace"
)

// classifiedErrors returns one error per environment error code, each made
// by the code that classifies it at its source, from the raw failure a
// fake stands in for.
func classifiedErrors(t *testing.T) map[string]error {
	t.Helper()
	ghErr := func(status int, msg string) error {
		return &github.ErrorResponse{Response: &http.Response{StatusCode: status, Request: &http.Request{Method: "POST"}}, Message: msg}
	}
	repo := forge.Repo{Owner: "acme", Name: "widget"}
	locked := func() error {
		dir := t.TempDir()
		st, err := sqlite.Open(context.Background(), dir)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = st.Close() })
		rec := &store.Run{ID: "0bcdefghjkmnpqrs", Status: store.StatusRunning, StartedAt: time.Date(2026, 12, 21, 11, 0, 0, 0, time.UTC)}
		if err := st.CreateRun(context.Background(), rec); err != nil {
			t.Fatal(err)
		}
		// Another process holds the run: a second store has the lock.
		other, err := sqlite.Open(context.Background(), dir)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = other.Close() })
		if _, err := other.Lock(context.Background(), rec.ID); err != nil {
			t.Fatal(err)
		}
		_, err = (&engine.Engine{Store: st}).Resume(context.Background(), rec.ID, engine.ResumeOptions{})
		return err
	}
	_, notFound := resolveFactoryDir("", "/nonexistent-fctl-test/home/me")
	return map[string]error{
		fault.DockerUnreachable:  docker.Classify(errors.New("Cannot connect to the Docker daemon at unix:///var/run/docker.sock. Is the docker daemon running?")),
		fault.DockerPermission:   docker.Classify(errors.New("permission denied while trying to connect to the Docker daemon socket at unix:///var/run/docker.sock")),
		fault.DiskFull:           docker.Classify(errors.New("creating volume fctl-0bcdefg-workspace: mkdir /var/lib/docker/volumes/x: no space left on device")),
		fault.ImageNotFound:      docker.ClassifyPull(errors.New("pulling image ghcr.io/acme/runner:nope: manifest unknown"), "ghcr.io/acme/runner:nope", "linux/amd64"),
		fault.ImageUnauthorized:  docker.ClassifyPull(errors.New("pulling image ghcr.io/acme/private: unauthorized"), "ghcr.io/acme/private", "linux/amd64"),
		fault.PlatformMismatch:   docker.ClassifyPull(errors.New("pulling image acme/runner: no matching manifest for linux/arm64/v8 in the manifest list entries"), "acme/runner", "linux/arm64"),
		fault.GitHubTokenInvalid: forge.APIError(ghErr(401, "Bad credentials"), "acme/widget", "read", "Contents: read"),
		fault.GitHubForbidden:    forge.APIError(ghErr(403, "Resource not accessible by personal access token"), "acme/widget", "open a pull request on", "Pull requests: write"),
		fault.GitHubNotFound:     forge.APIError(ghErr(404, "Not Found"), "acme/widget", "read", "Contents: read"),
		fault.BranchProtected: deliver.PushError(repo, "fctl/0bcdefg", workspace.Change{Repo: "acme/widget", Head: strings.Repeat("a", 40)}, 1,
			"remote: error: GH006: Protected branch update failed for refs/heads/fctl/0bcdefg.\n ! [remote rejected] HEAD -> fctl/0bcdefg (protected branch hook declined)", false),
		fault.StateLocked:     locked(),
		fault.FactoryNotFound: notFound,
	}
}

// TestClassifiedErrorsGolden renders each classified error as a command's
// top-level error, in text and in JSON.
func TestClassifiedErrorsGolden(t *testing.T) {
	for code, err := range classifiedErrors(t) {
		f, ok := fault.Of(err)
		if !ok || f.Code != code {
			t.Errorf("%s: %v is not classified as %s", code, err, code)
			continue
		}
		for _, jsonOut := range []bool{false, true} {
			var stderr bytes.Buffer
			if exit := finishAs(err, &stderr, jsonOut); exit != exitUsage {
				t.Errorf("%s: exit %d", code, exit)
			}
			ext := ".txt"
			if jsonOut {
				ext = ".json"
			}
			golden.Assert(t, filepath.Join("testdata", "errors", code+ext), stderr.Bytes())
		}
	}
}

// TestClassifiedErrorsCoverAllCodes keeps the golden set complete. The
// egress-denied and github-token-missing codes reach people through a run's
// hint and a preflight check, which TestRunsGolden and
// TestPreflightHintGolden cover.
func TestClassifiedErrorsCoverAllCodes(t *testing.T) {
	errs := classifiedErrors(t)
	for _, c := range fault.Codes() {
		if _, ok := errs[c]; !ok && c != fault.EgressDenied && c != fault.GitHubTokenMissing {
			t.Errorf("no golden case for %s", c)
		}
	}
}

// TestPreflightHintGolden renders a failed preflight check with its hint.
func TestPreflightHintGolden(t *testing.T) {
	r := auth.Report{
		{Name: "Claude Code token", OK: true, Detail: "signed in (keychain)"},
		{Name: "GitHub token", Detail: "no GitHub token, and this run's delivery mode pushes", Hint: forge.TokenMissingHint, Docs: fault.Docs(fault.GitHubTokenMissing)},
	}
	var text bytes.Buffer
	writeReport(&text, r)
	golden.Assert(t, filepath.Join("testdata", "errors", "preflight.txt"), text.Bytes())
	var js bytes.Buffer
	if err := writeJSON(&js, map[string]any{"checks": r}); err != nil {
		t.Fatal(err)
	}
	golden.Assert(t, filepath.Join("testdata", "errors", "preflight.json"), js.Bytes())
}

// TestRunFailureHint checks the three parts of a failed run's message.
func TestRunFailureHint(t *testing.T) {
	rec := &store.Run{ID: "0bcdefghjkmnpqrs", Status: store.StatusFailed, Reason: engine.ReasonRateLimit, Error: "the harness hit a rate limit: Claude Code was rate limited"}
	var stdout, stderr bytes.Buffer
	_ = runResult(&globalFlags{output: outputText}, &stdout, &stderr, rec, errors.New(rec.Error))
	golden.Assert(t, filepath.Join("testdata", "errors", "run-failed.txt"), stderr.Bytes())
	stdout.Reset()
	stderr.Reset()
	_ = runResult(&globalFlags{output: outputJSON}, &stdout, &stderr, rec, errors.New(rec.Error))
	golden.Assert(t, filepath.Join("testdata", "errors", "run-failed.json"), stdout.Bytes())
}

// TestCleanGoisms checks that the final message drops Go's error words.
func TestCleanGoisms(t *testing.T) {
	var stderr bytes.Buffer
	printError(&stderr, errors.New("store: reading run: context canceled"))
	if got := stderr.String(); got != "fctl: reading run: cancelled\n" {
		t.Errorf("got %q", got)
	}
}
