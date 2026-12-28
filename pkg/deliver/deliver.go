package deliver

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"github.com/ringmaster217/fctl/pkg/events"
	"github.com/ringmaster217/fctl/pkg/forge"
	"github.com/ringmaster217/fctl/pkg/sandbox"
	"github.com/ringmaster217/fctl/pkg/spec"
	"github.com/ringmaster217/fctl/pkg/store"
	"github.com/ringmaster217/fctl/pkg/workspace"
)

// Delivery outcomes (store.Delivery.Outcome).
const (
	OutcomeOpened    = "opened"
	OutcomePushed    = "pushed"
	OutcomeExported  = "exported"
	OutcomeReported  = "reported"
	OutcomeNoChanges = "skipped: no changes"
	OutcomeFailed    = "failed"
	// OutcomeBlocked: the changes held a secret's value, so nothing was
	// pushed (docs/run.md#secrets-in-a-diff).
	OutcomeBlocked = "blocked"
)

// maxBody keeps pull request bodies under GitHub's 65536-character limit.
const maxBody = 60000

// Request is one run's delivery.
type Request struct {
	RunID   string
	Mode    spec.DeliveryMode
	Repos   []workspace.Repo   // the cloned repositories: owner, name, URL and directory
	Bases   []store.Base       // from the clone
	Changes []workspace.Change // from the commit step
	Result  Result

	Task string
	// Issue is the GitHub issue the run works: its repository's pull
	// request closes it, and the others refer to it.
	Issue         *store.IssueRef
	Factory       string
	FactoryCommit string
	FactoryDirty  bool

	// OutDir is where local writes the bundle and patches; "" means
	// DefaultOutDir(RunID) in the current directory. It must not exist or be
	// empty.
	OutDir string
	// PR is update-pr's target, already resolved against Repos.
	PR PRRef

	Token    string // GitHub token, for the push container only
	Volumes  workspace.Volumes
	Image    string // push image; "" means workspace.HelperImage
	Platform string
	Log      io.Writer // push output; may be nil

	// Mask, when set, is applied to every title and body sent to GitHub.
	Mask func(string) string
	// FindSecrets, when set, returns the names of the secrets whose values
	// appear in a line. Deliver checks the changes with it first: a match
	// blocks a push and puts a warning on a local export.
	FindSecrets func([]byte) []string

	// Blueprint runs deliver after stages. Stage names the stage delivered
	// after; Earlier lists the pull requests earlier stages opened, which
	// later PR-mode deliveries push to (fast-forward) and comment on instead
	// of opening new ones; Overwrite lets local replace the files an earlier
	// stage exported.
	Stage     string
	Earlier   []EarlierPR
	Overwrite bool
}

// EarlierPR is a pull request an earlier stage of the run opened, and the
// branch it pushed for it.
type EarlierPR struct {
	PR     PRRef
	URL    string
	Branch string
}

// EarlierPRs pairs the pull request URLs and pushed branches
// ("owner/name:branch") of a run's earlier deliveries, by repository.
func EarlierPRs(prs, branches []string) []EarlierPR {
	var out []EarlierPR
	for _, u := range prs {
		ref, err := ParsePR(u)
		if err != nil || ref.Owner == "" {
			continue
		}
		for _, b := range branches {
			repo, branch, ok := strings.Cut(b, ":")
			if ok && strings.EqualFold(repo, ref.Owner+"/"+ref.Name) {
				out = append(out, EarlierPR{PR: ref, URL: u, Branch: branch})
				break
			}
		}
	}
	return out
}

func (req Request) earlier(repo forge.Repo) (EarlierPR, bool) {
	for _, e := range req.Earlier {
		if strings.EqualFold(e.PR.Owner, repo.Owner) && strings.EqualFold(e.PR.Name, repo.Name) {
			return e, true
		}
	}
	return EarlierPR{}, false
}

// Deliverer delivers runs.
type Deliverer struct {
	Backend sandbox.Backend
	Forge   forge.Forge // needed by the PR modes only
}

// DefaultOutDir is local's output directory when --out is not given.
func DefaultOutDir(runID string) string { return "fctl-" + events.ShortID(runID) }

