package engine

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ringmaster217/fctl/pkg/blueprint/walk"
	"github.com/ringmaster217/fctl/pkg/events"
	"github.com/ringmaster217/fctl/pkg/harness"
	hfake "github.com/ringmaster217/fctl/pkg/harness/fake"
	"github.com/ringmaster217/fctl/pkg/llm"
	"github.com/ringmaster217/fctl/pkg/router"
	"github.com/ringmaster217/fctl/pkg/spec"
	"github.com/ringmaster217/fctl/pkg/store"
)

// parallelBlueprint is plan → checks → finish, where checks runs its jobs
// in parallel. jobs is the YAML of checks' stages (indented for it), first
// the job its start names; gates, when set, is the YAML of checks' gates.
func parallelBlueprint(first, jobs, gates string) string {
	bp := `blueprint:
  worker: foreman
  start:
    to: plan
  stages:
    plan:
      worker: foreman
      prompt: Plan the work.
      to: checks
    checks:
      worker: builder
      x-fctl: {parallel: true}
      start:
        to: ` + first + `
      stages:
` + jobs
	if gates != "" {
		bp += "      gates:\n" + gates
	}
	return bp + `      to: finish
    finish:
      worker: foreman
      prompt: Summarize the checks.
      to: end
`
}

// threeJobs is fix (the writer), lint and review (read-only).
const threeJobs = `        fix:
          worker: builder
          prompt: Fix the bug.
          to: lint
        lint:
          worker: builder
          prompt: Report lint problems.
          x-fctl: {readOnly: true}
          to: review
        review:
          worker: builder
          prompt: Review the design.
          x-fctl: {readOnly: true}
          to: end
`

// prompts picks a session's script by a phrase of its prompt.
type prompts struct {
	mu      sync.Mutex
	scripts map[string]hfake.Script
	// hook, when set, runs before the script is returned (outside mu).
	hook  func(phrase string)
	count map[string]int
}

func (p *prompts) choose(req harness.SessionRequest) hfake.Script {
	for phrase, sc := range p.scripts {
		if strings.Contains(req.Prompt, phrase) {
			p.mu.Lock()
			if p.count == nil {
				p.count = map[string]int{}
			}
			p.count[phrase]++
			hook := p.hook
			p.mu.Unlock()
			if hook != nil {
				hook(phrase)
			}
			return sc
		}
	}
	return hfake.Script{WaitErr: errors.New("unknown stage prompt")}
}

func (p *prompts) n(phrase string) int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.count[phrase]
}

func parallelEnv(t *testing.T, bp string) *env {
	t.Helper()
	return newEnv(t, map[string]string{"factory.yaml": factoryYAML + bp,
		"workers/builder/worker.md": "---\nworkerRole: implement\n---\nYou do the work you are given.\n",
		"workers/auditor/worker.md": "---\nworkerRole: review\n---\nYou audit what you are given.\n"})
}

func parallelScripts() map[string]hfake.Script {
	return map[string]hfake.Script{
		"Plan the work":     writes("plan.txt", "Plan: fix, lint and review."),
		"Fix the bug":       writes("fix.txt", "Fixed the bug."),
		"Report lint":       writes("lint.txt", "Two lint warnings."),
		"Review the design": writes("review.txt", "The design holds."),
		"Summarize":         {Commands: []string{"test -f plan.txt", "test -f fix.txt", "! test -f lint.txt", "! test -f review.txt"}, ResultJSON: `{"summary":"All checked."}`, Result: harness.Result{SessionID: "s-finish"}},
		"Scan the code":     writes("scan.txt", "Scanned."),
		"Probe what scan":   {Commands: []string{"test -f scan.txt"}, Files: []hfake.File{{Path: "probe.txt", Content: "probe\n"}}, ResultJSON: `{"summary":"Probed."}`},
	}
}

// barrier waits until n callers arrive, failing the test after a while
// (the jobs did not run at the same time).
type barrier struct {
	mu   sync.Mutex
	n    int
	done chan struct{}
}

func newBarrier(n int) *barrier { return &barrier{n: n, done: make(chan struct{})} }

func (b *barrier) wait(t *testing.T) {
	b.mu.Lock()
	b.n--
	if b.n == 0 {
		close(b.done)
	}
	b.mu.Unlock()
	select {
	case <-b.done:
	case <-time.After(10 * time.Second):
		t.Error("the parallel jobs did not run at the same time")
	}
}

