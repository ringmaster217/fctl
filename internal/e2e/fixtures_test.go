package e2e

import (
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/ringmaster217/fctl/pkg/validate"
)

// These tests run in make test: they keep make e2e's factories honest
// without Docker or tokens.

const (
	readmeFixture = "../../testdata/factories/spec-examples/readme-blueprint"
	initFactory   = "../../testdata/e2e/factory" // fctl init's output, kept so by TestE2EFactoryIsInitOutput
	e2eBlueprint  = "../../testdata/e2e/blueprint"
	e2eXfctl      = "../../testdata/e2e/xfctl"
)

func readFile(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func files(t *testing.T, root string) []string {
	t.Helper()
	var out []string
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		rel, err := filepath.Rel(root, path)
		out = append(out, filepath.ToSlash(rel))
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// TestE2EBlueprintIsReadmeFixture keeps testdata/e2e/blueprint the README
// blueprint with only what a run needs changed: the repository set to the
// target, the model set to fctl init's default, and fctl init's runner,
// since the README defines none. Its workers are the fixture's, unchanged.
func TestE2EBlueprintIsReadmeFixture(t *testing.T) {
	init := readFile(t, filepath.Join(initFactory, "factory.yaml"))
	model := regexp.MustCompile(`(?m)^    model: (\S+)$`).FindStringSubmatch(init)
	repo := regexp.MustCompile(`(?m)^  - owner: (\S+)\n    name: (\S+)$`).FindStringSubmatch(init)
	if model == nil || repo == nil {
		t.Fatal("cannot find the model and repository in fctl init's factory.yaml; has the scaffold changed?")
	}

	fixture := readFile(t, filepath.Join(readmeFixture, "factory.yaml"))
	want := fixture
	for _, r := range []struct{ old, new string }{
		{"  - owner: acme\n    name: app\n", "  - owner: " + repo[1] + "\n    name: " + repo[2] + "\n"},
		{"    model: claude-sonnet-4-5\n", "    model: " + model[1] + "\n  runner: linux\n"},
	} {
		if strings.Count(want, r.old) != 1 {
			t.Fatalf("the README fixture's factory.yaml no longer has %q once; update this test and testdata/e2e/blueprint together", r.old)
		}
		want = strings.Replace(want, r.old, r.new, 1)
	}
	if got := readFile(t, filepath.Join(e2eBlueprint, "factory.yaml")); got != want {
		t.Errorf("testdata/e2e/blueprint/factory.yaml differs from the README fixture by more than the repository, model and runner\ngot:\n%s\nwant:\n%s", got, want)
	}

	gotFiles := files(t, e2eBlueprint)
	wantFiles := []string{"factory.yaml", "runners/linux.yaml"}
	for _, f := range files(t, readmeFixture) {
		if strings.HasPrefix(f, "workers/") {
			wantFiles = append(wantFiles, f)
			if readFile(t, filepath.Join(e2eBlueprint, f)) != readFile(t, filepath.Join(readmeFixture, f)) {
				t.Errorf("testdata/e2e/blueprint/%s differs from the README fixture's", f)
			}
		}
	}
	slices.Sort(gotFiles)
	slices.Sort(wantFiles)
	if !slices.Equal(gotFiles, wantFiles) {
		t.Errorf("testdata/e2e/blueprint has %v, want %v", gotFiles, wantFiles)
	}
}

// TestE2EFactoriesValidate checks that make e2e's blueprint factories pass
// fctl validate --strict and use fctl init's runner and model.
func TestE2EFactoriesValidate(t *testing.T) {
	runner := readFile(t, filepath.Join(initFactory, "runners", "linux.yaml"))
	model := regexp.MustCompile(`(?m)^    model: \S+$`).FindString(readFile(t, filepath.Join(initFactory, "factory.yaml")))
	for _, dir := range []string{e2eBlueprint, e2eXfctl} {
		res, err := validate.Run(dir)
		if err != nil {
			t.Fatal(err)
		}
		if res.Summary.Errors != 0 || res.Summary.Warnings != 0 {
			t.Errorf("%s: %s: %v", dir, res.Summary, res.Diagnostics)
		}
		if readFile(t, filepath.Join(dir, "runners", "linux.yaml")) != runner {
			t.Errorf("%s/runners/linux.yaml is not fctl init's runner", dir)
		}
		if !strings.Contains(readFile(t, filepath.Join(dir, "factory.yaml")), model+"\n") {
			t.Errorf("%s/factory.yaml does not use fctl init's model (%s)", dir, strings.TrimSpace(model))
		}
	}
}
