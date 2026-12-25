package forge

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/google/go-github/v93/github"

	"github.com/ringmaster217/fctl/pkg/fault"
)

// GitHub implements Forge with the GitHub REST API.
type GitHub struct {
	c *github.Client
}

var _ Forge = (*GitHub)(nil)

// GitHubOptions configures NewGitHub.
type GitHubOptions struct {
	// BaseURL overrides https://api.github.com/ (tests point it at httptest).
	BaseURL string
	// HTTPClient overrides the default client (30-second timeout).
	HTTPClient *http.Client
}

// NewGitHub returns a GitHub client that authenticates with token.
func NewGitHub(token string, opts GitHubOptions) (*GitHub, error) {
	hc := opts.HTTPClient
	if hc == nil {
		hc = &http.Client{Timeout: 30 * time.Second}
	}
	o := []github.ClientOptionsFunc{github.WithHTTPClient(hc), github.WithUserAgent("fctl")}
	if token != "" {
		o = append(o, github.WithAuthToken(token))
	}
	if opts.BaseURL != "" {
		u := opts.BaseURL
		if !strings.HasSuffix(u, "/") {
			u += "/"
		}
		o = append(o, github.WithURLs(&u, &u))
	}
	c, err := github.NewClient(o...)
	if err != nil {
		return nil, err
	}
	return &GitHub{c: c}, nil
}

// TokenInvalidHint is the hint for a token GitHub rejects.
const TokenInvalidHint = "The GitHub token is invalid, expired or revoked. Store a new one with `fctl auth github`."

// TokenMissingHint is the hint for a run that needs a GitHub token and has
// none.
const TokenMissingHint = "Store a GitHub token with `fctl auth github`, or set GH_TOKEN."

// NotFoundHint is the hint for a 404 from GitHub, which means either a
// wrong name or a token that cannot see the repository.
func NotFoundHint(repo, need string) string {
	return fmt.Sprintf("Check that %s is spelled right in the factory. If it is, the token cannot see it: give the token %s on it (a fine-grained token must list the repository).", repo, need)
}

// APIError turns a GitHub error into one that names the repository and, for
// 401, 403 and 404, what is wrong with the token.
func APIError(err error, repo, action, need string) error {
	var er *github.ErrorResponse
	if !errors.As(err, &er) || er.Response == nil {
		return fmt.Errorf("GitHub: %s %s: %w", action, repo, err)
	}
	msg := er.Message
	switch er.Response.StatusCode {
	case http.StatusUnauthorized:
		return fault.New(fault.GitHubTokenInvalid, TokenInvalidHint,
			fmt.Errorf("GitHub rejected the token while trying to %s %s (401 %s)", action, repo, msg))
	case http.StatusForbidden:
		return fault.New(fault.GitHubForbidden, fmt.Sprintf("Give the token %s on %s, then check with `fctl auth check`.", need, repo),
			fmt.Errorf("GitHub refused to %s %s (403 %s)", action, repo, msg))
	case http.StatusNotFound:
		return fault.New(fault.GitHubNotFound, NotFoundHint(repo, need),
			fmt.Errorf("GitHub could not %s %s (404): it does not exist, or the token cannot see it", action, repo))
	case http.StatusUnprocessableEntity:
		var details []string
		for _, e := range er.Errors {
			if e.Message != "" {
				details = append(details, e.Message)
			} else if e.Code != "" {
				details = append(details, e.Field+" "+e.Code)
			}
		}
		if len(details) > 0 {
			msg += ": " + strings.Join(details, "; ")
		}
		return fmt.Errorf("GitHub could not %s %s (422 %s)", action, repo, msg)
	}
	return fmt.Errorf("GitHub: %s %s: %d %s", action, repo, er.Response.StatusCode, msg)
}