func jobStarts(evs []events.Event) map[string][]events.StageStartedData {
	out := map[string][]events.StageStartedData{}
	for _, ev := range evs {
		if d, ok := ev.Data.(events.StageStartedData); ok {
			out[d.Stage] = append(out[d.Stage], d)
		}
	}
	return out
}

func failures(evs []events.Event) map[string]string {
	out := map[string]string{}
	for _, ev := range evs {
		if d, ok := ev.Data.(events.StageFailedData); ok {
			out[d.Stage] = d.Reason
		}
	}
	return out
}

func TestParallelThreeJobsOneWriter(t *testing.T) {
	e := parallelEnv(t, parallelBlueprint("fix", threeJobs, ""))
	p := &prompts{scripts: parallelScripts()}
	b := newBarrier(3)
	p.hook = func(phrase string) {
		switch phrase {
		case "Fix the bug", "Report lint", "Review the design":
			b.wait(t)
		}
	}
	e.harness.Choose = p.choose
	rec, evs, err := e.run(TaskRequest{})
	if err != nil {
		t.Fatalf("%v; flow %v", err, flow(evs))
	}
	starts := jobStarts(evs)
	checks := starts["checks"][0].Attempt
	attempts := map[int]bool{}
	for _, job := range []string{"fix", "lint", "review"} {
		s := starts[job]
		if len(s) != 1 || !s[0].Job || s[0].Parent != checks || s[0].Kind != events.KindChild || s[0].From != starts["checks"][0].From {
			t.Errorf("%s starts %+v", job, s)
		}
		attempts[s[0].Attempt] = true
	}
	if len(attempts) != 3 {
		t.Errorf("job attempts %v", attempts)
	}
	// finish's script checks its workspace: the writer's code is there and
	// the read-only jobs' is not.
	if p.n("Summarize") != 1 || rec.Status != store.StatusSucceeded {
		t.Fatalf("record %+v", rec)
	}
	// The scope's result is every job's, and finish's prompt shows them.
	reqs := e.harness.Requests()
	last := reqs[len(reqs)-1].Prompt
	for _, s := range []string{"job fix: Fixed the bug.", "job lint: Two lint warnings.", "job review: The design holds."} {
		if !strings.Contains(last, s) {
			t.Errorf("finish's prompt lacks %q:\n%s", s, last)
		}
	}
	// One pull request: opened after plan's change, pushed after checks.
	if got := stageDeliveries(rec); !slices.Equal(got, []string{"plan draft-pr opened", "checks draft-pr pushed"}) {
		t.Errorf("deliveries %v", got)
	}
	if e.backend.Live() != 0 {
		t.Errorf("%d containers left", e.backend.Live())
	}
	for _, v := range e.backend.Volumes() {
		if !strings.Contains(v, "-home-") {
			t.Errorf("volume %s left behind", v)
		}
	}
	e.dumpStore("parallel", rec.ID, "1fan000000000000")
}

func TestParallelFailingJobCancelsTheOthers(t *testing.T) {
	e := parallelEnv(t, parallelBlueprint("fix", threeJobs, ""))
	scripts := parallelScripts()
	started := make(chan struct{})
	fix := scripts["Fix the bug"]
	fix.Block, fix.Started = true, started
	scripts["Fix the bug"] = fix
	review := scripts["Review the design"]
	review.Block = true
	scripts["Review the design"] = review
	scripts["Report lint"] = hfake.Script{WaitErr: errors.New("the linter crashed")}
	p := &prompts{scripts: scripts}
	p.hook = func(phrase string) {
		if phrase == "Report lint" {
			<-started // fail once fix's agent is running
		}
	}
	e.harness.Choose = p.choose
	rec, evs, err := e.run(TaskRequest{})
	if err == nil || rec.Status != store.StatusFailed || rec.Reason != ReasonParallelJob {
		t.Fatalf("%v %+v", err, rec)
	}
	if !strings.Contains(rec.Error, "stage lint, running in parallel scope checks, failed") || !strings.Contains(rec.Error, "the linter crashed") {
		t.Errorf("error %q", rec.Error)
	}
	f := failures(evs)
	if f["lint"] != ReasonAgent || f["fix"] != ReasonCancelled || f["checks"] != ReasonParallelJob {
		t.Errorf("failures %v", f)
	}
	if _, ok := jobStarts(evs)["finish"]; ok {
		t.Error("finish started after a failed job")
	}
	if e.backend.Live() != 0 {
		t.Errorf("%d containers left", e.backend.Live())
	}
}

