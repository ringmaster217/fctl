package main

import (
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/ringmaster217/fctl/internal/golden"
	"github.com/ringmaster217/fctl/pkg/harness"
	"github.com/ringmaster217/fctl/pkg/spec"
	"github.com/ringmaster217/fctl/pkg/spec/schemas"
	"github.com/ringmaster217/fctl/pkg/validate"
)

const initGoldenTree = "testdata/init/acme-widgets"

func TestParseRepo(t *testing.T) {
	const want = `invalid --repo %q: want owner/name of a GitHub repository, for example --repo acme/widgets`
	hint := func(in, h string) string { return strings.Replace(want, "%q", `"`+in+`"`, 1) + h }
	tests := []struct {
		in           string
		owner, name  string
		wantErr      string
		wantErrExact bool
	}{
		{in: "acme/widgets", owner: "acme", name: "widgets"},
		{in: "a/b", owner: "a", name: "b"},
		{in: "Acme-Co/my.repo_1", owner: "Acme-Co", name: "my.repo_1"},
		{in: "octo/.github", owner: "octo", name: ".github"},
		{in: "123/true", owner: "123", name: "true"},
		{in: "null/1e3", owner: "null", name: "1e3"},
		{in: "0x10/.inf", owner: "0x10", name: ".inf"},
		{in: "", wantErr: hint("", "")},
		{in: "acme", wantErr: hint("acme", "")},
		{in: "acme/", wantErr: hint("acme/", "")},
		{in: "/widgets", wantErr: hint("/widgets", "")},
		{in: "a/b/c", wantErr: hint("a/b/c", "")},
		{in: "https://github.com/a/b", wantErr: hint("https://github.com/a/b", "; pass only owner/name, not a URL")},
		{in: "github.com/a/b", wantErr: hint("github.com/a/b", "; pass only owner/name, not a URL")},
		{in: "-a/b", wantErr: hint("-a/b", "")},
		{in: "a-/b", wantErr: hint("a-/b", "")},
		{in: "a/.", wantErr: hint("a/.", "")},
		{in: "a/..", wantErr: hint("a/..", "")},
		{in: "a/b.git", wantErr: hint("a/b.git", "; drop the .git suffix")},
		{in: "a/b.GIT", wantErr: hint("a/b.GIT", "; drop the .git suffix")},
		{in: "a b/c", wantErr: hint("a b/c", "")},
		{in: "a/b c", wantErr: hint("a/b c", "")},
		{in: strings.Repeat("o", 40) + "/n", wantErr: hint(strings.Repeat("o", 40)+"/n", "")},
		{in: "o/" + strings.Repeat("n", 101), wantErr: hint("o/"+strings.Repeat("n", 101), "")},
		{in: strings.Repeat("o", 39) + "/" + strings.Repeat("n", 100), owner: strings.Repeat("o", 39), name: strings.Repeat("n", 100)},
	}
	for _, tt := range tests {
		t.Run(tt.in, func(t *testing.T) {
			owner, name, err := parseRepo(tt.in)
			if tt.wantErr != "" {
				if err == nil || err.Error() != tt.wantErr {
					t.Fatalf("err = %v, want %q", err, tt.wantErr)
				}
				return
			}
			if err != nil || owner != tt.owner || name != tt.name {
				t.Errorf("got %q, %q, %v; want %q, %q", owner, name, err, tt.owner, tt.name)
			}
		})
	}
}

func TestInitName(t *testing.T) {
	tests := []struct {
		name    string
		given   bool
		want    string
		wantErr string
	}{
		{name: "", given: false, want: "widgets factory"},
		{name: "  My Factory  ", given: true, want: "My Factory"},
		{name: "Fabrik für Widgets", given: true, want: "Fabrik für Widgets"},
		{name: strings.Repeat("ü", 100), given: true, want: strings.Repeat("ü", 100)},
		{name: "   ", given: true, wantErr: "invalid --name: must not be blank"},
		{name: "", given: true, wantErr: "invalid --name: must not be blank"},
		{name: strings.Repeat("a", 101), given: true, wantErr: "invalid --name: must be at most 100 characters"},
		{name: "a\nb", given: true, wantErr: "invalid --name: must be a single line without control characters"},
		{name: "a\tb", given: true, wantErr: "invalid --name: must be a single line without control characters"},
	}
	for _, tt := range tests {
		got, err := initName(tt.name, "widgets", tt.given)
		if tt.wantErr != "" {
			if err == nil || err.Error() != tt.wantErr {
				t.Errorf("initName(%q) err = %v, want %q", tt.name, err, tt.wantErr)
			}
			continue
		}
		if err != nil || got != tt.want {
			t.Errorf("initName(%q) = %q, %v; want %q", tt.name, got, err, tt.want)
		}
	}
}

