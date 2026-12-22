package engine

import (
	"slices"
	"strings"
	"testing"

	"github.com/ringmaster217/fctl/pkg/events"
	"github.com/ringmaster217/fctl/pkg/harness"
	hfake "github.com/ringmaster217/fctl/pkg/harness/fake"
	"github.com/ringmaster217/fctl/pkg/store"
)

// pipeline is a blueprint of stages in a row, each written as
// "name" or "name: <x-fctl flow mapping>".
func pipeline(stages ...string) string {
	var b strings.Builder
	b.WriteString("blueprint:\n  worker: foreman\n  start:\n    to: ")
	name := func(s string) string { n, _, _ := strings.Cut(s, ":"); return n }
	b.WriteString(name(stages[0]) + "\n  stages:\n")
	for i, s := range stages {
		n, x, _ := strings.Cut(s, ":")
		next := "end"
		if i+1 < len(stages) {
			next = name(stages[i+1])
		}
		b.WriteString("    " + n + ":\n      worker: foreman\n      prompt: Do the " + n + " stage.\n      to: " + next + "\n")
		if x = strings.TrimSpace(x); x != "" {
			b.WriteString("      x-fctl: " + x + "\n")
		}
	}
	return b.String()
}

// writes is a stage script that writes a file and reports.
func writes(file, summary string) hfake.Script {
	return hfake.Script{Files: []hfake.File{{Path: file, Content: file + "\n"}}, ResultJSON: `{"summary":"` + summary + `"}`, Result: harness.Result{SessionID: "s-" + file, Turns: 3,
		Usage: events.Usage{InputTokens: 8_000, OutputTokens: 900, CacheReadTokens: 20_000, CostUSD: 0.0375}}}
}

func deliveryEnv(t *testing.T, bp string, scripts ...hfake.Script) *env {
	t.Helper()
	e := newEnv(t, map[string]string{"factory.yaml": factoryYAML + bp})
	e.harness.Scripts = scripts
	return e
}

func stageDeliveries(rec *store.Run) []string {
	var out []string
	for _, d := range rec.Deliveries {
		out = append(out, d.Stage+" "+d.Mode+" "+d.Delivery.Outcome)
	}
	return out
}

// lastHead is the run's latest commit in the widget repository.
func lastHead(evs []events.Event) string {
	head := ""
	for _, ev := range evs {
		if d, ok := ev.Data.(events.StageFinishedData); ok && d.Heads["widget"] != "" {
			head = d.Heads["widget"]
		}
	}
	return head
}

func TestReportStageThenDraftPR(t *testing.T) {
	e := deliveryEnv(t, pipeline("spec: { delivery: report }", "build"), writes("spec.md", "Wrote the spec."), writes("main.go", "Built it."))
	rec, evs, err := e.run(TaskRequest{})
	if err != nil {
		t.Fatal(err)
	}
	if got := stageDeliveries(rec); !slices.Equal(got, []string{"build draft-pr opened"}) {
		t.Fatalf("deliveries %v", got)
	}
	// One pull request with both stages' commits.
	if len(e.forge.Created) != 1 || !strings.Contains(e.forge.Created[0].Body, "Built it.") {
		t.Fatalf("created %+v", e.forge.Created)
	}
	if got := e.remote.SHA("refs/heads/" + rec.Bases[0].Work); got != lastHead(evs) || got == "" {
		t.Fatalf("pushed %s, last head %s", got, lastHead(evs))
	}
	if rec.Delivery.Outcome != "opened" || strings.Contains(rec.Delivery.Note, "never delivered") {
		t.Fatalf("delivery %+v", rec.Delivery)
	}
	e.noLeftovers()
}

