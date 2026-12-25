package engine

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/ringmaster217/fctl/pkg/blueprint/walk"
	"github.com/ringmaster217/fctl/pkg/events"
	"github.com/ringmaster217/fctl/pkg/harness"
	hfake "github.com/ringmaster217/fctl/pkg/harness/fake"
	"github.com/ringmaster217/fctl/pkg/llm"
	"github.com/ringmaster217/fctl/pkg/router"
	"github.com/ringmaster217/fctl/pkg/store"
)

// readmeEnv is the README's blueprint (testdata/factories/spec-examples/
// readme-blueprint) on the test factory's repository and runner: triage,
// spec and implement are child runs of task-worker; handoff runs inline on
// the foreman.
func readmeEnv(t *testing.T, rt *router.Fake, gates GateResponder, xfctl string) *env {
	t.Helper()
	src, err := os.ReadFile(filepath.Join("..", "..", "testdata", "factories", "spec-examples", "readme-blueprint", "factory.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	_, bp, ok := strings.Cut(string(src), "\nblueprint:\n")
	if !ok {
		t.Fatal("no blueprint in the README factory")
	}
	e := newEnv(t, map[string]string{
		"factory.yaml":                  factoryYAML + xfctl + "blueprint:\n" + bp,
		"workers/task-worker/worker.md": "---\nworkerRole: implement\n---\nYou do the work you are given.\n",
	})
	e.engine.Router = func(m llm.Completer, _ router.Config) router.Router { return modelRouter{m, rt} }
	e.engine.Gates = gates
	return e
}

// flow is the blueprint-level event sequence: stages, routes, gates and
// deliveries.
func flow(evs []events.Event) []string {
	var out []string
	for _, ev := range evs {
		switch d := ev.Data.(type) {
		case events.StageStartedData:
			out = append(out, "start "+d.Stage)
		case events.StageFinishedData:
			out = append(out, "finish "+d.Stage)
		case events.StageFailedData:
			out = append(out, "fail "+d.Stage)
		}
		switch ev.Type {
		case events.RouteDecided:
			d := ev.Data.(events.RouteData)
			out = append(out, "route "+d.Stage+"→"+d.Target)
		case events.GateEvaluated, events.GateOpened, events.GateAnswered:
			d := ev.Data.(events.GateData)
			out = append(out, strings.TrimPrefix(string(ev.Type), "gate.")+" "+d.Gate)
		case events.DeliveryDone:
			d := ev.Data.(events.DeliveryData)
			out = append(out, "deliver "+d.Outcome)
		case events.RunFinished:
			out = append(out, "run "+ev.Data.(events.RunFinishedData).Status)
		}
	}
	return out
}

func childScript(summary string, file string) hfake.Script {
	sc := hfake.Script{ResultJSON: `{"summary":"` + summary + `"}`, Result: harness.Result{SessionID: "child", Turns: 4,
		Usage: events.Usage{InputTokens: 12_000, OutputTokens: 1_500, CacheReadTokens: 40_000, CostUSD: 0.0625}}}
	if file != "" {
		sc.Files = []hfake.File{{Path: file, Content: summary + "\n"}}
	}
	return sc
}

func TestReadmeBranches(t *testing.T) {
	for _, c := range []struct {
		name    string
		rt      *router.Fake
		answers []string
		scripts []hfake.Script
		path    []string
		flow    []string
		prompts map[int]string // session index -> text its prompt must hold
	}{
		{
			name: "spec with a revision",
			rt: &router.Fake{Edges: map[string][]string{"triage": {"spec"}, "spec": {"spec", "implement"}},
				Gates: map[string][]bool{"schema_signoff": {true, true}}, Usage: events.Usage{InputTokens: 900, OutputTokens: 30, CostUSD: 0.0012}},
			answers: []string{"revise: make created_by non-null", "approved"},
			scripts: []hfake.Script{childScript("Needs a spec: the schema changes.", ""), childScript("Spec v1: nullable column.", "spec.md"),
				childScript("Spec v2: non-null column.", "spec.md"), childScript("Implemented; tests pass.", "main.go"), stage("Done: see the PR.", "f1")},
			path: []string{"triage", "spec", "spec", "implement", "handoff"},
			flow: []string{"start triage", "finish triage", "route triage→spec",
				"start spec", "finish spec", "deliver opened", "evaluated schema_signoff", "opened schema_signoff", "answered schema_signoff", "route spec→spec",
				"start spec", "finish spec", "deliver pushed", "evaluated schema_signoff", "opened schema_signoff", "answered schema_signoff", "route spec→implement",
				"start implement", "finish implement", "deliver pushed", "start handoff", "finish handoff", "run succeeded"},
			prompts: map[int]string{2: "revise: make created_by non-null", 3: "Spec v2: non-null column.", 4: "Implemented; tests pass."},
		},
		{
			name:    "straight to implement",
			rt:      &router.Fake{Edges: map[string][]string{"triage": {"implement"}}},
			scripts: []hfake.Script{childScript("One service; no spec.", ""), childScript("Implemented.", "main.go"), stage("Done.", "f1")},
			path:    []string{"triage", "implement", "handoff"},
			flow: []string{"start triage", "finish triage", "route triage→implement", "start implement", "finish implement", "deliver opened",
				"start handoff", "finish handoff", "run succeeded"},
		},
		{
			name:    "a question",
			rt:      &router.Fake{Edges: map[string][]string{"triage": {"handoff"}}},
			scripts: []hfake.Script{childScript("It listens on 8080.", ""), stage("It listens on 8080.", "f1")},
			path:    []string{"triage", "handoff"},
			flow: []string{"start triage", "finish triage", "route triage→handoff", "start handoff", "finish handoff",
				"deliver skipped: no changes", "run succeeded"},
		},
	} {
		t.Run(c.name, func(t *testing.T) {
			ans := &responder{answers: c.answers}
			e := readmeEnv(t, c.rt, ans, "")
			e.harness.Scripts = c.scripts
			rec, evs, err := e.run(TaskRequest{Task: "Track who created each order."})
			if err != nil {
				t.Fatal(err)
			}
			if got := stagePath(rec); !slices.Equal(got, c.path) {
				t.Fatalf("path %v", got)
			}
			if got := flow(evs); !slices.Equal(got, c.flow) {
				t.Fatalf("flow:\n%s", strings.Join(got, "\n"))
			}
			if rec.Status != store.StatusSucceeded || !rec.Blueprint || rec.Worker != "foreman" || rec.Stage != "handoff" || rec.Gate != "" {
				t.Fatalf("record %+v", rec)
			}
			reqs := e.harness.Requests()
			if len(reqs) != len(c.scripts) {
				t.Fatalf("%d sessions", len(reqs))
			}
			// The stages run on their own workers: task-worker's are child
			// runs with fresh sessions; handoff is the foreman's, inline.
			for i, r := range reqs {
				child := i < len(reqs)-1
				if child != strings.Contains(r.SystemPrompt, "You do the work you are given.") || r.ResumeID != "" {
					t.Errorf("session %d: system %q, resume %q", i, r.SystemPrompt, r.ResumeID)
				}
			}
			for i, want := range c.prompts {
				if !strings.Contains(reqs[i].Prompt, want) {
					t.Errorf("session %d's prompt lacks %q:\n%s", i, want, reqs[i].Prompt)
				}
			}
			e.noLeftovers()
			if c.name == "spec with a revision" {
				// The PR opened after the first spec visit, which the
				// revision replaced; handoff still sees that delivery.
				if h := reqs[4].Prompt; !strings.Contains(h, "- after spec: opened: https://github.com/acme/widget/pull/1\n") ||
					!strings.Contains(h, "This run's pull requests are open now: https://github.com/acme/widget/pull/1.") {
					t.Errorf("handoff's prompt lacks the opened PR:\n%s", h)
				}
				e.dumpStore("readme", rec.ID, "1readme000000000")
			}
		})
	}
}

func TestReadmeVisitLimit(t *testing.T) {
	rt := &router.Fake{Edges: map[string][]string{"triage": {"spec"}, "spec": {"spec", "spec"}},
		Gates: map[string][]bool{"schema_signoff": {false, false}}}
	e := readmeEnv(t, rt, nil, "x-fctl:\n  maxStageVisits: 2\n")
	e.harness.Scripts = []hfake.Script{childScript("Needs a spec.", ""), childScript("Spec v1.", ""), childScript("Spec v2.", "")}
	rec, evs, err := e.run(TaskRequest{Deliver: "report"})
	if err == nil || rec.Status != store.StatusFailed || rec.Reason != walk.ReasonVisitLimit || !strings.Contains(rec.Error, "beyond the limit of 2") {
		t.Fatalf("%v %+v", err, rec)
	}
	if got := stagePath(rec); !slices.Equal(got, []string{"triage", "spec", "spec"}) {
		t.Fatalf("path %v", got)
	}
	if f := flow(evs); f[len(f)-2] != "route spec→spec" || f[len(f)-1] != "run failed" {
		t.Fatalf("flow %v", f)
	}
	if rec.Stage != "spec" {
		t.Errorf("record stage %q", rec.Stage)
	}
}

func TestReadmeRouterFailure(t *testing.T) {
	rt := &router.Fake{Err: map[string]error{"triage": router.ErrNoRoute}}
	e := readmeEnv(t, rt, nil, "")
	e.harness.Scripts = []hfake.Script{childScript("Unclear.", "")}
	rec, evs, err := e.run(TaskRequest{})
	if err == nil || rec.Status != store.StatusFailed || rec.Reason != ReasonRoute || !strings.Contains(rec.Error, "choosing the edge after triage") {
		t.Fatalf("%v %+v", err, rec)
	}
	if got := flow(evs); !slices.Equal(got, []string{"start triage", "finish triage", "run failed"}) {
		t.Fatalf("flow %v", got)
	}
	e.noLeftovers()
}

func TestStartAtAndSkip(t *testing.T) {
	rt := &router.Fake{Edges: map[string][]string{}}
	e := readmeEnv(t, rt, nil, "")
	e.harness.Scripts = []hfake.Script{childScript("Implemented.", ""), stage("Done.", "f1")}
	rec, _, err := e.run(TaskRequest{StartAt: "implement", Deliver: "report"})
	if err != nil {
		t.Fatal(err)
	}
	if got := stagePath(rec); !slices.Equal(got, []string{"implement", "handoff"}) || rec.Request.StartAt != "implement" {
		t.Fatalf("path %v, request %+v", got, rec.Request)
	}
	if p := e.harness.Requests()[0].Prompt; !strings.Contains(p, "Not run (the run started at a later stage): spec, triage.") {
		t.Errorf("implement prompt:\n%s", p)
	}
	// --stage runs one stage; --skip records stages as skipped.
	e = readmeEnv(t, &router.Fake{Edges: map[string][]string{"triage": {"spec"}, "spec": {"implement"}}}, nil, "")
	e.harness.Scripts = []hfake.Script{childScript("Needs a spec.", ""), childScript("Implemented.", ""), stage("Done.", "f1")}
	rec, evs, err := e.run(TaskRequest{Skip: []string{"spec"}, Deliver: "report"})
	if err != nil {
		t.Fatal(err)
	}
	if got := stagePath(rec); !slices.Equal(got, []string{"triage", "implement", "handoff"}) || !slices.Contains(types(evs), string(events.StageSkipped)) {
		t.Fatalf("path %v", got)
	}
	e = readmeEnv(t, &router.Fake{}, nil, "")
	e.harness.Scripts = []hfake.Script{childScript("Assessed.", "")}
	rec, _, err = e.run(TaskRequest{Stage: "triage", Deliver: "report"})
	if err != nil || !slices.Equal(stagePath(rec), []string{"triage"}) {
		t.Fatalf("%v %v", err, stagePath(rec))
	}
	// They need a blueprint.
	if _, _, err := e.run(TaskRequest{Worker: "foreman", Stage: "triage"}); err == nil || !strings.Contains(err.Error(), "--worker runs one worker alone") {
		t.Fatalf("--worker with --stage: %v", err)
	}
	if _, _, err := e.run(TaskRequest{StartAt: "nope"}); err == nil || !strings.Contains(err.Error(), "--start-at nope: no stage") {
		t.Fatalf("--start-at nope: %v", err)
	}
}
