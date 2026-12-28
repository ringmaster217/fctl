package engine

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/ringmaster217/fctl/pkg/backlog"
	"github.com/ringmaster217/fctl/pkg/forge"
	"github.com/ringmaster217/fctl/pkg/router"
	"github.com/ringmaster217/fctl/pkg/store"
)

// addIssue adds a labelled issue to acme/name and returns its reference.
func (e *env) addIssue(name string) *store.IssueRef {
	i := e.forge.AddIssue("acme", name, forge.Issue{Title: "Fix the test", Labels: []string{"fctl"}})
	return &store.IssueRef{Owner: "acme", Name: name, Number: i.Number, URL: i.URL}
}

func (e *env) issue(ref *store.IssueRef) (labels []string, comments string) {
	e.t.Helper()
	i, err := e.forge.Issue(context.Background(), ref.Owner, ref.Name, ref.Number)
	if err != nil {
		e.t.Fatal(err)
	}
	cs, _ := e.forge.IssueComments(context.Background(), ref.Owner, ref.Name, ref.Number)
	var all []string
	for _, c := range cs {
		all = append(all, c.Body)
	}
	return i.Labels, strings.Join(all, "\n")
}

func TestIssueRun(t *testing.T) {
	e := newEnv(t, nil)
	e.harness.Script = fix()
	ref := e.addIssue("widget")
	rec, evs, err := e.run(TaskRequest{Issue: ref})
	if err != nil {
		t.Fatal(err)
	}
	if rec.Issue == nil || rec.Issue.Label != "fctl" {
		t.Fatalf("record issue %+v", rec.Issue)
	}
	labels, comments := e.issue(ref)
	if !slices.Equal(labels, []string{"fctl", "fctl:done"}) {
		t.Errorf("labels %v", labels)
	}
	if !strings.Contains(comments, "started run") || len(rec.Delivery.PRs) != 1 || !strings.Contains(comments, rec.Delivery.PRs[0]) {
		t.Errorf("comments:\n%s", comments)
	}
	if len(e.forge.Created) != 1 || !strings.Contains(e.forge.Created[0].Body, "Closes acme/widget#1") {
		t.Errorf("pull requests %+v", e.forge.Created)
	}
	if !slices.Contains(types(evs), "issue.updated") {
		t.Error("no issue.updated event")
	}
}

func TestIssueClaimFailure(t *testing.T) {
	e := newEnv(t, nil)
	ref := e.addIssue("widget")
	e.forge.IssueErr = errors.New("403")
	rec, _, err := e.run(TaskRequest{Issue: ref})
	if rec != nil || err == nil || !strings.Contains(err.Error(), "claiming issue acme/widget#1") {
		t.Fatalf("%+v %v", rec, err)
	}
	if runs, _ := e.store.ListRuns(context.Background(), store.ListOptions{}); len(runs) != 0 {
		t.Errorf("recorded %d runs", len(runs))
	}
	e.noLeftovers()
}

func TestIssueRefused(t *testing.T) {
	e := newEnv(t, nil)
	ref := e.addIssue("other")
	if _, _, err := e.run(TaskRequest{Issue: ref}); !errors.Is(err, ErrUsage) {
		t.Errorf("undeclared repository: %v", err)
	}
	if _, _, err := e.run(TaskRequest{Issue: e.addIssue("widget"), Deliver: "update-pr", PR: "1"}); !errors.Is(err, ErrUsage) {
		t.Errorf("update-pr: %v", err)
	}
}

func TestIssueFailureAndSecretMasking(t *testing.T) {
	e := newEnv(t, nil)
	s := fix()
	s.ResultJSON = `{"summary":"the token is ghp_testtoken"}`
	e.harness.Script = s
	ref := e.addIssue("widget")
	if _, _, err := e.run(TaskRequest{Issue: ref, Deliver: "report"}); err != nil {
		t.Fatal(err)
	}
	if _, comments := e.issue(ref); strings.Contains(comments, "ghp_testtoken") || !strings.Contains(comments, "the token is") {
		t.Errorf("comments:\n%s", comments)
	}

	ref = e.addIssue("widget")
	e.forge.CreateErr = errors.New("boom")
	e.harness.Script = fix()
	if _, _, err := e.run(TaskRequest{Issue: ref}); err == nil {
		t.Fatal("run succeeded")
	}
	labels, comments := e.issue(ref)
	if !slices.Equal(labels, []string{"fctl", "fctl:failed"}) || !strings.Contains(comments, "delivery-failed") {
		t.Errorf("labels %v\n%s", labels, comments)
	}
}

func TestIssueGateAndCancel(t *testing.T) {
	ctx := context.Background()
	rt := &router.Fake{Gates: map[string][]bool{"schema": {true}}}
	e := gatedEnv(t, rt, nil)
	e.harness.Scripts = append(e.harness.Scripts, stage("Adds a column.", "s1"))
	ref := e.addIssue("widget")
	rec, _, err := e.run(TaskRequest{Issue: ref, Deliver: "report"})
	if !errors.Is(err, ErrPaused) {
		t.Fatal(err)
	}
	labels, comments := e.issue(ref)
	if !slices.Equal(labels, []string{"fctl", "fctl:waiting"}) || !strings.Contains(comments, "gate run="+rec.ID+" gate=schema") {
		t.Fatalf("labels %v\n%s", labels, comments)
	}
	for _, want := range []string{"**fctl** · worker `foreman` (`claude-sonnet-5-5`) · run `" + rec.ID,
		"**fctl** · stage `spec` · worker `foreman` (`claude-sonnet-5-5`) · run `" + rec.ID} {
		if !strings.Contains(comments, want) {
			t.Errorf("no header %q:\n%s", want, comments)
		}
	}
	if _, err := e.engine.Cancel(ctx, rec.ID); err != nil {
		t.Fatal(err)
	}
	labels, comments = e.issue(ref)
	if !slices.Equal(labels, []string{"fctl", "fctl:failed"}) || !strings.Contains(comments, ReasonCancelledByUser) {
		t.Errorf("labels %v\n%s", labels, comments)
	}
	if got := backlog.StatusOf("fctl", labels); got != backlog.Failed {
		t.Errorf("status %s", got)
	}
}

func TestIssueInDeferredRepository(t *testing.T) {
	yaml := strings.Replace(factoryYAML, "    name: widget\n", "    name: widget\n  - owner: acme\n    name: api\n    deferred: true\n", 1)
	e := newEnv(t, map[string]string{"factory.yaml": yaml})
	e.forge.AddRepo(forge.Repo{Owner: "acme", Name: "api", DefaultBranch: "main", Permissions: forge.Permissions{Pull: true, Push: true}})
	s := fix()
	e.harness.Script = s
	rec, _, err := e.run(TaskRequest{Issue: e.addIssue("api"), Deliver: "report"})
	if err != nil {
		t.Fatal(err)
	}
	var cloned []string
	for _, b := range rec.Bases {
		cloned = append(cloned, b.Repo)
	}
	if !slices.Contains(cloned, "acme/api") {
		t.Errorf("cloned %v", cloned)
	}
}
