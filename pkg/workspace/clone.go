package workspace

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"io"
	"strings"

	"github.com/ringmaster217/fctl/pkg/sandbox"
	"github.com/ringmaster217/fctl/pkg/store"
)

// Exit codes of the clone script's credential scan.
const (
	exitTokenFound  = 90
	exitCredConfig  = 91
	exitCredURL     = 92
	exitCloneFailed = 93
)

// Restore asks the clone container to start a repository from a git bundle
// instead of (or on top of) GitHub, or at a given commit. Blueprint stages
// after the first use it, so every stage starts where the last one left off.
type Restore struct {
	Bundle []byte
	// Base is the commit the bundle was cut from (its prerequisite). When
	// set, the repository is first cloned from its URL and the bundle is
	// fetched on top; when empty, the bundle must be complete. With no
	// bundle, the repository is cloned and checked out at Base.
	Base string
	// Pinned marks a benchmark pin: Base is a full commit SHA, and the
	// clone fails unless HEAD is exactly that commit afterwards.
	Pinned bool
}

// CloneRequest describes the clone container.
type CloneRequest struct {
	RunID    string
	Volumes  Volumes
	Repos    []Repo
	Token    string // GitHub token; "" for public repositories and tests
	Image    string // "" means HelperImage
	Platform string
	Restore  map[string]Restore // by Repo.Dir
	Log      io.Writer          // clone output (stderr of git); may be nil
}

// Clone runs the clone container and returns each repository's base. The
// token reaches git only per command (git -c http.extraHeader=...), so it
// never lands in .git/config, a credential store or a remote URL. Before
// exiting, the container resets every origin to the plain URL and scans the
// workspace and state volumes for the token (plain and base64) and for any
// extraheader, credential-helper or URL-rewrite setting, and fails closed if
// it finds one.
func Clone(ctx context.Context, b sandbox.Backend, req CloneRequest) ([]store.Base, error) {
	if len(req.Repos) == 0 {
		return nil, nil
	}
	img := req.Image
	if img == "" {
		img = HelperImage
	}
	script := cloneScript(req)
	var stdin io.Reader
	if len(req.Restore) > 0 {
		var files []sandbox.File
		for dir, r := range req.Restore {
			if len(r.Bundle) > 0 {
				files = append(files, sandbox.File{Path: dir + ".bundle", Data: r.Bundle})
			}
		}
		tr, err := sandbox.Tar(files)
		if err != nil {
			return nil, err
		}
		stdin = tr
	}
	env := map[string]string{}
	if req.Token != "" {
		env["FCTL_TOKEN"] = req.Token
	}
	var out bytes.Buffer
	errTail := &tail{n: 20}
	logw := io.Writer(errTail)
	if req.Log != nil {
		logw = io.MultiWriter(req.Log, errTail)
	}
	code, err := b.RunOnce(ctx, sandbox.Spec{
		RunID:    req.RunID,
		Role:     sandbox.RoleClone,
		Image:    img,
		Platform: req.Platform,
		Mounts: []sandbox.Mount{
			{Volume: req.Volumes.Workspace, Target: WorkspaceRoot},
			{Volume: req.Volumes.State, Target: StateRoot},
		},
		Env: env,
		Cmd: []string{"sh", "-c", script},
	}, sandbox.Streams{Stdin: stdin, Stdout: &out, Stderr: logw})
	if err != nil {
		return nil, fmt.Errorf("clone container: %w", err)
	}
	switch code {
	case 0:
	case exitTokenFound:
		return nil, fmt.Errorf("clone container: the GitHub token was found in the workspace after cloning; fctl stopped the run rather than hand it to the agent")
	case exitCredConfig:
		return nil, fmt.Errorf("clone container: a repository's git config holds a credential setting (%s); fctl stopped the run", strings.TrimSpace(errTail.String()))
	case exitCredURL:
		return nil, fmt.Errorf("clone container: a remote URL holds credentials; fctl stopped the run")
	default:
		return nil, fmt.Errorf("cloning failed (exit %d):\n%s", code, errTail.String())
	}
	return parseBases(out.String(), req.Repos)
}

func parseBases(out string, repos []Repo) ([]store.Base, error) {
	byDir := map[string]Repo{}
	for _, r := range repos {
		byDir[r.Dir] = r
	}
	var bases []store.Base
	sc := bufio.NewScanner(strings.NewReader(out))
	for sc.Scan() {
		f := strings.Fields(sc.Text())
		if len(f) != 5 || f[0] != "FCTL-BASE" {
			continue
		}
		r, ok := byDir[f[1]]
		if !ok {
			continue
		}
		work := f[4]
		if work == "-" {
			work = f[2]
		}
		bases = append(bases, store.Base{Repo: r.FullName(), Dir: r.Dir, Branch: f[2], SHA: f[3], Work: work})
	}
	if len(bases) != len(repos) {
		return nil, fmt.Errorf("clone container reported %d of %d repositories:\n%s", len(bases), len(repos), out)
	}
	return bases, nil
}

