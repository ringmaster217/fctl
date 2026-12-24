package main

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ringmaster217/fctl/pkg/events"
	"github.com/ringmaster217/fctl/pkg/llm"
	"github.com/ringmaster217/fctl/pkg/store"
	"github.com/ringmaster217/fctl/pkg/store/sqlite"
)

const benchFactoryYAML = `schemaVersion: "0.2.0"
name: bench cli
repositories:
  - owner: acme
    name: widget
workerDefaults:
  harness:
    type: claude-code
    model: claude-sonnet-4-5
`

const benchPin = "4b825dc642cb6eb9a060e54bf8d69288fbee4904"

// benchAddEnv writes a factory with one suite and a state directory with
// one succeeded run.
func benchAddEnv(t *testing.T) (factory, state string) {
	t.Helper()
	factory = t.TempDir()
	for p, c := range map[string]string{
		"factory.yaml":                      benchFactoryYAML,
		"workers/foreman/worker.md":         "---\nworkerRole: foreman\n---\nYou coordinate.\n",
		"benchmarks/smoke/suite.yaml":       "name: Smoke\nworker: foreman\n# keep this comment\ntasks:\n  - first\n",
		"benchmarks/smoke/tasks/first.yaml": "title: First\nprompt: Do it.\nsuccessCriteria: Done.\nstartingRepoRefs:\n  - github.com:acme/widget@" + benchPin + "\n",
	} {
		fp := filepath.Join(factory, filepath.FromSlash(p))
		if err := os.MkdirAll(filepath.Dir(fp), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(fp, []byte(c), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	state = t.TempDir()
	st, err := sqlite.Open(context.Background(), state)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = st.Close() }()
	start := time.Date(2026, 12, 22, 9, 0, 0, 0, time.UTC)
	r := &store.Run{ID: "0addfrxmrvn00000", Factory: "bench cli", Task: "Make the retry loop stop on 4xx", Worker: "foreman", Mode: "report",
		Status: store.StatusSucceeded, StartedAt: start, EndedAt: start.Add(time.Minute),
		Bases: []store.Base{{Repo: "acme/widget", Dir: "widget", Branch: "main", SHA: benchPin, Work: "fctl/x"}}}
	add(t, st, r, []events.Event{
		{Type: events.RunStarted, Data: events.RunStartedData{Factory: r.Factory, Worker: r.Worker, Mode: r.Mode, Task: r.Task}},
		{Type: events.ResultCollected, Data: events.ResultData{Summary: "Stopped retrying 4xx.", Source: "result.json"}},
		{Type: events.RunFinished, Data: events.RunFinishedData{Status: "succeeded"}},
	}, start)
	empty := &store.Run{ID: "0addnbases000000", Factory: "bench cli", Task: "Never cloned", Worker: "foreman", Status: store.StatusFailed, StartedAt: start}
	add(t, st, empty, nil, start)
	return factory, state
}

type draftCompleter struct{ reqs []llm.Request }

func (d *draftCompleter) Complete(_ context.Context, req llm.Request) (llm.Response, error) {
	d.reqs = append(d.reqs, req)
	return llm.Response{JSON: json.RawMessage(`{"criteria":"- 4xx responses are not retried."}`), Usage: events.Usage{CostUSD: 0.0012}}, nil
}

func TestBenchAdd(t *testing.T) {
	factory, state := benchAddEnv(t)
	code, out, errs := runIn(t, "", "--state-dir", state, "--factory", factory, "bench", "add", "smoke", "--from-run", "0addf", "--criteria", "It stops on 4xx.", "--tag", "retry")
	if code != 0 || errs != "" {
		t.Fatalf("exit %d: %s", code, errs)
	}
	if out != "wrote benchmarks/smoke/tasks/make-the-retry-loop-stop-on-4xx.yaml and added make-the-retry-loop-stop-on-4xx to benchmarks/smoke/suite.yaml\n" {
		t.Errorf("out %q", out)
	}
	suite, _ := os.ReadFile(filepath.Join(factory, "benchmarks/smoke/suite.yaml"))
	if string(suite) != "name: Smoke\nworker: foreman\n# keep this comment\ntasks:\n  - first\n  - make-the-retry-loop-stop-on-4xx\n" {
		t.Errorf("suite:\n%s", suite)
	}
	if code, out, _ := runIn(t, "", "--factory", factory, "validate", "--strict"); code != 0 {
		t.Errorf("validate --strict: %d\n%s", code, out)
	}

	// --draft-criteria asks the foreman's model.
	d := &draftCompleter{}
	old := draftModel
	draftModel = func(context.Context, *globalFlags, *loadedFactory) (llm.Completer, string, func(), error) {
		return d, "claude-sonnet-4-5", func() {}, nil
	}
	t.Cleanup(func() { draftModel = old })
	code, out, errs = runIn(t, "", "--state-dir", state, "--factory", factory, "--output", "json", "bench", "add", "smoke", "--from-run", "0addf", "--slug", "drafted", "--draft-criteria")
	if code != 0 || errs != "" {
		t.Fatalf("draft: exit %d: %s", code, errs)
	}
	var res struct {
		Slug    string `json:"slug"`
		Drafted bool   `json:"drafted"`
	}
	if err := json.Unmarshal([]byte(out), &res); err != nil || res.Slug != "drafted" || !res.Drafted {
		t.Fatalf("json %q: %v", out, err)
	}
	if len(d.reqs) != 1 || d.reqs[0].Model != "claude-sonnet-4-5" || !strings.Contains(d.reqs[0].Prompt, "Stopped retrying 4xx.") {
		t.Errorf("draft requests %+v", d.reqs)
	}
	task, _ := os.ReadFile(filepath.Join(factory, "benchmarks/smoke/tasks/drafted.yaml"))
	if !strings.Contains(string(task), "# drafted by fctl from run 0addfrxmrvn00000: review before committing\nsuccessCriteria: '- 4xx responses are not retried.'") {
		t.Errorf("task:\n%s", task)
	}
}

func TestBenchAddErrors(t *testing.T) {
	factory, state := benchAddEnv(t)
	base := []string{"--state-dir", state, "--factory", factory, "bench", "add"}
	for _, c := range []struct {
		args []string
		code int
		err  string
	}{
		{[]string{"smoke", "--criteria", "x"}, 2, `"from-run" not set`},
		{[]string{"smoke", "--from-run", "0addf"}, 2, "at least one of the flags in the group [criteria criteria-file draft-criteria] is required"},
		{[]string{"smoke", "--from-run", "0addf", "--criteria", "x", "--draft-criteria"}, 2, "were all set"},
		{[]string{"smoke", "--from-run", "0addn", "--criteria", "x"}, 1, "recorded no starting commits"},
		{[]string{"smoke", "--from-run", "0addf", "--slug", "first", "--criteria", "x"}, 1, "already lists task first"},
		{[]string{"nope", "--from-run", "0addf", "--criteria", "x"}, 1, `no benchmark suite "nope"`},
		{[]string{"smoke", "--from-run", "zzz", "--criteria", "x"}, 1, `no run "zzz"`},
		{[]string{"smoke", "--from-run", "0addf", "--criteria", "  "}, 2, "the success criteria are empty"},
	} {
		code, _, errs := runIn(t, "", append(base, c.args...)...)
		if code != c.code || !strings.Contains(errs, c.err) {
			t.Errorf("%v: exit %d %q", c.args, code, errs)
		}
	}
}
