// Package gittest builds throwaway git repositories for tests, with git
// isolated from the developer's own configuration.
package gittest

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// Env returns an environment that keeps the host's git config out.
func Env(t testing.TB) []string {
	t.Helper()
	home := t.TempDir()
	return append(os.Environ(),
		"HOME="+home,
		"GIT_CONFIG_NOSYSTEM=1",
		"GIT_CONFIG_GLOBAL="+filepath.Join(home, "gitconfig"),
		"GIT_AUTHOR_NAME=Test Author", "GIT_AUTHOR_EMAIL=author@example.com",
		"GIT_COMMITTER_NAME=Test Author", "GIT_COMMITTER_EMAIL=author@example.com",
	)
}

// Git runs git in dir and returns its trimmed output, failing the test on error.
func Git(t testing.TB, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = Env(t)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %s in %s: %v\n%s", strings.Join(args, " "), dir, err, out)
	}
	return strings.TrimSpace(string(out))
}

// Remote is a bare repository standing in for a GitHub repository.
type Remote struct {
	Bare string // path of the bare repository
	URL  string // file:// URL to clone from
	work string
	t    testing.TB
}

// NewRemote creates a bare repository whose default branch (main) holds
// files in one commit.
func NewRemote(t testing.TB, files map[string]string) *Remote {
	t.Helper()
	root := t.TempDir()
	bare := filepath.Join(root, "remote.git")
	work := filepath.Join(root, "work")
	Git(t, root, "init", "-q", "--bare", "-b", "main", bare)
	Git(t, root, "init", "-q", "-b", "main", work)
	r := &Remote{Bare: bare, URL: "file://" + bare, work: work, t: t}
	r.Commit("initial", files)
	return r
}

// Commit writes files on main in the remote and pushes.
func (r *Remote) Commit(msg string, files map[string]string) string {
	r.t.Helper()
	for p, c := range files {
		full := filepath.Join(r.work, p)
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			r.t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(c), 0o644); err != nil {
			r.t.Fatal(err)
		}
	}
	Git(r.t, r.work, "add", "-A")
	Git(r.t, r.work, "commit", "-q", "--allow-empty", "-m", msg)
	Git(r.t, r.work, "push", "-q", r.Bare, "HEAD:refs/heads/main")
	return Git(r.t, r.work, "rev-parse", "HEAD")
}

// Branch creates branch at main's tip in the remote, with one more commit.
func (r *Remote) Branch(name string, files map[string]string) string {
	r.t.Helper()
	Git(r.t, r.work, "checkout", "-q", "-B", name, "main")
	for p, c := range files {
		if err := os.WriteFile(filepath.Join(r.work, p), []byte(c), 0o644); err != nil {
			r.t.Fatal(err)
		}
	}
	Git(r.t, r.work, "add", "-A")
	Git(r.t, r.work, "commit", "-q", "--allow-empty", "-m", "on "+name)
	Git(r.t, r.work, "push", "-q", r.Bare, "HEAD:refs/heads/"+name)
	sha := Git(r.t, r.work, "rev-parse", "HEAD")
	Git(r.t, r.work, "checkout", "-q", "main")
	return sha
}

// SHA returns what ref points at in the remote, or "" when it does not exist.
func (r *Remote) SHA(ref string) string {
	r.t.Helper()
	cmd := exec.Command("git", "--git-dir", r.Bare, "rev-parse", "--verify", "-q", ref)
	cmd.Env = Env(r.t)
	out, err := cmd.Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}