func cloneScript(req CloneRequest) string {
	var b strings.Builder
	b.WriteString(`set -eu
umask 022
cd ` + WorkspaceRoot + `
auth=""
if [ -n "${FCTL_TOKEN:-}" ]; then
  auth="AUTHORIZATION: basic $(printf 'x-access-token:%s' "$FCTL_TOKEN" | base64 | tr -d '\n')"
fi
g() {
  if [ -n "$auth" ]; then git -c core.hooksPath=/dev/null -c "http.extraHeader=$auth" "$@"; else git -c core.hooksPath=/dev/null "$@"; fi
}
fail() { echo "fctl: $1" >&2; exit ` + fmt.Sprint(exitCloneFailed) + `; }
`)
	if len(req.Restore) > 0 {
		b.WriteString("mkdir -p " + restoreDir + " && tar -x -C " + restoreDir + "\n")
	}
	for _, r := range req.Repos {
		d := shq(r.Dir)
		branchArg := ""
		if r.Branch != "" {
			branchArg = "--branch " + shq(r.Branch) + " "
		}
		rs, restore := req.Restore[r.Dir]
		atBase := restore && len(rs.Bundle) == 0
		switch {
		case atBase:
			// No changes yet: the base commit, on the branch it was cut from.
			fmt.Fprintf(&b, "g clone -q --no-tags %s-- %s %s || fail 'cloning %s'\n", branchArg, shq(r.URL), d, r.FullName())
			fmt.Fprintf(&b, "git -C %s remote set-url origin %s\n", d, shq(r.URL))
			name := r.Branch
			if name == "" {
				name = "$(git -C " + d + " symbolic-ref --short HEAD)"
			} else {
				name = shq(name)
			}
			what := "the base"
			if rs.Pinned {
				what = "the pinned commit"
			}
			fmt.Fprintf(&b, "git -C %s checkout -q -B %s %s || fail '%s %s is not in %s'\n", d, name, shq(rs.Base), what, rs.Base, r.FullName())
			if rs.Pinned {
				fmt.Fprintf(&b, "[ \"$(git -C %s rev-parse HEAD)\" = %s ] || fail \"%s is at $(git -C %s rev-parse HEAD), not the pinned commit %s\"\n", d, shq(rs.Base), r.FullName(), d, rs.Base)
			}
		case restore && rs.Base == "":
			// A complete bundle: no GitHub at all.
			fmt.Fprintf(&b, "git init -q %s || fail 'git init %s'\n", d, r.Dir)
			fmt.Fprintf(&b, "g -C %s fetch -q %s '+refs/fctl/runs/*:refs/fctl/restored/*' || fail 'fetching the bundle for %s'\n", d, shq(restoreDir+"/"+r.Dir+".bundle"), r.Dir)
			fmt.Fprintf(&b, "git -C %s remote add origin %s\n", d, shq(r.URL))
		default:
			fmt.Fprintf(&b, "g clone -q --no-tags %s-- %s %s || fail 'cloning %s'\n", branchArg, shq(r.URL), d, r.FullName())
			fmt.Fprintf(&b, "git -C %s remote set-url origin %s\n", d, shq(r.URL))
			if restore {
				fmt.Fprintf(&b, "git -C %s checkout -q %s || fail 'the bundle base %s is not in %s'\n", d, shq(rs.Base), rs.Base, r.FullName())
				fmt.Fprintf(&b, "g -C %s fetch -q %s '+refs/fctl/runs/*:refs/fctl/restored/*' || fail 'fetching the bundle for %s'\n", d, shq(restoreDir+"/"+r.Dir+".bundle"), r.Dir)
			}
		}
		branch := shq(r.Branch)
		if atBase {
			branch = "$(git -C " + d + " symbolic-ref --short HEAD)"
		} else if restore {
			// Start from the bundle's tip, on the branch it was cut from.
			fmt.Fprintf(&b, "tip=$(git -C %s for-each-ref --format='%%(refname)' refs/fctl/restored | head -n 1)\n", d)
			fmt.Fprintf(&b, "[ -n \"$tip\" ] || fail 'the bundle for %s has no fctl run ref'\n", r.Dir)
			name := r.Branch
			if name == "" {
				name = "main"
			}
			fmt.Fprintf(&b, "git -C %s checkout -q -B %s \"$tip\"\n", d, shq(name))
			branch = shq(name)
		} else if r.Branch == "" {
			branch = "$(git -C " + d + " symbolic-ref --short HEAD)"
		}
		fmt.Fprintf(&b, "base=$(git -C %s rev-parse HEAD); branch=%s\n", d, branch)
		work := "-"
		if r.WorkBranch != "" {
			fmt.Fprintf(&b, "git -C %s checkout -q -b %s\n", d, shq(r.WorkBranch))
			work = r.WorkBranch
		}
		fmt.Fprintf(&b, "echo \"FCTL-BASE %s $branch $base %s\"\n", r.Dir, work)
	}
	b.WriteString(`rm -rf ` + restoreDir + `
# Fail closed if any credential is left behind.
if [ -n "${FCTL_TOKEN:-}" ]; then
  b64=$(printf 'x-access-token:%s' "$FCTL_TOKEN" | base64 | tr -d '\n')
  if grep -rqsF -e "$FCTL_TOKEN" -e "$b64" ` + WorkspaceRoot + ` ` + StateRoot + `; then exit ` + fmt.Sprint(exitTokenFound) + `; fi
fi
`)
	for _, r := range req.Repos {
		d := shq(r.Dir)
		fmt.Fprintf(&b, "if git -C %s config --list --show-origin | grep -iE '(^|[[:space:]])(http\\..*extraheader|credential\\.|url\\..*insteadof)' >&2; then exit %d; fi\n", d, exitCredConfig)
		fmt.Fprintf(&b, "if git -C %s remote -v | grep -E '://[^/[:space:]]*@' >/dev/null; then exit %d; fi\n", d, exitCredURL)
	}
	return b.String()
}
