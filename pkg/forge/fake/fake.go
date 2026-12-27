// Package fake is an in-memory forge.Forge for tests.
package fake

import (
	"context"
	"fmt"
	"strings"
	"sync"

	"github.com/ringmaster217/fctl/pkg/forge"
)

// Forge holds repositories and pull requests in memory.
type Forge struct {
	mu    sync.Mutex
	repos map[string]forge.Repo
	prs   map[string][]forge.PR // by owner/name
	// Branches maps "owner/name branch" to a SHA, for BranchSHA.
	Branches map[string]string
	// CreateErr, when set, fails CreatePullRequest.
	CreateErr error
	// EditErr, when set, fails EditPullRequestBody.
	EditErr error
	// Created lists every pull request opened, in order.
	Created []forge.NewPR
	// Edits lists every body edit as "owner/name#n".
	Edits []string
	// Comments lists every pull request comment, in order.
	Comments []Comment
	// CommentErr, when set, fails CommentOnPullRequest.
	CommentErr error
	// IssueErr, when set, fails the issue methods.
	IssueErr error
	is       issues
	// BaseURL is used to build pull request URLs; "https://github.com" when empty.
	BaseURL string
}

// New returns a forge holding repos.
func New(repos ...forge.Repo) *Forge {
	f := &Forge{repos: map[string]forge.Repo{}, prs: map[string][]forge.PR{}, Branches: map[string]string{}}
	for _, r := range repos {
		f.AddRepo(r)
	}
	return f
}

// Repo returns a pushable private repository with default branch main, for
// tests that do not care about the details.
func Repo(owner, name string) forge.Repo {
	return forge.Repo{
		Owner: owner, Name: name, DefaultBranch: "main", Private: true, Visibility: "private",
		CloneURL:    "https://github.com/" + owner + "/" + name + ".git",
		Permissions: forge.Permissions{Pull: true, Push: true},
	}
}

func key(owner, name string) string { return strings.ToLower(owner + "/" + name) }

// AddRepo adds or replaces a repository.
func (f *Forge) AddRepo(r forge.Repo) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.repos[key(r.Owner, r.Name)] = r
}

// AddPR adds an existing pull request to owner/name and returns it with its
// number and URL filled in when they were zero.
func (f *Forge) AddPR(owner, name string, pr forge.PR) forge.PR {
	f.mu.Lock()
	defer f.mu.Unlock()
	k := key(owner, name)
	if pr.Number == 0 {
		pr.Number = len(f.prs[k]) + 1
	}
	if pr.URL == "" {
		pr.URL = f.url(owner, name, pr.Number)
	}
	f.prs[k] = append(f.prs[k], pr)
	return pr
}

// PRs returns owner/name's pull requests.
func (f *Forge) PRs(owner, name string) []forge.PR {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]forge.PR(nil), f.prs[key(owner, name)]...)
}

func (f *Forge) url(owner, name string, n int) string {
	base := f.BaseURL
	if base == "" {
		base = "https://github.com"
	}
	return fmt.Sprintf("%s/%s/%s/pull/%d", base, owner, name, n)
}

func notFound(what string) error {
	return fmt.Errorf("GitHub returned 404 Not Found for %s", what)
}

// Repo implements forge.Forge.
func (f *Forge) Repo(_ context.Context, owner, name string) (forge.Repo, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	r, ok := f.repos[key(owner, name)]
	if !ok {
		return forge.Repo{}, notFound(owner + "/" + name)
	}
	return r, nil
}

// BranchSHA implements forge.Forge.
func (f *Forge) BranchSHA(_ context.Context, owner, name, branch string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	sha, ok := f.Branches[key(owner, name)+" "+branch]
	if !ok {
		return "", notFound(owner + "/" + name + " branch " + branch)
	}
	return sha, nil
}

// PullRequest implements forge.Forge.
func (f *Forge) PullRequest(_ context.Context, owner, name string, number int) (forge.PR, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, pr := range f.prs[key(owner, name)] {
		if pr.Number == number {
			return pr, nil
		}
	}
	return forge.PR{}, notFound(fmt.Sprintf("%s/%s#%d", owner, name, number))
}

// OpenPullRequestFor implements forge.Forge.
func (f *Forge) OpenPullRequestFor(_ context.Context, owner, name, branch string) (forge.PR, bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, pr := range f.prs[key(owner, name)] {
		if pr.State == "open" && pr.HeadRef == branch && strings.EqualFold(pr.HeadOwner, owner) {
			return pr, true, nil
		}
	}
	return forge.PR{}, false, nil
}

// CreatePullRequest implements forge.Forge.
func (f *Forge) CreatePullRequest(_ context.Context, n forge.NewPR) (forge.PR, error) {
	f.mu.Lock()
	if f.CreateErr != nil {
		err := f.CreateErr
		f.mu.Unlock()
		return forge.PR{}, err
	}
	if _, ok := f.repos[key(n.Owner, n.Name)]; !ok {
		f.mu.Unlock()
		return forge.PR{}, notFound(n.Owner + "/" + n.Name)
	}
	f.Created = append(f.Created, n)
	f.mu.Unlock()
	return f.AddPR(n.Owner, n.Name, forge.PR{
		State: "open", Draft: n.Draft, Title: n.Title, Body: n.Body,
		BaseRef: n.Base, HeadRef: n.Head, HeadOwner: n.Owner, HeadRepo: n.Name,
	}), nil
}

// Comment is a pull request comment.
type Comment struct {
	PR   string // owner/name#n
	Body string
}

// CommentOnPullRequest implements forge.Forge.
func (f *Forge) CommentOnPullRequest(_ context.Context, owner, name string, number int, body string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.CommentErr != nil {
		return f.CommentErr
	}
	for _, pr := range f.prs[key(owner, name)] {
		if pr.Number == number {
			f.Comments = append(f.Comments, Comment{PR: fmt.Sprintf("%s/%s#%d", owner, name, number), Body: body})
			return nil
		}
	}
	return notFound(fmt.Sprintf("%s/%s#%d", owner, name, number))
}

// EditPullRequestBody implements forge.Forge.
func (f *Forge) EditPullRequestBody(_ context.Context, owner, name string, number int, body string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.EditErr != nil {
		return f.EditErr
	}
	prs := f.prs[key(owner, name)]
	for i := range prs {
		if prs[i].Number == number {
			prs[i].Body = body
			f.Edits = append(f.Edits, fmt.Sprintf("%s/%s#%d", owner, name, number))
			return nil
		}
	}
	return notFound(fmt.Sprintf("%s/%s#%d", owner, name, number))
}

var _ forge.Forge = (*Forge)(nil)
