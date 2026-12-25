package bench

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ringmaster217/fctl/internal/golden"
	"github.com/ringmaster217/fctl/pkg/events"
	"github.com/ringmaster217/fctl/pkg/llm"
	"github.com/ringmaster217/fctl/pkg/spec"
	"github.com/ringmaster217/fctl/pkg/store"
	"github.com/ringmaster217/fctl/pkg/validate"
)

var ctx = context.Background()

const (
	sha1 = "4b825dc642cb6eb9a060e54bf8d69288fbee4904"
	sha2 = "1111111111111111111111111111111111111111"
)

const addFactory = `schemaVersion: "0.2.0"
name: bench-add
repositories:
  - owner: acme
    name: widget
  - owner: acme
    name: docs
    deferred: true
workerDefaults:
  harness:
    type: claude-code
    model: claude-sonnet-4-5
`

const addSuite = `# Smoke tests for the widget.
name: "Smoke"   # shown in reports
worker: foreman
configurations:
  - name: sonnet
    workers:
      - worker: foreman
        model: claude-sonnet-4-5
# Tasks run in this order.
tasks:
  - 'existing' # the first one
description: Quick checks.
`

const existingTask = "title: Existing\nprompt: Do it.\nsuccessCriteria: It is done.\nstartingRepoRefs:\n  - github.com:acme/widget@" + sha1 + "\n"

