package engine

import (
	"context"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/ringmaster217/fctl/pkg/blueprint/walk"
	"github.com/ringmaster217/fctl/pkg/events"
	"github.com/ringmaster217/fctl/pkg/store"
	"github.com/ringmaster217/fctl/pkg/workspace"
)

// testLoop is implement → test, a script stage that sends the run back to
// implement until fixed.txt exists.
const testLoop = `blueprint:
  worker: foreman
  start:
    to: implement
  stages:
    implement:
      worker: foreman
      prompt: Implement the change.
      to: test
    test:
      worker: foreman
      prompt: Run the tests and say whether they pass.
      x-fctl: {script: 'ls; echo checking; test -f fixed.txt'}
      to:
        - {stage: end, when: the tests pass, x-fctl: {exitCode: 0}}
        - {stage: implement, when: the tests fail, x-fctl: {exitCode: any}}
`

func scripts(evs []events.Event) []events.ScriptData {
	var out []events.ScriptData
	for _, ev := range evs {
		if d, ok := ev.Data.(events.ScriptData); ok {
			out = append(out, d)
		}
	}
	return out
}

func TestScriptStageLoopsUntilItPasses(t *testing.T) {
	e := deliveryEnv(t, testLoop, writes("wip.txt", "Started on it."), writes("fixed.txt", "Fixed it."))
	rec, evs, err := e.run(TaskRequest{})
	if err != nil {
		t.Fatalf("%v; flow %v", err, flow(evs))
	}
	if got := stagePath(rec); !slices.Equal(got, []string{"implement", "test", "implement", "test"}) {
		t.Fatalf("path %v", got)
	}
	sc := scripts(evs)
	if len(sc) != 2 || sc[0].ExitCode != 1 || sc[1].ExitCode != 0 || sc[0].Gate != "" || !strings.Contains(sc[0].Tail, "wip.txt\nchecking") {
		t.Fatalf("scripts %+v", sc)
	}
	if sc[0].Log != "002-test.script.log" {
		t.Errorf("log %q", sc[0].Log)
	}
	data, err := e.engine.Store.OpenArtifact(context.Background(), rec.ID, sc[0].Log)
	if err != nil {
		t.Fatal(err)
	}
	_ = data.Close()
	// The routes took no model call, and the second implement saw why.
	var routes []string
	for _, ev := range evs {
		if d, ok := ev.Data.(events.RouteData); ok {
			routes = append(routes, d.Stage+"→"+d.Target+" ("+d.Reason+")")
			if d.Model != "" {
				t.Errorf("route %+v asked a model", d)
			}
		}
	}
	if !slices.Equal(routes, []string{"test→implement (the script exited 1)", "test→end (the script exited 0)"}) {
		t.Errorf("routes %v", routes)
	}
	if p := e.harness.Requests()[1].Prompt; !strings.Contains(p, "checking") {
		t.Errorf("the second implement's prompt lacks the script output:\n%s", p)
	}
	// The script stages left the bundle as implement made it; one PR.
	for _, ev := range evs {
		if d, ok := ev.Data.(events.StageFinishedData); ok && d.Stage == "test" && (d.Changed || d.Bundle != "" || d.Source != SourceScript) {
			t.Errorf("test finished %+v", d)
		}
	}
	if len(e.forge.Created) != 1 || rec.Status != store.StatusSucceeded {
		t.Errorf("record %+v, %d PRs", rec, len(e.forge.Created))
	}
	if e.backend.Live() != 0 {
		t.Errorf("%d containers left", e.backend.Live())
	}
	e.dumpStore("script", rec.ID, "1test00000000000")
}

func TestScriptGateWithAny(t *testing.T) {
	bp := `blueprint:
  worker: foreman
  start:
    to: implement
  stages:
    implement:
      worker: foreman
      prompt: Implement the change.
      gates:
        review:
          prompt: Approve the change.
          outputs: approve or reject
        tests:
          prompt: The unit tests must pass.
          outputs: pass or fail
          x-fctl: {script: 'test -f impl.txt || exit 9; echo three; exit 3'}
      to:
        - {stage: ship, when: the tests pass, x-fctl: {exitCode: 0}}
        - {stage: fix, when: the tests fail, x-fctl: {exitCode: any}}
    ship:
      worker: foreman
      prompt: Ship it.
      to: end
    fix:
      worker: foreman
      prompt: Fix the tests.
      to: end
`
	e := deliveryEnv(t, bp, writes("impl.txt", "Implemented."), writes("fix.txt", "Fixed the tests."))
	e.engine.Gates = approver{}
	rec, evs, err := e.run(TaskRequest{Deliver: "report"})
	if err != nil {
		t.Fatalf("%v; flow %v", err, flow(evs))
	}
	if got := stagePath(rec); !slices.Equal(got, []string{"implement", "fix"}) {
		t.Fatalf("path %v", got)
	}
	sc := scripts(evs)
	if len(sc) != 1 || sc[0].Gate != "tests" || sc[0].ExitCode != 3 || sc[0].Attempt != 1 || sc[0].Tail != "three" || sc[0].Log != "001-tests.script.log" {
		t.Fatalf("scripts %+v", sc)
	}
	// The gates ran in order: the person's first, then the script.
	fl := flow(evs)
	if i, j := slices.Index(fl, "answered review"), slices.Index(fl, "route implement→fix"); i < 0 || j < i {
		t.Errorf("flow %v", fl)
	}
	if p := e.harness.Requests()[1].Prompt; !strings.Contains(p, "three") {
		t.Errorf("fix's prompt lacks the gate's output:\n%s", p)
	}
}

