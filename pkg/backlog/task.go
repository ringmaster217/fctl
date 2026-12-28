package backlog

import (
	"context"
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/ringmaster217/fctl/pkg/forge"
)

// The size limits of a task made from an issue.
const (
	maxBody = 32 << 10
	maxTask = 64 << 10
)

// Task renders the task an issue becomes: its title, reference and body, and
// the comments of people who can write to the repository. Anyone else's
// comments are left out, since they reach the agent as part of its task, and
// so are fctl's own.
func Task(ctx context.Context, f forge.Issues, i forge.Issue) (string, error) {
	var b strings.Builder
	fmt.Fprintf(&b, "%s\n\nGitHub issue %s/%s#%d (%s), opened by %s.\n", strings.TrimSpace(i.Title), i.Owner, i.Name, i.Number, i.URL, i.Author)
	if body := strings.TrimSpace(i.Body); body != "" {
		b.WriteString("\n" + truncate(body, maxBody) + "\n")
	}
	cs, err := f.IssueComments(ctx, i.Owner, i.Name, i.Number)
	if err != nil {
		return "", err
	}
	writer := writers(ctx, f, i.Owner, i.Name)
	heading := false
	for _, c := range cs {
		if fromFctl(c.Body) || strings.TrimSpace(c.Body) == "" {
			continue
		}
		ok, err := writer(c.Author)
		if err != nil {
			return "", err
		}
		if !ok {
			continue
		}
		if !heading {
			b.WriteString("\n## Comments\n")
			heading = true
		}
		fmt.Fprintf(&b, "\n%s:\n\n%s\n", c.Author, strings.TrimSpace(c.Body))
	}
	return strings.TrimSpace(truncate(b.String(), maxTask)), nil
}

// writers reports whether a user can write to the repository, asking once
// per user.
func writers(ctx context.Context, f forge.Issues, owner, name string) func(string) (bool, error) {
	seen := map[string]bool{}
	return func(user string) (bool, error) {
		if ok, found := seen[user]; found {
			return ok, nil
		}
		ok, err := f.CanWrite(ctx, owner, name, user)
		if err != nil {
			return false, err
		}
		seen[user] = ok
		return ok, nil
	}
}

// truncate cuts s to at most n bytes on a rune boundary and says so.
func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n] + "\n\n…(truncated)"
}
