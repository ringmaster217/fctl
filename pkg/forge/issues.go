package forge

import (
	"context"
	"time"
)

// Issue is a GitHub issue.
type Issue struct {
	Owner     string    `json:"owner"`
	Name      string    `json:"name"`
	Number    int       `json:"number"`
	URL       string    `json:"url"` // the HTML URL
	State     string    `json:"state"`
	Title     string    `json:"title"`
	Body      string    `json:"body"`
	Author    string    `json:"author"` // login
	Labels    []string  `json:"labels,omitempty"`
	CreatedAt time.Time `json:"createdAt"`
	// PullRequest marks a number that is a pull request, which GitHub's
	// issues API also returns.
	PullRequest bool `json:"pullRequest,omitempty"`
	// BlockedBy is how many open issues block this one (GitHub's issue
	// dependencies). Closed blockers are not counted.
	BlockedBy int `json:"blockedBy,omitempty"`
}

// IssueComment is one comment on an issue.
type IssueComment struct {
	ID        int64     `json:"id"`
	Author    string    `json:"author"` // login
	Body      string    `json:"body"`
	CreatedAt time.Time `json:"createdAt"`
}

// Issues is the part of the forge the issue backlog uses.
type Issues interface {
	// ListIssues returns the open issues (not pull requests) that carry
	// label, oldest first.
	ListIssues(ctx context.Context, owner, name, label string) ([]Issue, error)
	// Issue returns one issue.
	Issue(ctx context.Context, owner, name string, number int) (Issue, error)
	// IssueComments returns an issue's comments, oldest first.
	IssueComments(ctx context.Context, owner, name string, number int) ([]IssueComment, error)
	// CreateIssueComment adds a comment to an issue.
	CreateIssueComment(ctx context.Context, owner, name string, number int, body string) error
	// AddLabels adds labels to an issue, creating any the repository lacks.
	AddLabels(ctx context.Context, owner, name string, number int, labels ...string) error
	// RemoveLabel removes a label from an issue; one it does not have is
	// not an error.
	RemoveLabel(ctx context.Context, owner, name string, number int, label string) error
	// CanWrite reports whether user has write access or higher on the
	// repository.
	CanWrite(ctx context.Context, owner, name, user string) (bool, error)
}
