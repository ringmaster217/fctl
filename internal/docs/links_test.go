package docs

import (
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

const root = "../.."

func TestSlug(t *testing.T) {
	for in, want := range map[string]string{
		"Pruning old runs":             "pruning-old-runs",
		"`fctl doctor`":                "fctl-doctor",
		"`egress-denied`":              "egress-denied",
		"Secrets in a diff":            "secrets-in-a-diff",
		"What `--explain` prints (v1)": "what---explain-prints-v1",
		"[run.md](run.md) and friends": "runmd-and-friends",
		"Résumé":                       "résumé",
	} {
		if got := Slug(in); got != want {
			t.Errorf("Slug(%q) = %q, want %q", in, got, want)
		}
	}
	md := []byte("# A\n## A\n```\n# not a heading\n[x](nowhere.md)\n```\n<a id=\"custom\"></a>\nSee [b](b.md#a-1) and `[c](c.md)`.\n")
	a := Anchors(md)
	if !a["a"] || !a["a-1"] || !a["custom"] || a["not-a-heading"] {
		t.Errorf("anchors %v", a)
	}
	if l := Links(md); len(l) != 1 || l[0].Target != "b.md#a-1" || l[0].Line != 8 {
		t.Errorf("links %+v", l)
	}
}

// markdownFiles is every page the link check covers: docs/ and the root
// README.md.
func markdownFiles(t *testing.T) []string {
	t.Helper()
	files := []string{filepath.Join(root, "README.md")}
	err := filepath.WalkDir(filepath.Join(root, "docs"), func(p string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() && strings.HasSuffix(p, ".md") {
			files = append(files, p)
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return files
}

type anchorCache map[string]map[string]bool

func (c anchorCache) has(t *testing.T, file, anchor string) bool {
	t.Helper()
	a, ok := c[file]
	if !ok {
		b, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		a = Anchors(b)
		c[file] = a
	}
	return a[anchor]
}

// check reports whether target, written in a file in dir, resolves.
func (c anchorCache) check(t *testing.T, dir, target string) string {
	t.Helper()
	path, anchor, _ := strings.Cut(target, "#")
	file := filepath.Join(dir, path)
	if path == "" {
		return "empty link"
	}
	st, err := os.Stat(file)
	if err != nil {
		return "no such file"
	}
	if anchor == "" {
		return ""
	}
	if st.IsDir() || !strings.HasSuffix(file, ".md") {
		return "an anchor on a file that is not Markdown"
	}
	if !c.has(t, file, anchor) {
		return "no heading for #" + anchor
	}
	return ""
}

// TestLinks checks that every relative link and anchor in docs/ and
// README.md resolves.
func TestLinks(t *testing.T) {
	c := anchorCache{}
	for _, f := range markdownFiles(t) {
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		rel, _ := filepath.Rel(root, f)
		for _, l := range Links(b) {
			tg := l.Target
			if strings.Contains(tg, "://") || strings.HasPrefix(tg, "mailto:") {
				continue
			}
			if strings.HasPrefix(tg, "#") {
				tg = filepath.Base(f) + tg
			}
			if why := c.check(t, filepath.Dir(f), tg); why != "" {
				t.Errorf("%s:%d: link %s: %s", rel, l.Line, l.Target, why)
			}
		}
	}
}

// TestCodeDocRefs checks the docs/*.md references in fctl's Go code, such
// as the pages hints and errors point people to.
func TestCodeDocRefs(t *testing.T) {
	ref := regexp.MustCompile(`docs/[a-z0-9_/-]+\.md(?:#[a-z0-9_-]+)?`)
	c := anchorCache{}
	n := 0
	for _, dir := range []string{"cmd", "pkg", "internal"} {
		err := filepath.WalkDir(filepath.Join(root, dir), func(p string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() || !strings.HasSuffix(p, ".go") || strings.HasSuffix(p, "_test.go") {
				return err
			}
			b, err := os.ReadFile(p)
			if err != nil {
				return err
			}
			rel, _ := filepath.Rel(root, p)
			for _, m := range ref.FindAllString(string(b), -1) {
				n++
				if why := c.check(t, root, m); why != "" {
					t.Errorf("%s: %s: %s", rel, m, why)
				}
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	if n < 20 {
		t.Errorf("found only %d references; is the pattern right?", n)
	}
}