// Deliver delivers req and returns the delivery record. On error the record
// is still filled in as far as delivery got (Outcome failed, with any
// branches already pushed and pull requests already opened), so the caller
// can store it.
func (d *Deliverer) Deliver(ctx context.Context, req Request) (store.Delivery, error) {
	changed := workspace.AnyChanged(req.Changes)
	del := store.Delivery{Changed: changed}
	switch req.Mode {
	case spec.DeliveryReport:
		del.Outcome = OutcomeReported
		del.Report = req.Result.Summary
		if changed {
			del.Note = "the agent changed code in " + changedNames(req.Changes) + ", but report mode does not deliver changes; the bundle is kept with the run"
		}
		return del, nil
	case spec.DeliveryLocal, spec.DeliveryDraftPR, spec.DeliveryPR, spec.DeliveryUpdatePR:
	default:
		return failed(del), fmt.Errorf("unknown delivery mode %q", req.Mode)
	}
	if !changed {
		del.Outcome = OutcomeNoChanges
		del.Report = req.Result.Summary
		del.Note = fmt.Sprintf("the mode was %s, but the agent made no changes, so there was nothing to deliver; the run ended with its summary as a report", req.Mode)
		return del, nil
	}
	findings := ScanChanges(req.Changes, req.FindSecrets)
	if len(findings) > 0 && req.Mode != spec.DeliveryLocal {
		del.Outcome = OutcomeBlocked
		return del, &SecretInDiffError{Findings: findings}
	}
	switch req.Mode {
	case spec.DeliveryLocal:
		out, err := d.local(req, del)
		if len(findings) > 0 {
			out.Note = strings.TrimSpace(warnSecrets(findings) + "; " + out.Note)
			out.Note = strings.TrimSuffix(out.Note, ";")
		}
		return out, err
	case spec.DeliveryUpdatePR:
		return d.updatePR(ctx, req, del)
	}
	return d.openPRs(ctx, req, del)
}

func failed(d store.Delivery) store.Delivery {
	d.Outcome = OutcomeFailed
	return d
}

func changedNames(cs []workspace.Change) string {
	var names []string
	for _, c := range cs {
		if c.Changed {
			names = append(names, c.Repo)
		}
	}
	return strings.Join(names, ", ")
}

func changedOnly(cs []workspace.Change) []workspace.Change {
	var out []workspace.Change
	for _, c := range cs {
		if c.Changed {
			out = append(out, c)
		}
	}
	return out
}

// LocalFiles returns the names local gives a change's bundle and patch
// series: final.bundle and changes.patch when one repository changed, and
// final-<dir>.bundle and changes-<dir>.patch when several did.
func LocalFiles(c workspace.Change, several bool) (bundle, patch string) {
	if !several {
		return store.ArtifactBundle, store.ArtifactPatch
	}
	return "final-" + c.Dir + ".bundle", "changes-" + c.Dir + ".patch"
}

func (d *Deliverer) local(req Request, del store.Delivery) (store.Delivery, error) {
	dir := req.OutDir
	if dir == "" {
		dir = DefaultOutDir(req.RunID)
	}
	abs, err := filepath.Abs(dir)
	if err != nil {
		return failed(del), err
	}
	if ents, err := os.ReadDir(abs); err == nil && len(ents) > 0 && !req.Overwrite {
		return failed(del), fmt.Errorf("%s is not empty; choose another --out directory", abs)
	} else if err != nil && !errors.Is(err, os.ErrNotExist) {
		return failed(del), err
	}
	if err := os.MkdirAll(abs, 0o755); err != nil {
		return failed(del), err
	}
	cs := changedOnly(req.Changes)
	var cmds []string
	for _, c := range cs {
		bname, pname := LocalFiles(c, len(cs) > 1)
		if err := os.WriteFile(filepath.Join(abs, bname), c.Bundle, 0o644); err != nil {
			return failed(del), err
		}
		if err := os.WriteFile(filepath.Join(abs, pname), c.Patch, 0o644); err != nil {
			return failed(del), err
		}
		branch := workBranch(req, c)
		if branch == "" {
			branch = "fctl/" + events.ShortID(req.RunID)
		}
		prefix := ""
		if len(cs) > 1 {
			prefix = "in " + c.Repo + ": "
		}
		cmds = append(cmds,
			prefix+"git fetch "+shellQuote(filepath.Join(abs, bname))+" "+workspace.FinalRef(req.RunID)+":"+branch,
			prefix+"git am "+shellQuote(filepath.Join(abs, pname)))
	}
	del.Outcome = OutcomeExported
	del.PatchDir = abs
	del.Report = req.Result.Summary
	del.Note = "fetch the commits as a branch, or apply them as patches:\n  " + strings.Join(cmds, "\n  ")
	return del, nil
}