func TestRenderInitGolden(t *testing.T) {
	files, err := renderInit("acme", "widgets", "widgets factory")
	if err != nil {
		t.Fatal(err)
	}
	var paths []string
	for _, f := range files {
		paths = append(paths, f.Path)
		golden.Assert(t, filepath.Join(initGoldenTree, filepath.FromSlash(f.Path)), f.Content)
	}
	want := []string{"factory.yaml", "workers/foreman/worker.md", "runners/linux.yaml", "AGENTS.md", "CLAUDE.md"}
	if !slices.Equal(paths, want) {
		t.Errorf("paths = %v, want %v", paths, want)
	}
}

// TestInitGoldenTreeValidates catches a golden accepted with make
// update-golden that does not validate.
func TestInitGoldenTreeValidates(t *testing.T) {
	r, err := validate.Run(initGoldenTree)
	if err != nil {
		t.Fatal(err)
	}
	if r.Summary != (validate.Summary{Errors: 0, Warnings: 0, Files: 3}) || len(r.Diagnostics) != 0 {
		t.Errorf("summary %+v, diagnostics %v", r.Summary, r.Diagnostics)
	}
}

func TestRenderInitValidates(t *testing.T) {
	tests := []struct{ owner, repo, name string }{
		{"acme", "widgets", "widgets factory"},
		{"123", "true", "a: b # c"},
		{"null", "1e3", "Fabrik für Widgets"},
		{"0x10", ".inf", strings.Repeat("ab c ", 20)},
		{"x", "y", `say "hi" and 'bye'`},
	}
	for _, tt := range tests {
		t.Run(tt.owner+"/"+tt.repo, func(t *testing.T) {
			files, err := renderInit(tt.owner, tt.repo, tt.name)
			if err != nil {
				t.Fatal(err)
			}
			dir := t.TempDir()
			for _, f := range files {
				p := filepath.Join(dir, filepath.FromSlash(f.Path))
				if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(p, f.Content, 0o644); err != nil {
					t.Fatal(err)
				}
			}
			r, err := validate.Run(dir)
			if err != nil {
				t.Fatal(err)
			}
			if len(r.Diagnostics) != 0 || r.Summary != (validate.Summary{Files: 3}) {
				t.Fatalf("summary %+v, diagnostics %v", r.Summary, r.Diagnostics)
			}
			m := r.Factory.Manifest()
			if got := m.Name.Value(); got != tt.name {
				t.Errorf("name = %q, want %q", got, tt.name)
			}
			repos := m.Repositories.Value()
			if len(repos) != 1 || repos[0].Owner.Value() != tt.owner || repos[0].Name.Value() != tt.repo {
				t.Errorf("repositories = %+v, want %s/%s", repos, tt.owner, tt.repo)
			}
			if got := r.Factory.XFctl().DeliveryDefault.Value(); got != spec.DefaultDeliveryMode {
				t.Errorf("delivery = %q, want %q", got, spec.DefaultDeliveryMode)
			}
			if _, ok := r.Factory.Worker(initForeman); !ok {
				t.Error("no foreman worker")
			}
			if n := len(r.Factory.Runners()); n != 1 {
				t.Errorf("%d runners, want 1", n)
			}
		})
	}
}

func TestRenderInitFormatting(t *testing.T) {
	files, err := renderInit("acme", "widgets", "widgets factory")
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range files {
		s := string(f.Content)
		if !utf8.ValidString(s) || strings.ContainsAny(s, "\r\t") {
			t.Errorf("%s: not UTF-8, or has CR or tab", f.Path)
		}
		if !strings.HasSuffix(s, "\n") || strings.HasSuffix(s, "\n\n") {
			t.Errorf("%s: must end with exactly one newline", f.Path)
		}
		for i, line := range strings.Split(s, "\n") {
			if line != strings.TrimRight(line, " ") {
				t.Errorf("%s:%d: trailing space", f.Path, i+1)
			}
		}
	}
}

func TestInitDefaults(t *testing.T) {
	if !harness.Known(harness.ClaudeCode) {
		t.Error("claude-code is not a known harness")
	}
	if !spec.DefaultDeliveryMode.Configurable() {
		t.Error("default delivery mode is not configurable")
	}
	if !slices.Contains(schemas.Versions(), initSchemaVersion) {
		t.Errorf("schema version %s is not supported", initSchemaVersion)
	}
	re := regexp.MustCompile(`^claude-[a-z]+-[0-9]+(-[0-9]+)?$`)
	for _, m := range []string{initModel, initStrongerModel} {
		if !re.MatchString(m) {
			t.Errorf("model %q has an unexpected shape (no date suffix)", m)
		}
	}
	files, err := renderInit("acme", "widgets", "widgets factory")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(files[0].Content), "model: "+initModel+"\n") {
		t.Error("factory.yaml does not set the default model")
	}
	if !strings.Contains(string(files[2].Content), "dockerImage: "+initDockerImage+"\n") {
		t.Error("runner does not set the default image")
	}
}
