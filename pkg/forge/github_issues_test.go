package forge

import (
	"context"
	"testing"
)

func TestListIssues(t *testing.T) {
	g, _ := server(t, map[string]route{"GET /repos/acme/widget/issues": {200, "issues.json"}})
	is, err := g.ListIssues(context.Background(), "acme", "widget", "fctl")
	if err != nil {
		t.Fatal(err)
	}
	if len(is) != 1 || is[0].Number != 3 || is[0].Author != "octo" || is[0].Labels[0] != "fctl" || is[0].BlockedBy != 1 {
		t.Errorf("got %+v", is)
	}
}

func TestCanWrite(t *testing.T) {
	for file, want := range map[string]bool{"permission-write.json": true, "permission-read.json": false} {
		g, _ := server(t, map[string]route{"GET /repos/acme/widget/collaborators/octo/permission": {200, file}})
		got, err := g.CanWrite(context.Background(), "acme", "widget", "octo")
		if err != nil || got != want {
			t.Errorf("%s: %v, %v", file, got, err)
		}
	}
}

func TestRemoveMissingLabel(t *testing.T) {
	g, _ := server(t, map[string]route{"DELETE /repos/acme/widget/issues/3/labels/fctl:failed": {404, "issue-404.json"}})
	if err := g.RemoveLabel(context.Background(), "acme", "widget", 3, "fctl:failed"); err != nil {
		t.Error(err)
	}
}
