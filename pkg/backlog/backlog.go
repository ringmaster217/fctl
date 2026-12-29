// Package backlog treats GitHub issues as a queue of tasks: which issues are
// ready, the task each one becomes, the labels and comments fctl writes back,
// and the replies that answer gates. It runs nothing (docs/backlog.md).
package backlog

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/ringmaster217/fctl/pkg/forge"
)

// Ref names an issue. Owner and Name are empty for a bare number until
// Resolve fills them in.
type Ref struct {
	Owner  string
	Name   string
	Number int
}

func (r Ref) String() string { return fmt.Sprintf("%s/%s#%d", r.Owner, r.Name, r.Number) }

// Repo is a repository the backlog reads.
type Repo struct{ Owner, Name string }

func (r Repo) String() string { return r.Owner + "/" + r.Name }

var (
	shortRE = regexp.MustCompile(`^([A-Za-z0-9_.-]+)/([A-Za-z0-9_.-]+)#([0-9]+)$`)
	pathRE  = regexp.MustCompile(`^/([A-Za-z0-9_.-]+)/([A-Za-z0-9_.-]+)/issues/([0-9]+)/?$`)
)

// ErrRef is wrapped by every bad issue reference.
var ErrRef = errors.New("bad issue reference")

// ParseRef reads --issue: 42, #42, owner/name#42, or a GitHub issue URL.
func ParseRef(s string) (Ref, error) {
	s = strings.TrimSpace(s)
	bad := fmt.Errorf("%w: %q is not an issue; use a number, owner/name#123 or a GitHub issue URL", ErrRef, s)
	var owner, name, num string
	if m := shortRE.FindStringSubmatch(s); m != nil {
		owner, name, num = m[1], m[2], m[3]
	} else if u, err := url.Parse(s); err == nil && (u.Scheme == "https" || u.Scheme == "http") && u.Host != "" {
		m := pathRE.FindStringSubmatch(u.Path)
		if m == nil {
			return Ref{}, bad
		}
		owner, name, num = m[1], m[2], m[3]
	} else {
		num = strings.TrimPrefix(s, "#")
	}
	n, err := strconv.Atoi(num)
	if err != nil || n <= 0 || strings.HasPrefix(num, "+") {
		return Ref{}, bad
	}
	return Ref{Owner: owner, Name: name, Number: n}, nil
}

// Resolve checks that r's repository is one of repos, taking a bare
// number's from the only one.
func (r Ref) Resolve(repos []Repo) (Ref, error) {
	names := make([]string, len(repos))
	for i, x := range repos {
		names[i] = x.String()
	}
	if r.Owner == "" {
		if len(repos) != 1 {
			return Ref{}, fmt.Errorf("%w: issue %d could be in any of %s; write owner/name#%d", ErrRef, r.Number, strings.Join(names, ", "), r.Number)
		}
		r.Owner, r.Name = repos[0].Owner, repos[0].Name
		return r, nil
	}
	for _, x := range repos {
		if strings.EqualFold(x.Owner, r.Owner) && strings.EqualFold(x.Name, r.Name) {
			r.Owner, r.Name = x.Owner, x.Name
			return r, nil
		}
	}
	return Ref{}, fmt.Errorf("%w: the factory does not declare %s/%s; its repositories are %s", ErrRef, r.Owner, r.Name, strings.Join(names, ", "))
}

// Status is where an issue with the backlog's label stands.
type Status string

// The statuses. An issue with no status label is ready, or blocked while an
// open issue blocks it.
const (
	Ready   Status = "ready"
	Blocked Status = "blocked" // never written as a label
	Running Status = "running"
	Waiting Status = "waiting"
	Done    Status = "done"
	Failed  Status = "failed"
)

// StatusLabel is the label that records status s, such as fctl:running.
func StatusLabel(label string, s Status) string { return label + ":" + string(s) }

// StatusOf reads an issue's status from its labels.
func StatusOf(label string, labels []string) Status {
	for _, s := range []Status{Running, Waiting, Failed, Done} {
		if slices.ContainsFunc(labels, func(l string) bool { return strings.EqualFold(l, StatusLabel(label, s)) }) {
			return s
		}
	}
	return Ready
}

// SetStatus replaces an issue's status label with the one for s.
func SetStatus(ctx context.Context, f forge.Issues, ref Ref, label string, s Status) error {
	if err := f.AddLabels(ctx, ref.Owner, ref.Name, ref.Number, StatusLabel(label, s)); err != nil {
		return err
	}
	var errs []error
	for _, o := range []Status{Running, Waiting, Done, Failed} {
		if o != s {
			errs = append(errs, f.RemoveLabel(ctx, ref.Owner, ref.Name, ref.Number, StatusLabel(label, o)))
		}
	}
	return errors.Join(errs...)
}

// Item is one issue of the backlog.
type Item struct {
	Issue  forge.Issue `json:"issue"`
	Status Status      `json:"status"`
}

// Ref returns the item's reference.
func (i Item) Ref() Ref { return Ref{Owner: i.Issue.Owner, Name: i.Issue.Name, Number: i.Issue.Number} }

// List returns the open issues of repos that carry label, oldest first.
func List(ctx context.Context, f forge.Issues, repos []Repo, label string) ([]Item, error) {
	var out []Item
	for _, r := range repos {
		is, err := f.ListIssues(ctx, r.Owner, r.Name, label)
		if err != nil {
			return nil, err
		}
		for _, i := range is {
			s := StatusOf(label, i.Labels)
			if s == Ready && i.BlockedBy > 0 {
				s = Blocked
			}
			out = append(out, Item{Issue: i, Status: s})
		}
	}
	slices.SortStableFunc(out, func(a, b Item) int {
		return cmp.Or(a.Issue.CreatedAt.Compare(b.Issue.CreatedAt), cmp.Compare(a.Ref().String(), b.Ref().String()))
	})
	return out, nil
}