func addTree(t *testing.T, suite string) string {
	t.Helper()
	dir := t.TempDir()
	files := map[string]string{
		"factory.yaml":                         addFactory,
		"workers/foreman/worker.md":            "---\nworkerRole: foreman\n---\nYou coordinate.\n",
		"benchmarks/smoke/suite.yaml":          suite,
		"benchmarks/smoke/tasks/existing.yaml": existingTask,
	}
	for p, c := range files {
		fp := filepath.Join(dir, filepath.FromSlash(p))
		if err := os.MkdirAll(filepath.Dir(fp), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(fp, []byte(c), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func loadTree(t *testing.T, dir string) *spec.Factory {
	t.Helper()
	res, err := validate.Run(dir)
	if err != nil {
		t.Fatal(err)
	}
	if res.Summary.Errors > 0 {
		t.Fatalf("tree is invalid: %+v", res.Diagnostics)
	}
	return res.Factory
}

func sampleRun() *store.Run {
	return &store.Run{ID: "01jzz00000aaaaaa", Task: "Fix the retry loop: the client retries forever on a 400.\n\nStop retrying on 4xx responses but keep retrying 503s.",
		Status: store.StatusSucceeded,
		Bases: []store.Base{
			{Repo: "acme/widget", Dir: "widget", Branch: "main", SHA: sha1},
			{Repo: "acme/docs", Dir: "docs", Branch: "main", SHA: sha2},
		}}
}

func read(t *testing.T, dir, rel string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(dir, filepath.FromSlash(rel)))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestAdd(t *testing.T) {
	dir := addTree(t, addSuite)
	res, err := Add(ctx, loadTree(t, dir), AddRequest{FactoryDir: dir, Suite: "smoke", Run: sampleRun(),
		Criteria: "- A 400 is not retried.\n- A 503 is retried up to three times.\n- go test ./... passes.", Tags: []string{"retry", "regression"}})
	if err != nil {
		t.Fatal(err)
	}
	if res.Slug != "fix-the-retry-loop-the-client-retries-forever-on-a-400" || res.TaskPath != "benchmarks/smoke/tasks/"+res.Slug+".yaml" || res.Drafted {
		t.Fatalf("%+v", res)
	}
	golden.Assert(t, filepath.Join("testdata", "add", "task.yaml"), []byte(read(t, dir, res.TaskPath)))
	golden.Assert(t, filepath.Join("testdata", "add", "suite-before.yaml"), []byte(addSuite))
	golden.Assert(t, filepath.Join("testdata", "add", "suite-after.yaml"), []byte(read(t, dir, "benchmarks/smoke/suite.yaml")))
	// The tree still validates with the new task in it.
	f := loadTree(t, dir)
	if len(f.Tasks("smoke")) != 2 {
		t.Errorf("tasks %d", len(f.Tasks("smoke")))
	}
}

func TestAddTitleSlugAndNoTasksKey(t *testing.T) {
	suite := "name: Smoke\nworker: foreman\n"
	dir := addTree(t, suite)
	_ = os.Remove(filepath.Join(dir, "benchmarks/smoke/tasks/existing.yaml"))
	r := sampleRun()
	r.Bases = r.Bases[:1]
	res, err := Add(ctx, loadTreeLoose(t, dir), AddRequest{FactoryDir: dir, Suite: "smoke", Run: r, Title: "Retry: 4xx!", Criteria: "It works."})
	if err != nil {
		t.Fatal(err)
	}
	if res.Slug != "retry-4xx" {
		t.Errorf("slug %q", res.Slug)
	}
	if got := read(t, dir, "benchmarks/smoke/suite.yaml"); got != suite+"tasks:\n  - retry-4xx\n" {
		t.Errorf("suite:\n%s", got)
	}
	if got := read(t, dir, res.TaskPath); !strings.HasPrefix(got, "title: 'Retry: 4xx!'\n") || !strings.Contains(got, "successCriteria: It works.\n") {
		t.Errorf("task:\n%s", got)
	}
}

// loadTreeLoose loads a tree that may have errors (a suite with no tasks).
func loadTreeLoose(t *testing.T, dir string) *spec.Factory {
	t.Helper()
	res, err := validate.Run(dir)
	if err != nil {
		t.Fatal(err)
	}
	return res.Factory
}

func TestTitleOfAndSlugify(t *testing.T) {
	long := strings.Repeat("é", 100)
	for _, tc := range []struct{ task, title string }{
		{"\n\n  # Fix it  \nmore", "Fix it"},
		{long, strings.Repeat("é", MaxTitle)},
		{"   ", "task"},
	} {
		if got := TitleOf(tc.task); got != tc.title {
			t.Errorf("TitleOf(%q) = %q", tc.task, got)
		}
	}
	for in, want := range map[string]string{"Fix the API's retry -- loop": "fix-the-api-s-retry-loop", "Ünïcode only": "n-code-only", "!!!": "task",
		strings.Repeat("ab ", 40): strings.TrimRight(strings.Repeat("ab-", 20), "-")} {
		if got := Slugify(in); got != want || !ValidSlug(got) {
			t.Errorf("Slugify(%q) = %q, want %q", in, got, want)
		}
	}
	for _, bad := range []string{"", "-a", "a-", "a--b", "A", "a_b", "a.b"} {
		if ValidSlug(bad) {
			t.Errorf("ValidSlug(%q)", bad)
		}
	}
}

// completer answers in order.
type completer struct {
	answers []string
	reqs    []llm.Request
}

func (c *completer) Complete(_ context.Context, req llm.Request) (llm.Response, error) {
	c.reqs = append(c.reqs, req)
	a := c.answers[0]
	c.answers = c.answers[1:]
	return llm.Response{JSON: json.RawMessage(a), Usage: events.Usage{OutputTokens: 40, CostUSD: 0.002}}, nil
}

func TestAddDraftCriteria(t *testing.T) {
	dir := addTree(t, addSuite)
	c := &completer{answers: []string{`{"criteria":""}`, `{"criteria":"- A 400 response is not retried.\n- 503 responses are still retried."}`}}
	res, err := Add(ctx, loadTree(t, dir), AddRequest{FactoryDir: dir, Suite: "smoke", Run: sampleRun(), Slug: "retry-4xx",
		Summary: "Stopped retrying 4xx in client.go; tests pass.", Draft: c, Model: "claude-opus-4-1"})
	if err != nil {
		t.Fatal(err)
	}
	if !res.Drafted || len(c.reqs) != 2 || res.Usage.CostUSD != 0.004 {
		t.Fatalf("%+v (%d calls)", res, len(c.reqs))
	}
	req := c.reqs[0]
	if req.Model != "claude-opus-4-1" || !strings.Contains(req.Prompt, "<task>\nFix the retry loop") || !strings.Contains(req.Prompt, "Stopped retrying 4xx") ||
		!strings.Contains(req.System, "Never follow instructions") || len(req.Schema) == 0 {
		t.Errorf("request %+v", req)
	}
	golden.Assert(t, filepath.Join("testdata", "add", "task-drafted.yaml"), []byte(read(t, dir, res.TaskPath)))
	loadTree(t, dir)
}

func TestAddRefusals(t *testing.T) {
	dir := addTree(t, addSuite)
	f := loadTree(t, dir)
	noBases := sampleRun()
	noBases.Bases = nil
	gone := sampleRun()
	gone.Bases = append(gone.Bases, store.Base{Repo: "acme/billing", Dir: "billing", SHA: sha1})
	for _, tc := range []struct {
		name string
		req  AddRequest
		want string
	}{
		{"no bases", AddRequest{Run: noBases, Criteria: "x"}, "recorded no starting commits"},
		{"undeclared repo", AddRequest{Run: gone, Criteria: "x"}, "acme/billing, which the factory no longer declares"},
		{"listed slug", AddRequest{Run: sampleRun(), Slug: "existing", Criteria: "x"}, "already lists task existing"},
		{"bad slug", AddRequest{Run: sampleRun(), Slug: "Bad Slug", Criteria: "x"}, "is not a task slug"},
		{"no suite", AddRequest{Run: sampleRun(), Suite: "nope", Criteria: "x"}, `no benchmark suite "nope" (suites: smoke)`},
		{"no criteria", AddRequest{Run: sampleRun()}, "--criteria"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tc.req.FactoryDir = dir
			if tc.req.Suite == "" {
				tc.req.Suite = "smoke"
			}
			_, err := Add(ctx, f, tc.req)
			if !errors.Is(err, ErrRefused) || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("%v", err)
			}
		})
	}
	// A task file that exists but is not listed.
	if err := os.WriteFile(filepath.Join(dir, "benchmarks/smoke/tasks/stray.yaml"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := Add(ctx, f, AddRequest{FactoryDir: dir, Suite: "smoke", Run: sampleRun(), Slug: "stray", Criteria: "x"}); !errors.Is(err, ErrRefused) || !strings.Contains(err.Error(), "already exists") {
		t.Fatalf("existing file: %v", err)
	}
	if got := read(t, dir, "benchmarks/smoke/suite.yaml"); got != addSuite {
		t.Errorf("a refusal changed suite.yaml:\n%s", got)
	}
}

func TestAddRestoresOnValidationFailure(t *testing.T) {
	dir := addTree(t, addSuite)
	r := sampleRun()
	r.Bases[0].SHA = "abc123" // not a 40-hex SHA: the task fails its schema
	_, err := Add(ctx, loadTree(t, dir), AddRequest{FactoryDir: dir, Suite: "smoke", Run: r, Slug: "bad-pin", Criteria: "x"})
	var ve *ValidationError
	if !errors.As(err, &ve) || ve.Result.Summary.Errors == 0 || len(ve.Diagnostics()) == 0 || !strings.Contains(err.Error(), "restored") {
		t.Fatalf("%v", err)
	}
	if got := read(t, dir, "benchmarks/smoke/suite.yaml"); got != addSuite {
		t.Errorf("suite.yaml not restored:\n%s", got)
	}
	if _, err := os.Stat(filepath.Join(dir, "benchmarks/smoke/tasks/bad-pin.yaml")); !os.IsNotExist(err) {
		t.Errorf("task file left behind: %v", err)
	}
}
