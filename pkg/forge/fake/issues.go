package fake

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/ringmaster217/fctl/pkg/forge"
)

// Login is who the fake's token belongs to: the author of the comments
// fctl writes. It has write access to every repository.
const Login = "fctl-user"

type issues struct {
	byRepo   map[string][]forge.Issue
	comments map[string][]forge.IssueComment // by owner/name#n
	writers  map[string]bool
	nextID   int64
}

func issueKey(owner, name string, n int) string { return fmt.Sprintf("%s#%d", key(owner, name), n) }

// AddIssue adds an issue and returns it with its number, URL, state and
// creation time filled in when they were zero.
func (f *Forge) AddIssue(owner, name string, i forge.Issue) forge.Issue {
	f.mu.Lock()
	defer f.mu.Unlock()
	k := key(owner, name)
	if f.is.byRepo == nil {
		f.is.byRepo = map[string][]forge.Issue{}
	}
	i.Owner, i.Name = owner, name
	if i.Number == 0 {
		i.Number = len(f.is.byRepo[k]) + 1
	}
	if i.URL == "" {
		i.URL = fmt.Sprintf("https://github.com/%s/%s/issues/%d", owner, name, i.Number)
	}
	if i.State == "" {
		i.State = "open"
	}
	if i.CreatedAt.IsZero() {
		i.CreatedAt = time.Date(2026, 1, 1, 0, i.Number, 0, 0, time.UTC)
	}
	f.is.byRepo[k] = append(f.is.byRepo[k], i)
	return i
}

// SetBlockedBy sets how many open issues block an issue.
func (f *Forge) SetBlockedBy(owner, name string, n, blockers int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if i, err := f.find(owner, name, n); err == nil {
		i.BlockedBy = blockers
	}
}

// AllowWrite gives users write access.
func (f *Forge) AllowWrite(users ...string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.is.writers == nil {
		f.is.writers = map[string]bool{}
	}
	for _, u := range users {
		f.is.writers[strings.ToLower(u)] = true
	}
}

// AddComment adds a comment by author to an issue.
func (f *Forge) AddComment(owner, name string, n int, author, body string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.addComment(owner, name, n, author, body)
}

func (f *Forge) addComment(owner, name string, n int, author, body string) {
	if f.is.comments == nil {
		f.is.comments = map[string][]forge.IssueComment{}
	}
	f.is.nextID++
	k := issueKey(owner, name, n)
	f.is.comments[k] = append(f.is.comments[k], forge.IssueComment{ID: f.is.nextID, Author: author, Body: body,
		CreatedAt: time.Date(2026, 2, 1, 0, 0, int(f.is.nextID), 0, time.UTC)})
}

func (f *Forge) find(owner, name string, n int) (*forge.Issue, error) {
	is := f.is.byRepo[key(owner, name)]
	for i := range is {
		if is[i].Number == n {
			return &is[i], nil
		}
	}
	return nil, fmt.Errorf("no issue %s/%s#%d", owner, name, n)
}

// ListIssues implements forge.Issues.
func (f *Forge) ListIssues(_ context.Context, owner, name, label string) ([]forge.Issue, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.IssueErr != nil {
		return nil, f.IssueErr
	}
	var out []forge.Issue
	for _, i := range f.is.byRepo[key(owner, name)] {
		if i.State == "open" && !i.PullRequest && slices.Contains(i.Labels, label) {
			i.Labels = slices.Clone(i.Labels)
			out = append(out, i)
		}
	}
	return out, nil
}

// Issue implements forge.Issues.
func (f *Forge) Issue(_ context.Context, owner, name string, n int) (forge.Issue, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.IssueErr != nil {
		return forge.Issue{}, f.IssueErr
	}
	i, err := f.find(owner, name, n)
	if err != nil {
		return forge.Issue{}, err
	}
	out := *i
	out.Labels = slices.Clone(i.Labels)
	return out, nil
}

// IssueComments implements forge.Issues.
func (f *Forge) IssueComments(_ context.Context, owner, name string, n int) ([]forge.IssueComment, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.is.comments[issueKey(owner, name, n)]), f.IssueErr
}

// CreateIssueComment implements forge.Issues.
func (f *Forge) CreateIssueComment(_ context.Context, owner, name string, n int, body string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.IssueErr != nil {
		return f.IssueErr
	}
	f.addComment(owner, name, n, Login, body)
	return nil
}

// AddLabels implements forge.Issues.
func (f *Forge) AddLabels(_ context.Context, owner, name string, n int, labels ...string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.IssueErr != nil {
		return f.IssueErr
	}
	i, err := f.find(owner, name, n)
	if err != nil {
		return err
	}
	for _, l := range labels {
		if !slices.Contains(i.Labels, l) {
			i.Labels = append(slices.Clone(i.Labels), l)
		}
	}
	return nil
}

// RemoveLabel implements forge.Issues.
func (f *Forge) RemoveLabel(_ context.Context, owner, name string, n int, label string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.IssueErr != nil {
		return f.IssueErr
	}
	i, err := f.find(owner, name, n)
	if err != nil {
		return err
	}
	i.Labels = slices.DeleteFunc(slices.Clone(i.Labels), func(l string) bool { return l == label })
	return nil
}

// CanWrite implements forge.Issues.
func (f *Forge) CanWrite(_ context.Context, _, _, user string) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return user == Login || f.is.writers[strings.ToLower(user)], nil
}