// Repo implements Forge.
func (g *GitHub) Repo(ctx context.Context, owner, name string) (Repo, error) {
	r, _, err := g.c.Repositories.Get(ctx, owner, name)
	if err != nil {
		return Repo{}, APIError(err, owner+"/"+name, "read", "Metadata: read and Contents: read")
	}
	out := Repo{
		Owner:         r.GetOwner().GetLogin(),
		Name:          r.GetName(),
		DefaultBranch: r.GetDefaultBranch(),
		Private:       r.GetPrivate(),
		Visibility:    r.GetVisibility(),
		CloneURL:      r.GetCloneURL(),
	}
	if out.Owner == "" {
		out.Owner = owner
	}
	if out.Name == "" {
		out.Name = name
	}
	if out.CloneURL == "" {
		out.CloneURL = "https://github.com/" + out.Owner + "/" + out.Name + ".git"
	}
	if p := r.GetPermissions(); p != nil {
		out.Permissions = Permissions{Pull: p.GetPull(), Push: p.GetPush(), Admin: p.GetAdmin()}
	}
	return out, nil
}

// BranchSHA implements Forge.
func (g *GitHub) BranchSHA(ctx context.Context, owner, name, branch string) (string, error) {
	b, _, err := g.c.Repositories.GetBranch(ctx, owner, name, branch, 1)
	if err != nil {
		return "", APIError(err, owner+"/"+name, "read branch "+branch+" of", "Contents: read")
	}
	return b.GetCommit().GetSHA(), nil
}

func toPR(p *github.PullRequest) PR {
	out := PR{
		Number:  p.GetNumber(),
		URL:     p.GetHTMLURL(),
		State:   p.GetState(),
		Draft:   p.GetDraft(),
		Title:   p.GetTitle(),
		Body:    p.GetBody(),
		BaseRef: p.GetBase().GetRef(),
		HeadRef: p.GetHead().GetRef(),
		HeadSHA: p.GetHead().GetSHA(),
	}
	if hr := p.GetHead().GetRepo(); hr != nil {
		out.HeadOwner = hr.GetOwner().GetLogin()
		out.HeadRepo = hr.GetName()
	}
	return out
}

// PullRequest implements Forge.
func (g *GitHub) PullRequest(ctx context.Context, owner, name string, number int) (PR, error) {
	p, _, err := g.c.PullRequests.Get(ctx, owner, name, number)
	if err != nil {
		return PR{}, APIError(err, owner+"/"+name, fmt.Sprintf("read pull request #%d of", number), "Pull requests: read")
	}
	return toPR(p), nil
}

// OpenPullRequestFor implements Forge.
func (g *GitHub) OpenPullRequestFor(ctx context.Context, owner, name, branch string) (PR, bool, error) {
	ps, _, err := g.c.PullRequests.List(ctx, owner, name, &github.PullRequestListOptions{State: "open", Head: owner + ":" + branch})
	if err != nil {
		return PR{}, false, APIError(err, owner+"/"+name, "list pull requests of", "Pull requests: read")
	}
	if len(ps) == 0 {
		return PR{}, false, nil
	}
	return toPR(ps[0]), true, nil
}

// CreatePullRequest implements Forge.
func (g *GitHub) CreatePullRequest(ctx context.Context, pr NewPR) (PR, error) {
	p, _, err := g.c.PullRequests.Create(ctx, pr.Owner, pr.Name, github.CreatePullRequest{
		Title: new(pr.Title),
		Head:  pr.Head,
		Base:  pr.Base,
		Body:  new(pr.Body),
		Draft: new(pr.Draft),
	})
	if err != nil {
		return PR{}, APIError(err, pr.Owner+"/"+pr.Name, "open a pull request on", "Pull requests: write")
	}
	return toPR(p), nil
}

// CommentOnPullRequest implements Forge.
func (g *GitHub) CommentOnPullRequest(ctx context.Context, owner, name string, number int, body string) error {
	_, _, err := g.c.Issues.CreateComment(ctx, owner, name, number, github.IssueCommentRequest{Body: body})
	if err != nil {
		return APIError(err, owner+"/"+name, fmt.Sprintf("comment on pull request #%d of", number), "Pull requests: write")
	}
	return nil
}

// EditPullRequestBody implements Forge.
func (g *GitHub) EditPullRequestBody(ctx context.Context, owner, name string, number int, body string) error {
	_, _, err := g.c.PullRequests.Edit(ctx, owner, name, number, &github.PullRequest{Body: new(body)})
	if err != nil {
		return APIError(err, owner+"/"+name, fmt.Sprintf("edit pull request #%d of", number), "Pull requests: write")
	}
	return nil
}