func TestScriptExitCodeUnmatched(t *testing.T) {
	bp := strings.NewReplacer("ls; echo checking; test -f fixed.txt", "exit 7",
		"{exitCode: any}", "{exitCode: [1, 2]}").Replace(testLoop)
	e := deliveryEnv(t, bp, writes("wip.txt", "Started on it."))
	rec, evs, err := e.run(TaskRequest{Deliver: "report"})
	if err == nil || rec.Status != store.StatusFailed || rec.Reason != walk.ReasonExitCodeUnmatched || !strings.Contains(rec.Error, "exited 7") {
		t.Fatalf("%v %+v; flow %v", err, rec, flow(evs))
	}
}

func TestScriptLoopVisitLimit(t *testing.T) {
	e := deliveryEnv(t, "x-fctl:\n  maxStageVisits: 2\n"+testLoop)
	e.harness.Script = writes("wip.txt", "Still working.")
	rec, evs, err := e.run(TaskRequest{Deliver: "report"})
	if err == nil || rec.Reason != walk.ReasonVisitLimit {
		t.Fatalf("%v %+v; flow %v", err, rec, flow(evs))
	}
	if got := stagePath(rec); !slices.Equal(got, []string{"implement", "test", "implement", "test"}) {
		t.Fatalf("path %v", got)
	}
}

func TestScriptEnvironment(t *testing.T) {
	factory := strings.Replace(factoryYAML, "  runner: linux\n", "  runner: linux\n  secrets:\n    - API_KEY\n    - SNEAKY\n", 1)
	bp := `blueprint:
  worker: foreman
  start:
    to: check
  stages:
    check:
      worker: foreman
      prompt: Check the environment.
      x-fctl: {script: {file: scripts/check.sh}, timeout: 1m}
      to: end
`
	e := newEnv(t, map[string]string{"factory.yaml": factory + bp,
		"scripts/check.sh": "#!/bin/sh\n" +
			`test "$API_KEY" = sup3r-s3cret-value || exit 10` + "\n" +
			`env | grep -q sk-ant-oat01-testtoken && exit 11` + "\n" +
			`env | grep -q ghp_testtoken && exit 12` + "\n" +
			"echo clean\n"})
	if err := chmodX(e.dir + "/scripts/check.sh"); err != nil {
		t.Fatal(err)
	}
	for k, v := range map[string]string{"API_KEY": "sup3r-s3cret-value", "SNEAKY": "sk-ant-oat01-testtoken"} {
		if err := e.secrets.Set(k, v); err != nil {
			t.Fatal(err)
		}
	}
	rec, evs, err := e.run(TaskRequest{Deliver: "report"})
	if err != nil {
		t.Fatalf("%v; flow %v", err, flow(evs))
	}
	sc := scripts(evs)
	if len(sc) != 1 || sc[0].ExitCode != 0 || sc[0].Tail != "clean" {
		t.Fatalf("scripts %+v", sc)
	}
	if len(e.harness.Requests()) != 0 || rec.Status != store.StatusSucceeded {
		t.Errorf("a script stage started an agent, or the run failed: %+v", rec)
	}
}

func TestScriptTimeout(t *testing.T) {
	bp := strings.Replace(testLoop, "x-fctl: {script: 'ls; echo checking; test -f fixed.txt'}", "x-fctl: {script: 'echo started; sleep 30', timeout: 1s}", 1)
	e := deliveryEnv(t, "x-fctl:\n  maxStageVisits: 1\n"+bp, writes("wip.txt", "Started on it."))
	_, evs, _ := e.run(TaskRequest{Deliver: "report"})
	sc := scripts(evs)
	if len(sc) != 1 || sc[0].ExitCode != workspace.ExitTimedOut || !sc[0].TimedOut || !strings.Contains(sc[0].Tail, "started\nfctl: the script timed out after 1s") {
		t.Fatalf("scripts %+v", sc)
	}
}

func chmodX(p string) error { return os.Chmod(p, 0o755) }