func shellQuote(s string) string {
	safe := func(r rune) bool {
		return r == '/' || r == '.' || r == '-' || r == '_' || r >= '0' && r <= '9' || r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z'
	}
	if s != "" && strings.IndexFunc(s, func(r rune) bool { return !safe(r) }) < 0 {
		return s
	}
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

func (req Request) repo(dir string) (workspace.Repo, bool) {
	for _, r := range req.Repos {
		if r.Dir == dir {
			return r, true
		}
	}
	return workspace.Repo{}, false
}

func (req Request) base(dir string) store.Base {
	for _, b := range req.Bases {
		if b.Dir == dir {
			return b
		}
	}
	return store.Base{}
}

// workBranch is the branch the agent worked on in c's repository.
func workBranch(req Request, c workspace.Change) string {
	if w := req.base(c.Dir).Work; w != "" {
		return w
	}
	if r, ok := req.repo(c.Dir); ok && r.WorkBranch != "" {
		return r.WorkBranch
	}
	return ""
}

func (req Request) mask(s string) string {
	if req.Mask == nil {
		return s
	}
	return req.Mask(s)
}

// Title returns the pull request title: result.json's, else the summary's
// first line, else the task's first line. It masks before it clips, so a
// clipped title never ends in part of a secret the masker would miss.
func Title(req Request) string {
	if req.Result.PR != nil && req.Result.PR.Title != "" {
		return clip(firstLine(req.mask(req.Result.PR.Title)), 120)
	}
	for _, s := range []string{req.Result.Summary, req.Task} {
		if l := firstLine(req.mask(s)); l != "" {
			return clip(l, 72)
		}
	}
	return "fctl run " + events.ShortID(req.RunID)
}

func firstLine(s string) string {
	l, _, _ := strings.Cut(strings.TrimSpace(s), "\n")
	return strings.TrimSpace(strings.TrimLeft(strings.TrimSpace(l), "# "))
}

func clip(s string, n int) string {
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	r := []rune(s)
	return strings.TrimSpace(string(r[:n-1])) + "…"
}

// Body returns the pull request body without the footer: result.json's body,
// else the summary.
func Body(req Request) string {
	if req.Result.PR != nil && strings.TrimSpace(req.Result.PR.Body) != "" {
		return strings.TrimSpace(req.Result.PR.Body)
	}
	return req.Result.Summary
}

// Footer names the run and the factory commit.
func Footer(req Request) string {
	f := "Opened by fctl run `" + req.RunID + "`"
	if req.Factory != "" {
		f += " from factory `" + req.Factory + "`"
	}
	if req.FactoryCommit != "" {
		c := req.FactoryCommit
		if len(c) > 12 {
			c = c[:12]
		}
		f += " at `" + c + "`"
		if req.FactoryDirty {
			f += " (with uncommitted changes)"
		}
	}
	return f + "."
}

type opened struct {
	repo forge.Repo
	pr   forge.PR
	body string
}

func renderBody(req Request, repo forge.Repo, body string, related []string) string {
	var b strings.Builder
	if len(body) > maxBody {
		body = body[:maxBody] + "\n\n…(truncated)"
	}
	b.WriteString(body)
	if i := req.Issue; i != nil {
		verb := "Refs"
		if strings.EqualFold(repo.Owner, i.Owner) && strings.EqualFold(repo.Name, i.Name) {
			verb = "Closes"
		}
		b.WriteString("\n\n" + verb + " " + i.String())
	}
	if len(related) > 0 {
		b.WriteString("\n\nThis run also opened:\n")
		for _, r := range related {
			b.WriteString("- " + r + "\n")
		}
	}
	b.WriteString("\n\n---\n" + Footer(req) + "\n")
	return strings.TrimLeft(b.String(), "\n")
}

func ref(r forge.Repo, pr forge.PR) string { return fmt.Sprintf("%s#%d", r.FullName(), pr.Number) }

// openPRs pushes each changed repository's work branch and opens one pull
// request per repository, then links them to each other.
func (d *Deliverer) openPRs(ctx context.Context, req Request, del store.Delivery) (store.Delivery, error) {
	if d.Forge == nil {
		return failed(del), errors.New("no GitHub access configured")
	}
	cs := changedOnly(req.Changes)
	title := req.mask(Title(req))
	body := req.mask(Body(req))
	var done []opened
	pushed := 0
	for _, c := range cs {
		repo, branch, err := d.checkPush(ctx, req, c)
		if err != nil {
			return d.partial(del, done), err
		}
		if e, ok := req.earlier(repo); ok {
			// An earlier stage opened this repository's pull request: push
			// the new commits to its branch and say which stage added them.
			if err := d.push(ctx, req, c, repo, e.Branch, true); err != nil {
				return d.partial(del, done), err
			}
			del.Branches = append(del.Branches, repo.FullName()+":"+e.Branch)
			del.PRs = append(del.PRs, e.URL)
			if err := d.Forge.CommentOnPullRequest(ctx, repo.Owner, repo.Name, e.PR.Number, req.mask(stageComment(req))); err != nil {
				del.Note = appendNote(del.Note, fmt.Sprintf("pushed to %s, but could not comment on it: %v", ref(repo, forge.PR{Number: e.PR.Number}), err))
			}
			pushed++
			continue
		}
		if err := d.push(ctx, req, c, repo, branch, false); err != nil {
			return d.partial(del, done), err
		}
		del.Branches = append(del.Branches, repo.FullName()+":"+branch)
		baseBranch := req.base(c.Dir).Branch
		if baseBranch == "" {
			baseBranch = repo.DefaultBranch
		}
		// A run resumed after a crash may have opened this pull request
		// already, before it could record it.
		if pr, ok, err := d.Forge.OpenPullRequestFor(ctx, repo.Owner, repo.Name, branch); err == nil && ok && strings.Contains(pr.Body, req.RunID) {
			done = append(done, opened{repo: repo, pr: pr, body: body})
			del.PRs = append(del.PRs, pr.URL)
			continue
		}
		pr, err := d.Forge.CreatePullRequest(ctx, forge.NewPR{
			Owner: repo.Owner, Name: repo.Name, Head: branch, Base: baseBranch,
			Title: title, Body: renderBody(req, repo, body, nil), Draft: req.Mode == spec.DeliveryDraftPR,
		})
		if err != nil {
			return d.partial(del, done), fmt.Errorf("pushed %s to %s, but opening the pull request failed: %w; open it by hand at https://github.com/%s/compare/%s...%s?expand=1",
				branch, repo.FullName(), err, repo.FullName(), baseBranch, branch)
		}
		done = append(done, opened{repo: repo, pr: pr, body: body})
		del.PRs = append(del.PRs, pr.URL)
	}
	if len(done) > 1 {
		for i, o := range done {
			var related []string
			for j, p := range done {
				if j != i {
					related = append(related, ref(p.repo, p.pr))
				}
			}
			if err := d.Forge.EditPullRequestBody(ctx, o.repo.Owner, o.repo.Name, o.pr.Number, renderBody(req, o.repo, o.body, related)); err != nil {
				// The pull requests are open; a missing cross-link is not
				// worth failing the run over.
				del.Note = appendNote(del.Note, fmt.Sprintf("could not link %s to the run's other pull requests: %v", ref(o.repo, o.pr), err))
			}
		}
	}
	if skipped := unchangedNames(req.Changes); skipped != "" && len(req.Changes) > 1 {
		del.Note = appendNote(del.Note, "no changes in "+skipped+", so no pull request there")
	}
	del.Outcome = OutcomeOpened
	if len(done) == 0 && pushed > 0 {
		del.Outcome = OutcomePushed
	}
	return del, nil
}

// stageComment is the comment a later stage leaves on a pull request it
// pushed to.
func stageComment(req Request) string {
	var b strings.Builder
	fmt.Fprintf(&b, "Stage `%s` pushed more commits to this pull request.", req.Stage)
	if s := strings.TrimSpace(req.Result.Summary); s != "" {
		if len(s) > maxBody/4 {
			s = s[:maxBody/4] + "\n\n…(truncated)"
		}
		b.WriteString("\n\n" + s)
	}
	b.WriteString("\n\n---\n" + Footer(req) + "\n")
	return b.String()
}

func unchangedNames(cs []workspace.Change) string {
	var names []string
	for _, c := range cs {
		if !c.Changed {
			names = append(names, c.Repo)
		}
	}
	return strings.Join(names, ", ")
}

func appendNote(note, s string) string {
	if note == "" {
		return s
	}
	return note + "; " + s
}

func (d *Deliverer) partial(del store.Delivery, done []opened) store.Delivery {
	del.PRs = nil
	for _, o := range done {
		del.PRs = append(del.PRs, o.pr.URL)
	}
	return failed(del)
}

// checkPush returns the forge's view of c's repository and the branch to
// push, after the guard rails.
func (d *Deliverer) checkPush(ctx context.Context, req Request, c workspace.Change) (forge.Repo, string, error) {
	r, ok := req.repo(c.Dir)
	if !ok {
		return forge.Repo{}, "", fmt.Errorf("internal: no repository for %s", c.Dir)
	}
	repo, err := d.Forge.Repo(ctx, r.Owner, r.Name)
	if err != nil {
		return forge.Repo{}, "", err
	}
	if err := forge.CheckAccess(repo, true); err != nil {
		return forge.Repo{}, "", err
	}
	branch := workBranch(req, c)
	if err := forge.CheckPushBranch(repo, branch); err != nil {
		return forge.Repo{}, "", err
	}
	return repo, branch, nil
}

// updatePR pushes the PR repository's new commits onto the pull request's
// head branch, fast-forward only.
func (d *Deliverer) updatePR(ctx context.Context, req Request, del store.Delivery) (store.Delivery, error) {
	if d.Forge == nil {
		return failed(del), errors.New("no GitHub access configured")
	}
	if req.PR.IsZero() || req.PR.Owner == "" {
		return failed(del), errors.New("internal: update-pr without a resolved pull request")
	}
	var target *workspace.Change
	var others []string
	for i, c := range req.Changes {
		r, _ := req.repo(c.Dir)
		if strings.EqualFold(r.Owner, req.PR.Owner) && strings.EqualFold(r.Name, req.PR.Name) {
			target = &req.Changes[i]
		} else if c.Changed {
			others = append(others, c.Repo)
		}
	}
	if len(others) > 0 {
		del.Note = "changes in " + strings.Join(others, ", ") + " were not delivered: update-pr pushes only to the pull request's repository; the bundles are kept with the run"
	}
	if target == nil || !target.Changed {
		del.Outcome = OutcomeNoChanges
		del.Report = req.Result.Summary
		del.Note = appendNote(fmt.Sprintf("the agent made no changes in %s, so %s was not updated", req.PR.Owner+"/"+req.PR.Name, req.PR), del.Note)
		return del, nil
	}
	repo, err := d.Forge.Repo(ctx, req.PR.Owner, req.PR.Name)
	if err != nil {
		return failed(del), err
	}
	if err := forge.CheckAccess(repo, true); err != nil {
		return failed(del), err
	}
	pr, err := d.Forge.PullRequest(ctx, req.PR.Owner, req.PR.Name, req.PR.Number)
	if err != nil {
		return failed(del), err
	}
	if err := forge.CheckUpdatePR(repo, pr); err != nil {
		return failed(del), err
	}
	if err := d.push(ctx, req, *target, repo, pr.HeadRef, true); err != nil {
		return failed(del), err
	}
	del.Outcome = OutcomePushed
	del.Branches = []string{repo.FullName() + ":" + pr.HeadRef}
	del.PRs = []string{pr.URL}
	del.Report = req.Result.Summary
	return del, nil
}
