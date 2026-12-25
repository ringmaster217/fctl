package deliver

import (
	"encoding/base64"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/ringmaster217/fctl/pkg/secrets"
	"github.com/ringmaster217/fctl/pkg/workspace"
)

const scanSecret = "sup3r-s3cret-value-123"

// gitPatch makes a repository, applies edits as commits after a base
// commit, and returns git format-patch --stdout base..HEAD.
func gitPatch(t *testing.T, base map[string]string, commits ...func(dir string) string) []byte {
	t.Helper()
	dir := t.TempDir()
	git := func(args ...string) string {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", dir, "-c", "user.name=T", "-c", "user.email=t@example.com", "-c", "commit.gpgsign=false"}, args...)...)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	git("init", "-q", "-b", "main")
	for p, c := range base {
		if err := os.WriteFile(filepath.Join(dir, p), []byte(c), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	git("add", "-A")
	git("commit", "-q", "-m", "base")
	b := git("rev-parse", "HEAD")
	for _, c := range commits {
		msg := c(dir)
		git("add", "-A")
		git("commit", "-q", "--allow-empty", "-m", msg)
	}
	return []byte(git("format-patch", "--stdout", b+"..HEAD"))
}

func write(t *testing.T, dir, p, c string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, p), []byte(c), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestScanPatch(t *testing.T) {
	m := secrets.NewMasker([]secrets.Secret{{Name: "API_KEY", Value: scanSecret}})
	cases := []struct {
		name    string
		base    map[string]string
		commits []func(string) string
		want    []string
	}{
		{"added file", nil, []func(string) string{func(d string) string {
			write(t, d, "config.txt", "a\nkey="+scanSecret+"\n")
			return "Add config"
		}}, []string{"API_KEY in acme/widget: config.txt:2"}},
		{"base64 blob", nil, []func(string) string{func(d string) string {
			write(t, d, "blob.json", `{"auth":"`+base64.StdEncoding.EncodeToString([]byte("user:"+scanSecret))+`"}`+"\n")
			return "Add blob"
		}}, []string{"API_KEY in acme/widget: blob.json:1"}},
		{"deleted line", map[string]string{"old.txt": "keep\nkey=" + scanSecret + "\n"}, []func(string) string{func(d string) string {
			write(t, d, "old.txt", "keep\n")
			return "Remove the key"
		}}, nil},
		{"clean", nil, []func(string) string{func(d string) string {
			write(t, d, "main.go", "package main\n")
			return "Add main"
		}}, nil},
		{"commit message", nil, []func(string) string{func(d string) string {
			write(t, d, "x.txt", "x\n")
			return "Use " + scanSecret
		}}, []string{"API_KEY in acme/widget: commit message"}},
		{"second commit, later line", map[string]string{"app.txt": "one\ntwo\nthree\n"}, []func(string) string{
			func(d string) string { write(t, d, "a.txt", "fine\n"); return "First" },
			func(d string) string {
				write(t, d, "app.txt", "one\ntwo\nthree\nfour="+scanSecret+"\n")
				return "Second"
			},
		}, []string{"API_KEY in acme/widget: app.txt:4"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			base := c.base
			if base == nil {
				base = map[string]string{"README.md": "hi\n"}
			}
			patch := gitPatch(t, base, c.commits...)
			var got []string
			for _, f := range ScanPatch("acme/widget", patch, m.Find) {
				got = append(got, f.String())
			}
			if !slices.Equal(got, c.want) {
				t.Errorf("findings %q, want %q\n%s", got, c.want, patch)
			}
		})
	}
}

func TestDeliverBlocksSecrets(t *testing.T) {
	m := secrets.NewMasker([]secrets.Secret{{Name: "API_KEY", Value: scanSecret}})
	patch := gitPatch(t, map[string]string{"README.md": "hi\n"}, func(d string) string {
		write(t, d, ".npmrc", "//registry.npmjs.org/:_authToken="+scanSecret+"\n")
		return "Add npmrc"
	})
	changes := []workspace.Change{{Repo: "acme/widget", Dir: "widget", Changed: true, Patch: patch, Bundle: []byte("bundle")}}
	d := &Deliverer{}
	del, err := d.Deliver(t.Context(), Request{RunID: "0abc", Mode: "draft-pr", Changes: changes, FindSecrets: m.Find})
	var sie *SecretInDiffError
	if !errors.As(err, &sie) || del.Outcome != OutcomeBlocked || len(sie.Findings) != 1 || sie.Findings[0].File != ".npmrc" {
		t.Fatalf("%+v %v", del, err)
	}
	if strings.Contains(err.Error(), scanSecret) || !strings.Contains(err.Error(), "API_KEY in acme/widget: .npmrc:1") {
		t.Errorf("message %q", err)
	}
}