func TestTwoPRStagesPushToOnePR(t *testing.T) {
	e := deliveryEnv(t, pipeline("build", "review"), writes("main.go", "Built it."), writes("fix.go", "Fixed the review findings."))
	rec, evs, err := e.run(TaskRequest{})
	if err != nil {
		t.Fatal(err)
	}
	if got := stageDeliveries(rec); !slices.Equal(got, []string{"build draft-pr opened", "review draft-pr pushed"}) {
		t.Fatalf("deliveries %v", got)
	}
	if len(e.forge.Created) != 1 {
		t.Fatalf("opened %d pull requests", len(e.forge.Created))
	}
	if len(e.forge.Comments) != 1 || !strings.Contains(e.forge.Comments[0].Body, "Stage `review` pushed more commits") ||
		!strings.Contains(e.forge.Comments[0].Body, "Fixed the review findings.") {
		t.Fatalf("comments %+v", e.forge.Comments)
	}
	if got := e.remote.SHA("refs/heads/" + rec.Bases[0].Work); got != lastHead(evs) {
		t.Fatalf("branch at %s, want %s", got, lastHead(evs))
	}
	if len(rec.Delivery.PRs) != 1 || rec.Delivery.PRs[0] != rec.Deliveries[0].Delivery.PRs[0] {
		t.Fatalf("delivery %+v", rec.Delivery)
	}
	// The second stage's prompt saw the first delivery.
	if p := e.harness.Requests()[1].Prompt; !strings.Contains(p, rec.Delivery.PRs[0]) {
		t.Errorf("review prompt lacks the pull request:\n%s", p)
	}
}

func TestReadOnlyStageDeliversNothing(t *testing.T) {
	e := deliveryEnv(t, pipeline("build", "check: { readOnly: true }"), writes("main.go", "Built it."), writes("notes.txt", "Checked."))
	rec, _, err := e.run(TaskRequest{})
	if err != nil {
		t.Fatal(err)
	}
	if got := stageDeliveries(rec); !slices.Equal(got, []string{"build draft-pr opened"}) {
		t.Fatalf("deliveries %v", got)
	}
	if len(e.forge.Comments) != 0 {
		t.Fatalf("comments %+v", e.forge.Comments)
	}
}

func TestUndeliveredChanges(t *testing.T) {
	e := deliveryEnv(t, pipeline("build", "polish: { delivery: report }"), writes("main.go", "Built it."), writes("style.go", "Polished."))
	rec, _, err := e.run(TaskRequest{})
	if err != nil {
		t.Fatal(err)
	}
	if got := stageDeliveries(rec); !slices.Equal(got, []string{"build draft-pr opened"}) {
		t.Fatalf("deliveries %v", got)
	}
	if !strings.Contains(rec.Delivery.Note, "never delivered") || rec.Status != store.StatusSucceeded {
		t.Fatalf("delivery %+v", rec.Delivery)
	}
}

func TestFlagOverridesEveryStage(t *testing.T) {
	e := deliveryEnv(t, pipeline("build: { delivery: draft-pr }", "review: { delivery: pr }"), writes("main.go", "Built it."), writes("fix.go", "Reviewed."))
	rec, _, err := e.run(TaskRequest{Deliver: "report"})
	if err != nil {
		t.Fatal(err)
	}
	if len(e.forge.Created) != 0 {
		t.Fatalf("opened %+v", e.forge.Created)
	}
	// Nothing delivered code: the run closes with a report.
	if got := stageDeliveries(rec); !slices.Equal(got, []string{"review report reported"}) || rec.Delivery.Report != "Reviewed." {
		t.Fatalf("deliveries %v, delivery %+v", got, rec.Delivery)
	}
	// And a stage's own mode wins over the worker's and the factory's.
	e = deliveryEnv(t, pipeline("build: { delivery: report }"), writes("main.go", "Built it."))
	rec, _, err = e.run(TaskRequest{})
	if err != nil || len(e.forge.Created) != 0 || rec.Delivery.Outcome != "reported" || !strings.Contains(rec.Delivery.Note, "never delivered") {
		t.Fatalf("%v %+v", err, rec.Delivery)
	}
}

func TestNoChangesAnywhereEndsAsReport(t *testing.T) {
	quiet := hfake.Script{ResultJSON: `{"summary":"Nothing to change."}`}
	e := deliveryEnv(t, pipeline("build", "review"), quiet, quiet)
	rec, _, err := e.run(TaskRequest{})
	if err != nil {
		t.Fatal(err)
	}
	if rec.Delivery.Outcome != "skipped: no changes" || rec.Delivery.Report != "Nothing to change." || len(e.forge.Created) != 0 {
		t.Fatalf("delivery %+v", rec.Delivery)
	}
}
