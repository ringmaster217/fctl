// Package workspace prepares and collects a run's code: it clones the
// worker's repositories into the workspace volume, runs the runner's
// setupCommands, checks the runner image, and after the agent finishes
// commits what is left, records the final ref and writes a git bundle.
//
// Every container that touches a GitHub token (clone and push) and the commit
// and bundle step run from HelperImage, which fctl pins by digest, never from
// an image the factory picks.
package workspace

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"regexp"
	"slices"
	"strings"
	"unicode"

	"github.com/ringmaster217/fctl/pkg/resolve"
	"github.com/ringmaster217/fctl/pkg/sandbox"
)

// HelperImage is the git helper image: alpine/git 2.56.1 on Alpine 3.25.1,
// pinned by digest (docs/sandbox.md says why). It has git, sh, wget with TLS,
// tar, base64 and sha256sum.
const HelperImage = "docker.io/alpine/git@sha256:9715cfe170c5ace9f686bf65e325bca30296b8ad7ba20a910e4db2df17a224d5"

// Paths inside every run container.
const (
	WorkspaceRoot = "/workspace"
	StateRoot     = "/fctl/state"
	SetupMarker   = StateRoot + "/setup-done"
	bundleDir     = StateRoot + "/bundles"
	patchDir      = StateRoot + "/patches"
	diffDir       = StateRoot + "/diffs"
	restoreDir    = StateRoot + "/restore"
)

// Volume purposes (see sandbox.VolumeName).
const (
	VolWorkspace = "workspace"
	VolHome      = "home"
	VolState     = "state"
	VolOut       = "out"
)

// Volumes names a run's volumes.
type Volumes struct {
	Workspace string
	Home      string
	State     string
	Out       string
}

// VolumesFor returns the volume names of a run.
func VolumesFor(runID string) Volumes {
	return Volumes{
		Workspace: sandbox.VolumeName(runID, VolWorkspace),
		Home:      sandbox.VolumeName(runID, VolHome),
		State:     sandbox.VolumeName(runID, VolState),
		Out:       sandbox.VolumeName(runID, VolOut),
	}
}

// All returns every volume name.
func (v Volumes) All() []string { return []string{v.Workspace, v.Home, v.State, v.Out} }

// Create creates every volume of a run.
func (v Volumes) Create(ctx context.Context, b sandbox.Backend, runID string) error {
	for _, n := range v.All() {
		if err := b.CreateVolume(ctx, sandbox.Volume{Name: n, RunID: runID}); err != nil {
			return err
		}
	}
	return nil
}

// Repo is one repository in the workspace.
type Repo struct {
	Owner string
	Name  string
	Dir   string // directory under /workspace
	URL   string // plain clone URL, no credentials
	// Branch is the branch to clone: the default branch (or "" for the
	// remote's HEAD) or, for update-pr, the pull request's head branch.
	Branch string
	// WorkBranch is the branch created for the agent; "" stays on Branch.
	WorkBranch string
}

// FullName returns "owner/name".
func (r Repo) FullName() string { return r.Owner + "/" + r.Name }

// Path returns the repository's path in the container.
func (r Repo) Path() string { return WorkspaceRoot + "/" + r.Dir }

// GitHubURL is the plain HTTPS clone URL of a GitHub repository.
func GitHubURL(owner, name string) string { return "https://github.com/" + owner + "/" + name + ".git" }

// Layout maps a worker's effective repositories to workspace directories:
// /workspace/<name>, or /workspace/<owner>-<name> when two repositories share
// a name. Deferred repositories are left out unless a requiredRepos entry
// pulled them in.
func Layout(repos []resolve.Repository) []Repo {
	var keep []resolve.Repository
	for _, r := range repos {
		if r.Deferred && len(r.RequiredBy) == 0 {
			continue
		}
		keep = append(keep, r)
	}
	count := map[string]int{}
	for _, r := range keep {
		count[strings.ToLower(r.Name)]++
	}
	var out []Repo
	for _, r := range keep {
		dir := r.Name
		if count[strings.ToLower(r.Name)] > 1 {
			dir = r.Owner + "-" + r.Name
		}
		out = append(out, Repo{Owner: r.Owner, Name: r.Name, Dir: dir, URL: GitHubURL(r.Owner, r.Name)})
	}
	return out
}

// WorkDir returns the agent's working directory: the repository when there
// is one, /workspace otherwise.
func WorkDir(repos []Repo) string {
	if len(repos) == 1 {
		return repos[0].Path()
	}
	return WorkspaceRoot
}

// Identity is the author and committer of commits made in a run.
type Identity struct {
	Name  string
	Email string
}

// Env returns the git environment variables that set the identity.
func (id Identity) Env() map[string]string {
	return map[string]string{
		"GIT_AUTHOR_NAME":     id.Name,
		"GIT_AUTHOR_EMAIL":    id.Email,
		"GIT_COMMITTER_NAME":  id.Name,
		"GIT_COMMITTER_EMAIL": id.Email,
	}
}

// ErrNoIdentity is returned (wrapped) by HostIdentity.
var ErrNoIdentity = errors.New("git commit identity is not set")

// HostIdentity reads the host's git config user.name and user.email.
func HostIdentity(ctx context.Context) (Identity, error) {
	get := func(key string) string {
		out, err := exec.CommandContext(ctx, "git", "config", "--get", key).Output()
		if err != nil {
			return ""
		}
		return strings.TrimSpace(string(out))
	}
	id := Identity{Name: get("user.name"), Email: get("user.email")}
	if id.Name == "" || id.Email == "" {
		return id, fmt.Errorf("%w: fctl commits as you, so run `git config --global user.name \"Your Name\"` and `git config --global user.email you@example.com`", ErrNoIdentity)
	}
	return id, nil
}

var slugRE = regexp.MustCompile(`[^a-z0-9]+`)

// BranchName returns the branch a run works on: fctl/<id>-<task slug>, where
// id is the run's events.NameID.
func BranchName(id, task string) string {
	s := strings.Map(func(r rune) rune {
		if r > unicode.MaxASCII {
			return '-'
		}
		return unicode.ToLower(r)
	}, task)
	s = strings.Trim(slugRE.ReplaceAllString(s, "-"), "-")
	if len(s) > 40 {
		s = s[:40]
		if i := strings.LastIndexByte(s, '-'); i > 20 {
			s = s[:i] // end at a word boundary
		}
		s = strings.TrimRight(s, "-")
	}
	if s == "" {
		return "fctl/" + id
	}
	return "fctl/" + id + "-" + s
}

// shq quotes s for sh.
func shq(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }

// tail keeps the last n lines written to it.
type tail struct {
	n     int
	lines []string
	part  string
}

func (t *tail) Write(p []byte) (int, error) {
	s := t.part + string(p)
	parts := strings.Split(s, "\n")
	t.part = parts[len(parts)-1]
	for _, l := range parts[:len(parts)-1] {
		t.lines = append(t.lines, l)
		if len(t.lines) > t.n {
			t.lines = t.lines[1:]
		}
	}
	return len(p), nil
}

func (t *tail) String() string {
	lines := t.lines
	if t.part != "" {
		lines = append(slices.Clip(lines), t.part)
		if len(lines) > t.n {
			lines = lines[1:]
		}
	}
	return strings.Join(lines, "\n")
}
