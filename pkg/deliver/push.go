package deliver

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"regexp"
	"strings"

	"github.com/ringmaster217/fctl/pkg/fault"
	"github.com/ringmaster217/fctl/pkg/forge"
	"github.com/ringmaster217/fctl/pkg/sandbox"
	"github.com/ringmaster217/fctl/pkg/workspace"
)

// Exit codes of the push script.
const (
	exitNoCommit   = 94
	exitPushFailed = 95
)

// pushRef is the ref the push repository holds the final commit under.
const pushRef = "refs/fctl/final"

var shaRE = regexp.MustCompile(`^[0-9a-f]{40}([0-9a-f]{24})?$`)

// pushScript pushes head to branch at url. It runs in the git helper image
// with the workspace mounted read-only, and pushes from a fresh bare
// repository that borrows the workspace repository's objects through
// objects/info/alternates. Nothing the agent could have written in the
// workspace (git config, hooks, remotes, URL rewrites, credential helpers,
// fsmonitor) is read while the token is present: only object data.
func pushScript(dir, head, url, branch string) string {
	return fmt.Sprintf(`set -eu
umask 077
p=$(mktemp -d)
trap 'rm -rf "$p"' EXIT
git init -q --bare "$p/r.git"
echo %[1]s > "$p/r.git/objects/info/alternates"
git -C "$p/r.git" update-ref %[2]s %[3]s 2>/dev/null || exit %[6]d
set -- git -C "$p/r.git" -c core.hooksPath=/dev/null -c protocol.allow=never -c protocol.https.allow=always -c protocol.http.allow=always -c protocol.file.allow=always
if [ -n "${FCTL_TOKEN:-}" ]; then
  set -- "$@" -c "http.extraHeader=AUTHORIZATION: basic $(printf 'x-access-token:%%s' "$FCTL_TOKEN" | base64 | tr -d '\n')"
fi
"$@" push --porcelain %[4]s %[5]s || exit %[7]d
`, shq(workspace.WorkspaceRoot+"/"+dir+"/.git/objects"), pushRef, head, shq(url), shq(pushRef+":refs/heads/"+branch), exitNoCommit, exitPushFailed)
}

func shq(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }

// push runs the push container for c. The refspec is built by
// forge.Refspec, so it is never a force-push and never the default branch;
// for update-pr a rejected push means the pull request moved on.
func (d *Deliverer) push(ctx context.Context, req Request, c workspace.Change, repo forge.Repo, branch string, update bool) error {
	if _, err := forge.Refspec(repo, pushRef, branch); err != nil {
		return err
	}
	if !shaRE.MatchString(c.Head) {
		return fmt.Errorf("internal: bad final commit %q for %s", c.Head, c.Repo)
	}
	url := repo.CloneURL
	if r, ok := req.repo(c.Dir); ok && r.URL != "" {
		url = r.URL
	}
	if url == "" {
		return fmt.Errorf("internal: no URL to push %s to", repo.FullName())
	}
	img := req.Image
	if img == "" {
		img = workspace.HelperImage
	}
	env := map[string]string{
		"GIT_CONFIG_NOSYSTEM": "1",
		"GIT_CONFIG_GLOBAL":   "/dev/null",
		"GIT_TERMINAL_PROMPT": "0",
	}
	if req.Token != "" {
		env["FCTL_TOKEN"] = req.Token
	}
	var out bytes.Buffer
	logw := io.Writer(&out)
	if req.Log != nil {
		logw = io.MultiWriter(req.Log, &out)
	}
	code, err := d.Backend.RunOnce(ctx, sandbox.Spec{
		RunID:    req.RunID,
		Role:     sandbox.RolePush,
		Image:    img,
		Platform: req.Platform,
		Mounts:   []sandbox.Mount{{Volume: req.Volumes.Workspace, Target: workspace.WorkspaceRoot, ReadOnly: true}},
		Env:      env,
		Cmd:      []string{"sh", "-c", pushScript(c.Dir, c.Head, url, branch)},
	}, sandbox.Streams{Stdout: logw, Stderr: logw})
	if err != nil {
		return fmt.Errorf("push container: %w", err)
	}
	if code == 0 {
		return nil
	}
	return PushError(repo, branch, c, code, lastLines(out.String(), 15), update)
}

// PushError explains a push container that exited code with output text.
func PushError(repo forge.Repo, branch string, c workspace.Change, code int, text string, update bool) error {
	switch {
	case code == exitNoCommit:
		return fmt.Errorf("the run's final commit %s is missing from %s's workspace", c.Head[:12], c.Repo)
	case protected(text):
		return fault.New(fault.BranchProtected,
			fmt.Sprintf("A branch protection rule or ruleset on %s refused the push to %s. Exempt fctl's branches from the rule, or deliver with --deliver local and push the patch yourself.", repo.FullName(), branch),
			fmt.Errorf("%s refused the push to %s:\n%s", repo.FullName(), branch, text))
	case rejected(text) && update:
		return fmt.Errorf("%s's branch %s has commits the run did not start from; fctl never force-pushes, so it did not update the pull request (the run's commits are kept with the run):\n%s", repo.FullName(), branch, text)
	case rejected(text):
		return fmt.Errorf("the branch %s already exists in %s with other commits; fctl never force-pushes:\n%s", branch, repo.FullName(), text)
	}
	return fmt.Errorf("pushing %s to %s failed (exit %d):\n%s", branch, repo.FullName(), code, text)
}

// protected reports whether git's output is GitHub refusing a push for a
// branch protection rule (GH006) or a ruleset (GH013).
func protected(s string) bool {
	return strings.Contains(s, "GH006") || strings.Contains(s, "GH013") || strings.Contains(s, "protected branch hook declined")
}

func rejected(s string) bool {
	return strings.Contains(s, "[rejected]") || strings.Contains(s, "non-fast-forward") || strings.Contains(s, "fetch first")
}

func lastLines(s string, n int) string {
	lines := strings.Split(strings.TrimRight(s, "\n"), "\n")
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	return strings.Join(lines, "\n")
}