func TestParallelNestedScopeJob(t *testing.T) {
	jobs := `        lint:
          worker: builder
          prompt: Report lint problems.
          x-fctl: {readOnly: true}
          to: audit
        audit:
          worker: auditor
          start:
            to: scan
          stages:
            scan:
              worker: auditor
              prompt: Scan the code.
              to: probe
            probe:
              worker: auditor
              prompt: Probe what scan found.
              to: end
          to: end
`
	e := parallelEnv(t, parallelBlueprint("lint", jobs, ""))
	scripts := parallelScripts()
	scripts["Summarize"] = hfake.Script{Commands: []string{"test -f scan.txt", "test -f probe.txt", "! test -f lint.txt"}, ResultJSON: `{"summary":"All checked."}`}
	p := &prompts{scripts: scripts}
	e.harness.Choose = p.choose
	rec, evs, err := e.run(TaskRequest{Deliver: "report"})
	if err != nil {
		t.Fatalf("%v; flow %v", err, flow(evs))
	}
	starts := jobStarts(evs)
	audit, scan, probe := starts["audit"][0], starts["scan"][0], starts["probe"][0]
	if !audit.Job || audit.Kind != events.KindScope || scan.Job || probe.Job || scan.Scope != "checks/audit" {
		t.Errorf("starts audit %+v scan %+v probe %+v", audit, scan, probe)
	}
	// probe starts from scan's bundle (its script checks for scan.txt), not
	// from the scope's starting point.
	if probe.From == scan.From || probe.From == "" {
		t.Errorf("probe from %q, scan from %q", probe.From, scan.From)
	}
	if p.n("Summarize") != 1 || rec.Status != store.StatusSucceeded {
		t.Fatalf("record %+v", rec)
	}
	var exits []string
	for _, ev := range evs {
		if ev.Type == events.ScopeExited {
			exits = append(exits, ev.Data.(events.ScopeData).Scope)
		}
	}
	if !slices.Equal(exits, []string{"checks/audit", "checks"}) {
		t.Errorf("scope exits %v", exits)
	}
}

func TestParallelGatesAfterJoin(t *testing.T) {
	gates := `        approve:
          prompt: Approve the combined results.
          outputs: approve or reject
`
	e := parallelEnv(t, parallelBlueprint("fix", threeJobs, gates))
	e.engine.Gates = approver{}
	e.harness.Choose = (&prompts{scripts: parallelScripts()}).choose
	_, evs, err := e.run(TaskRequest{Deliver: "report"})
	if err != nil {
		t.Fatalf("%v; flow %v", err, flow(evs))
	}
	fl := flow(evs)
	opened := slices.Index(fl, "opened approve")
	if opened < 0 || slices.Index(fl, "answered approve") != opened+1 {
		t.Fatalf("flow %v", fl)
	}
	for _, job := range []string{"finish fix", "finish lint", "finish review"} {
		if i := slices.Index(fl, job); i < 0 || i > opened {
			t.Errorf("%s at %d, gate opened at %d: %v", job, i, opened, fl)
		}
	}
	if i := slices.Index(fl, "start finish"); i < opened {
		t.Errorf("finish started at %d, before the gate at %d", i, opened)
	}
}

