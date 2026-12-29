package forge

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"

	"github.com/google/go-github/v93/github"
)

const (
	issuesRead  = "Issues: read"
	issuesWrite = "Issues: write"
)

func toIssue(owner, name string, i *github.Issue) Issue {
	out := Issue{
		Owner: owner, Name: name, Number: i.GetNumber(), URL: i.GetHTMLURL(), State: i.GetState(),
		Title: i.GetTitle(), Body: i.GetBody(), Author: i.GetUser().GetLogin(),
		CreatedAt: i.GetCreatedAt().Time, PullRequest: i.IsPullRequest(),
		BlockedBy: i.GetIssueDependenciesSummary().GetBlockedBy(),
	}
	for _, l := range i.Labels {
		out.Labels = append(out.Labels, l.GetName())
	}
	return out
}

// ListIssues implements Issues.
func (g *GitHub) ListIssues(ctx context.Context, owner, name, label string) ([]Issue, error) {
	opts := &github.IssueListByRepoOptions{State: "open", Labels: []string{label}, Sort: "created", Direction: "asc",
		ListOptions: github.ListOptions{PerPage: 100}}
	var out []Issue
	for {
		is, resp, err := g.c.Issues.ListByRepo(ctx, owner, name, opts)
		if err != nil {
			return nil, APIError(err, owner+"/"+name, "list issues of", issuesRead)
		}
		for _, i := range is {
			if !i.IsPullRequest() {
				out = append(out, toIssue(owner, name, i))
			}
		}
		if resp.NextPage == 0 {
			return out, nil
		}
		opts.ListOptions.Page = resp.NextPage
	}
}

// Issue implements Issues.
func (g *GitHub) Issue(ctx context.Context, owner, name string, number int) (Issue, error) {
	i, _, err := g.c.Issues.Get(ctx, owner, name, number)
	if err != nil {
		return Issue{}, APIError(err, owner+"/"+name, fmt.Sprintf("read issue #%d of", number), issuesRead)
	}
	return toIssue(owner, name, i), nil
}

// IssueComments implements Issues.
func (g *GitHub) IssueComments(ctx context.Context, owner, name string, number int) ([]IssueComment, error) {
	opts := &github.IssueListCommentsOptions{ListOptions: github.ListOptions{PerPage: 100}}
	var out []IssueComment
	for {
		cs, resp, err := g.c.Issues.ListComments(ctx, owner, name, number, opts)
		if err != nil {
			return nil, APIError(err, owner+"/"+name, fmt.Sprintf("read the comments of issue #%d of", number), issuesRead)
		}
		for _, c := range cs {
			out = append(out, IssueComment{ID: c.GetID(), Author: c.GetUser().GetLogin(), Body: c.GetBody(), CreatedAt: c.GetCreatedAt().Time})
		}
		if resp.NextPage == 0 {
			slices.SortStableFunc(out, func(a, b IssueComment) int { return a.CreatedAt.Compare(b.CreatedAt) })
			return out, nil
		}
		opts.Page = resp.NextPage
	}
}

// CreateIssueComment implements Issues.
func (g *GitHub) CreateIssueComment(ctx context.Context, owner, name string, number int, body string) error {
	_, _, err := g.c.Issues.CreateComment(ctx, owner, name, number, github.IssueCommentRequest{Body: body})
	if err != nil {
		return APIError(err, owner+"/"+name, fmt.Sprintf("comment on issue #%d of", number), issuesWrite)
	}
	return nil
}

// AddLabels implements Issues.
func (g *GitHub) AddLabels(ctx context.Context, owner, name string, number int, labels ...string) error {
	_, _, err := g.c.Issues.AddLabelsToIssue(ctx, owner, name, number, labels)
	if err != nil {
		return APIError(err, owner+"/"+name, fmt.Sprintf("label issue #%d of", number), issuesWrite)
	}
	return nil
}

// RemoveLabel implements Issues.
func (g *GitHub) RemoveLabel(ctx context.Context, owner, name string, number int, label string) error {
	_, err := g.c.Issues.RemoveLabelForIssue(ctx, owner, name, number, label)
	if err != nil && !isNotFound(err) {
		return APIError(err, owner+"/"+name, fmt.Sprintf("remove a label from issue #%d of", number), issuesWrite)
	}
	return nil
}

// CanWrite implements Issues.
func (g *GitHub) CanWrite(ctx context.Context, owner, name, user string) (bool, error) {
	p, _, err := g.c.Repositories.GetPermissionLevel(ctx, owner, name, user)
	if err != nil {
		if isNotFound(err) {
			return false, nil
		}
		return false, APIError(err, owner+"/"+name, "read "+user+"'s access to", "Metadata: read")
	}
	// GitHub reports maintain as write and triage as read.
	return p.GetPermission() == "admin" || p.GetPermission() == "write", nil
}

func isNotFound(err error) bool {
	var er *github.ErrorResponse
	return errors.As(err, &er) && er.Response != nil && er.Response.StatusCode == http.StatusNotFound
}
