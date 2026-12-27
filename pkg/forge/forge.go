// Package forge talks to the code forge: GitHub, the only one fctl v1
// supports. It reads repositories and pull requests and opens pull requests.
// Pushing happens in a git helper container (pkg/workspace), but the rules
// for what may be pushed live here, in one place: never to the default
// branch, never a force-push, and update-pr only onto an open pull request
// whose head is in the same repository.
package forge

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strings"

	"github.com/ringmaster217/fctl/pkg/fault"
)

// Permissions is what the token may do on a repository.
type Permissions struct {
	Pull  bool `json:"pull"`
	Push  bool `json:"push"`
	Admin bool `json:"admin"`
}

// Repo is a repository as the forge reports it.
type Repo struct {
	Owner         string      `json:"owner"`
	Name          string      `json:"name"`
	DefaultBranch string      `json:"defaultBranch"`
	Private       bool        `json:"private"`
	Visibility    string      `json:"visibility"` // public, private or internal
	CloneURL      string      `json:"cloneUrl"`   // plain HTTPS, no credentials
	Permissions   Permissions `json:"permissions"`
}

// FullName returns "owner/name".
func (r Repo) FullName() string { return r.Owner + "/" + r.Name }

// PR is a pull request.
type PR struct {
	Number    int    `json:"number"`
	URL       string `json:"url"` // the HTML URL
	State     string `json:"state"`
	Draft     bool   `json:"draft"`
	Title     string `json:"title"`
	Body      string `json:"body"`
	BaseRef   string `json:"baseRef"`
	HeadRef   string `json:"headRef"`
	HeadSHA   string `json:"headSha"`
	HeadOwner string `json:"headOwner"` // owner of the head repository; "" when it was deleted
	HeadRepo  string `json:"headRepo"`
}

// NewPR describes a pull request to open.
type NewPR struct {
	Owner string
	Name  string
	Head  string // branch in the same repository
	Base  string
	Title string
	Body  string
	Draft bool
}

// Forge is the code forge API fctl uses.
type Forge interface {
	Issues
	// Repo returns the repository, its default branch, visibility and the
	// token's permissions.
	Repo(ctx context.Context, owner, name string) (Repo, error)
	// BranchSHA returns the commit a branch points at.
	BranchSHA(ctx context.Context, owner, name, branch string) (string, error)
	// PullRequest returns one pull request.
	PullRequest(ctx context.Context, owner, name string, number int) (PR, error)
	// OpenPullRequestFor returns the open pull request whose head is
	// branch in owner/name, if there is one.
	OpenPullRequestFor(ctx context.Context, owner, name, branch string) (PR, bool, error)
	// CreatePullRequest opens a pull request.
	CreatePullRequest(ctx context.Context, pr NewPR) (PR, error)
	// EditPullRequestBody replaces a pull request's body.
	EditPullRequestBody(ctx context.Context, owner, name string, number int, body string) error
	// CommentOnPullRequest adds a comment to a pull request.
	CommentOnPullRequest(ctx context.Context, owner, name string, number int, body string) error
}

// ErrGuard is wrapped by every guard-rail refusal.
var ErrGuard = errors.New("refused")

var branchRE = regexp.MustCompile(`^[A-Za-z0-9._/-]+$`)

// CheckPushBranch refuses a push to repo's default branch, to an empty or
// odd branch name, or to anything that is not a plain branch name.
func CheckPushBranch(repo Repo, branch string) error {
	switch {
	case branch == "":
		return fmt.Errorf("%w: no branch to push to %s", ErrGuard, repo.FullName())
	case repo.DefaultBranch == "":
		return fmt.Errorf("%w: the default branch of %s is unknown, so fctl cannot be sure the push avoids it", ErrGuard, repo.FullName())
	case branch == repo.DefaultBranch || branch == "refs/heads/"+repo.DefaultBranch:
		return fmt.Errorf("%w: fctl never pushes to %s's default branch (%s)", ErrGuard, repo.FullName(), repo.DefaultBranch)
	case strings.HasPrefix(branch, "+"), strings.HasPrefix(branch, "-"), strings.HasPrefix(branch, "refs/"),
		strings.Contains(branch, ".."), strings.HasSuffix(branch, "/"), strings.HasSuffix(branch, ".lock"),
		!branchRE.MatchString(branch):
		return fmt.Errorf("%w: %q is not a branch name fctl pushes to", ErrGuard, branch)
	}
	return nil
}

// Refspec returns the refspec that pushes src to branch on repo. It is never
// a force-push (no leading "+") and never targets the default branch.
func Refspec(repo Repo, src, branch string) (string, error) {
	if err := CheckPushBranch(repo, branch); err != nil {
		return "", err
	}
	if src == "" || strings.HasPrefix(src, "+") || strings.ContainsAny(src, " :\t\n") {
		return "", fmt.Errorf("%w: bad push source %q", ErrGuard, src)
	}
	return src + ":refs/heads/" + branch, nil
}

// CheckUpdatePR refuses update-pr onto a pull request that is not open or
// whose head branch lives in another repository (a fork), which fctl's token
// should not push to.
func CheckUpdatePR(repo Repo, pr PR) error {
	if pr.State != "open" {
		return fmt.Errorf("%w: %s#%d is %s; update-pr needs an open pull request", ErrGuard, repo.FullName(), pr.Number, pr.State)
	}
	if !strings.EqualFold(pr.HeadOwner, repo.Owner) || !strings.EqualFold(pr.HeadRepo, repo.Name) {
		head := pr.HeadOwner + "/" + pr.HeadRepo
		if pr.HeadOwner == "" {
			head = "a deleted repository"
		}
		return fmt.Errorf("%w: the head of %s#%d is in %s, not %s; fctl does not push to forks", ErrGuard, repo.FullName(), pr.Number, head, repo.FullName())
	}
	return CheckPushBranch(repo, pr.HeadRef)
}

// CheckAccess reports an error naming the missing permission when the token
// cannot read repo, or cannot push to it and push is needed.
func CheckAccess(repo Repo, push bool) error {
	if !repo.Permissions.Pull {
		return fault.New(fault.GitHubForbidden, "Give the token Contents: read on "+repo.FullName()+", then check with `fctl auth check`.",
			fmt.Errorf("the GitHub token cannot read %s", repo.FullName()))
	}
	if push && !repo.Permissions.Push {
		return fault.New(fault.GitHubForbidden, "Give the token Contents: write and Pull requests: write on "+repo.FullName()+", then check with `fctl auth check`.",
			fmt.Errorf("the GitHub token cannot push to %s", repo.FullName()))
	}
	return nil
}