func TestParallelResumeKeepsFinishedJobs(t *testing.T) {
	e := parallelEnv(t, parallelBlueprint("fix", threeJobs, ""))
	scripts := parallelScripts()
	blocking := scripts["Fix the bug"]
	started := make(chan struct{})
	blocking.Block, blocking.Started = true, started
	var mu sync.Mutex
	block := true
	p := &prompts{scripts: scripts}
	e.harness.Choose = func(req harness.SessionRequest) hfake.Script {
		sc := p.choose(req)
		mu.Lock()
		defer mu.Unlock()
		if block && strings.Contains(req.Prompt, "Fix the bug") {
			block = false
			return blocking
		}
		return sc
	}
	// Ctrl-C once lint and review finished and fix's agent is running.
	sub := e.bus.Subscribe(events.SubscribeOptions{Buffer: 1024})
	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		finished := 0
		for ev := range sub.C() {
			if d, ok := ev.Data.(events.StageFinishedData); ok && (d.Stage == "lint" || d.Stage == "review") {
				if finished++; finished == 2 {
					<-started
					cancel()
					return
				}
			}
		}
	}()
	rec, err := e.engine.Run(ctx, TaskRequest{FactoryDir: e.dir, Task: "Make it work", TaskSource: "argument", Deliver: "report"})
	sub.Close()
	if err == nil || rec.Status != store.StatusCancelled {
		t.Fatalf("%v %+v", err, rec)
	}
	lint, review := p.n("Report lint"), p.n("Review the design")
	e.engine.Bus = events.NewBus()
	rec, err = e.engine.Resume(context.Background(), rec.ID, ResumeOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if rec.Status != store.StatusSucceeded {
		t.Fatalf("record %+v", rec)
	}
	// Only fix ran again; lint's and review's results were kept.
	if p.n("Report lint") != lint || p.n("Review the design") != review || p.n("Fix the bug") != 2 || p.n("Summarize") != 1 {
		t.Errorf("sessions %v", p.count)
	}
	evs, _ := e.store.Events(context.Background(), rec.ID, 0)
	fix := jobStarts(evs)["fix"]
	if len(fix) != 2 || fix[1].Restarts != fix[0].Attempt || fix[1].Visit != 1 || !fix[1].Job {
		t.Errorf("fix starts %+v", fix)
	}
	reqs := e.harness.Requests()
	if last := reqs[len(reqs)-1].Prompt; !strings.Contains(last, "job lint: Two lint warnings.") || !strings.Contains(last, "job fix: Fixed the bug.") {
		t.Errorf("finish's prompt:\n%s", last)
	}
}

func TestParallelJobsCountTowardVisitLimit(t *testing.T) {
	bp := strings.Replace(parallelBlueprint("fix", threeJobs, ""), "      to: finish\n", `      to:
        - stage: checks
          when: the checks found problems
        - stage: finish
          when: the checks passed
`, 1)
	e := parallelEnv(t, bp)
	e.engine.Router = func(llm.Completer, router.Config) router.Router {
		return fixedRouter{edges: map[string]string{"checks": "checks"}}
	}
	e.harness.Choose = (&prompts{scripts: parallelScripts()}).choose
	rec, evs, err := e.run(TaskRequest{Deliver: "report"})
	if err == nil || rec.Reason != walk.ReasonVisitLimit {
		t.Fatalf("%v %+v; flow %v", err, rec, flow(evs))
	}
	for _, job := range []string{"fix", "lint", "review"} {
		s := jobStarts(evs)[job]
		if n := spec.MaxStageVisitsDefault; len(s) != n || s[n-1].Visit != n {
			t.Errorf("%s starts %+v, want one per visit up to the default limit of %d", job, s, n)
		}
	}
}

func TestParallelCrashAtEveryEvent(t *testing.T) {
	setup := func(t *testing.T) (*env, TaskRequest) {
		e := parallelEnv(t, parallelBlueprint("fix", threeJobs, ""))
		e.harness.Choose = (&prompts{scripts: parallelScripts()}).choose
		return e, TaskRequest{FactoryDir: e.dir, Task: "Make it work", TaskSource: "argument"}
	}
	e, req := setup(t)
	want, wantEvs, _ := crashAndResume(t, e, req, 0)
	n := len(wantEvs)
	if testing.Short() {
		n = min(n, 30)
	}
	for limit := 1; limit <= n; limit++ {
		t.Run(fmt.Sprint(limit), func(t *testing.T) {
			t.Parallel()
			e, req := setup(t)
			got, evs, e := crashAndResume(t, e, req, limit)
			if got == nil {
				return
			}
			if got.Status != store.StatusSucceeded || got.Delivery.Outcome != want.Delivery.Outcome || len(e.forge.Created) != 1 {
				t.Fatalf("record %+v", got)
			}
			// Every job finished once in the end, and finish saw them all.
			fins := map[string]int{}
			for _, ev := range evs {
				if d, ok := ev.Data.(events.StageFinishedData); ok {
					fins[d.Stage]++
				}
			}
			for _, s := range []string{"plan", "fix", "lint", "review", "finish"} {
				if fins[s] != 1 {
					t.Fatalf("finished %v", fins)
				}
			}
			reqs := e.harness.Requests()
			if last := reqs[len(reqs)-1].Prompt; !strings.Contains(last, "job lint: Two lint warnings.") || !strings.Contains(last, "job fix: Fixed the bug.") {
				t.Fatalf("finish's prompt:\n%s", last)
			}
			for i, ev := range evs {
				if i > 0 && ev.Seq <= evs[i-1].Seq {
					t.Fatalf("event %d has seq %d after %d", i, ev.Seq, evs[i-1].Seq)
				}
			}
			e.noLeftovers()
		})
	}
}
