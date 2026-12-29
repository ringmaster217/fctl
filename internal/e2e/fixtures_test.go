package e2e

import (
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/ringmaster217/fctl/pkg/bench"
	"github.com/ringmaster217/fctl/pkg/validate"
)

// These tests run in make test: they keep make e2e's factories honest
// without Docker or tokens.

const (
	readmeFixture = "../../testdata/factories/spec-examples/readme-blueprint"
	initFactory   = "../../testdata/e2e/factory" // fctl init's output, kept so by TestE2EFactoryIsInitOutput
	e2eBlueprint  = "../../testdata/e2e/blueprint"
	e2eXfctl      = "../../testdata/e2e/xfctl"
	e2eBench      = "../../testdata/e2e/bench"
	e2eNetwork    = "../../testdata/e2e/network"
	e2eBacklog    = "../../testdata/e2e/backlog"
	e2eCopilot    = "../../testdata/e2e/copilot"
	e2eMixed      = "../../testdata/e2e/mixed"

	defaultRepo = "ringmaster217/fctl-e2e-target" // the repository the e2e factories are written for

	// targetPin is the first commit of ringmaster217/fctl-e2e-target, which
	// the stats-bench tasks start from.
	targetPin = "f9d39112e8ae313436e03938df8d2653eeb256d4"
	// backlogLabel is testdata/e2e/backlog's x-fctl.backlog.label.
	backlogLabel = "fctl-e2e"
	// haikuModel is the stats-bench configuration that runs the foreman on
	// the current Haiku model.
	haikuModel = "claude-haiku-5-5"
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

// TestE2EBenchFactory keeps testdata/e2e/bench fctl init's factory plus the
// stats-bench suite and one scorer, and checks that it passes fctl validate
// --strict. The suite's default configuration uses fctl init's model, and
// every task starts from targetPin.
func TestE2EBenchFactory(t *testing.T) {
	for _, f := range files(t, initFactory) {
		if readFile(t, filepath.Join(e2eBench, f)) != readFile(t, filepath.Join(initFactory, f)) {
			t.Errorf("testdata/e2e/bench/%s is not fctl init's", f)
		}
	}
	res, err := validate.Run(e2eBench)
	if err != nil {
		t.Fatal(err)
	}
	if res.Summary.Errors != 0 || res.Summary.Warnings != 0 {
		t.Errorf("%s: %s: %v", e2eBench, res.Summary, res.Diagnostics)
	}
	suites := res.Factory.Suites()
	if len(suites) != 1 || suites[0].Slug != "stats-bench" {
		t.Fatalf("testdata/e2e/bench has suites %v, want stats-bench alone", suites)
	}
	model := regexp.MustCompile(`(?m)^    model: (\S+)$`).FindStringSubmatch(readFile(t, filepath.Join(initFactory, "factory.yaml")))
	if model == nil {
		t.Fatal("cannot find the model in fctl init's factory.yaml; has the scaffold changed?")
	}
	suite := readFile(t, filepath.Join(e2eBench, "benchmarks", "stats-bench", "suite.yaml"))
	for _, want := range []string{"  - name: default\n    workers:\n      - worker: foreman\n        model: " + model[1] + "\n",
		"  - name: haiku\n    workers:\n      - worker: foreman\n        model: " + haikuModel + "\n"} {
		if !strings.Contains(suite, want) {
			t.Errorf("stats-bench/suite.yaml lacks %q", want)
		}
	}
	tasks := res.Factory.Tasks("stats-bench")
	if len(tasks) != 3 {
		t.Errorf("stats-bench has %d tasks, want 3", len(tasks))
	}
	for _, task := range tasks {
		if got, want := bench.Pins(task), map[string]string{defaultRepo: targetPin}; !maps.Equal(got, want) {
			t.Errorf("%s starts from %v, want %v", task.Path, got, want)
		}
	}
}

// TestE2ENetworkFactory keeps testdata/e2e/network fctl init's factory with
// only the network pass's additions (an allowlist for registry.npmjs.org on
// the foreman, a registry request in setup, and a blueprint whose script gate
// requests example.com), and checks that it passes fctl validate --strict.
func TestE2ENetworkFactory(t *testing.T) {
	res, err := validate.Run(e2eNetwork)
	if err != nil {
		t.Fatal(err)
	}
	if res.Summary.Errors != 0 || res.Summary.Warnings != 0 {
		t.Errorf("%s: %s: %v", e2eNetwork, res.Summary, res.Diagnostics)
	}
	got, want := files(t, e2eNetwork), files(t, initFactory)
	slices.Sort(got)
	slices.Sort(want)
	if !slices.Equal(got, want) {
		t.Errorf("testdata/e2e/network has %v, want fctl init's %v", got, want)
	}
	for _, c := range []struct {
		file  string
		added []string // what the network pass adds; the rest is fctl init's
	}{
		{"workers/foreman/worker.md", []string{"networkPolicy:\n  allowedHosts: [registry.npmjs.org]\n"}},
		{"runners/linux.yaml", []string{"setupCommands:\n  - npm view is-number@7.0.0 version\n"}},
		{"factory.yaml", []string{"  stages:\n    implement:\n", "script: curl -sS --max-time 20 -o /dev/null https://example.com\n", "x-fctl: {exitCode: 0}\n"}},
	} {
		net := readFile(t, filepath.Join(e2eNetwork, c.file))
		for _, a := range c.added {
			if !strings.Contains(net, a) {
				t.Errorf("testdata/e2e/network/%s lacks %q", c.file, a)
			}
		}
		// Every line of fctl init's file is still there, in order.
		rest := net
		for _, line := range strings.SplitAfter(readFile(t, filepath.Join(initFactory, c.file)), "\n") {
			i := strings.Index(rest, line)
			if i < 0 {
				t.Errorf("testdata/e2e/network/%s has lost or moved fctl init's line %q", c.file, line)
				break
			}
			rest = rest[i+len(line):]
		}
	}
}

// TestE2EBacklogFactory keeps testdata/e2e/backlog fctl init's factory with
// only the backlog pass's additions (a label and a blueprint with one gate),
// and checks that it passes fctl validate --strict.
func TestE2EBacklogFactory(t *testing.T) {
	res, err := validate.Run(e2eBacklog)
	if err != nil {
		t.Fatal(err)
	}
	if res.Summary.Errors != 0 || res.Summary.Warnings != 0 {
		t.Errorf("%s: %s: %v", e2eBacklog, res.Summary, res.Diagnostics)
	}
	if got := res.Factory.XFctl().Label(); got != backlogLabel {
		t.Errorf("the backlog label is %q, want %q, which TestBacklogEndToEnd rewrites", got, backlogLabel)
	}
	got, want := files(t, e2eBacklog), files(t, initFactory)
	slices.Sort(got)
	slices.Sort(want)
	if !slices.Equal(got, want) {
		t.Errorf("testdata/e2e/backlog has %v, want fctl init's %v", got, want)
	}
	for _, f := range want {
		got, init := readFile(t, filepath.Join(e2eBacklog, f)), readFile(t, filepath.Join(initFactory, f))
		if f == "factory.yaml" {
			if !strings.HasPrefix(got, init) {
				t.Errorf("testdata/e2e/backlog/%s does not start with fctl init's", f)
			}
		} else if got != init {
			t.Errorf("testdata/e2e/backlog/%s is not fctl init's", f)
		}
	}
}

// TestE2ECopilotFactory keeps testdata/e2e/copilot fctl init's factory with
// only its harness type and model changed, as the getting-started guide has a
// Copilot user change them.
func TestE2ECopilotFactory(t *testing.T) {
	validates(t, e2eCopilot)
	got, want := files(t, e2eCopilot), files(t, initFactory)
	if !slices.Equal(got, want) {
		t.Errorf("testdata/e2e/copilot has %v, want fctl init's %v", got, want)
	}
	for _, f := range want {
		init := readFile(t, filepath.Join(initFactory, f))
		if f == "factory.yaml" {
			init = strings.Replace(init, "    type: claude-code\n", "    type: copilot\n", 1)
			init = strings.Replace(init, "    model: claude-sonnet-5-5\n", "    model: claude-sonnet-5.5\n", 1)
		}
		if readFile(t, filepath.Join(e2eCopilot, f)) != init {
			t.Errorf("testdata/e2e/copilot/%s differs from fctl init's by more than the harness type and model", f)
		}
	}
}

// TestE2EMixedFactory keeps testdata/e2e/mixed fctl init's factory with a
// Copilot CLI builder and a blueprint added.
func TestE2EMixedFactory(t *testing.T) {
	validates(t, e2eMixed)
	for _, f := range files(t, initFactory) {
		got, init := readFile(t, filepath.Join(e2eMixed, f)), readFile(t, filepath.Join(initFactory, f))
		if f == "factory.yaml" {
			if !strings.HasPrefix(got, init) {
				t.Errorf("testdata/e2e/mixed/%s does not start with fctl init's", f)
			}
		} else if got != init {
			t.Errorf("testdata/e2e/mixed/%s is not fctl init's", f)
		}
	}
}

func validates(t *testing.T, dir string) {
	t.Helper()
	res, err := validate.Run(dir)
	if err != nil {
		t.Fatal(err)
	}
	if res.Summary.Errors != 0 || res.Summary.Warnings != 0 {
		t.Errorf("%s: %s: %v", dir, res.Summary, res.Diagnostics)
	}
}
