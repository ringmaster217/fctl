package resolve_test

import (
	"encoding/json"
	"path/filepath"
	"testing"

	"github.com/ringmaster217/fctl/internal/golden"
	"github.com/ringmaster217/fctl/pkg/diag"
	"github.com/ringmaster217/fctl/pkg/resolve"
)

var goldenTrees = []struct{ name, dir string }{
	{"kitchen-sink", corpus + "/valid/kitchen-sink"},
	{"readme-blueprint", corpus + "/spec-examples/readme-blueprint"},
	{"spec-only", "../spec/testdata/decode/spec-only"},
}

func marshal(t *testing.T, r *resolve.Resolution) []byte {
	t.Helper()
	b, err := json.MarshalIndent(r, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	return append(b, '\n')
}

func TestResolveGolden(t *testing.T) {
	for _, g := range goldenTrees {
		t.Run(g.name, func(t *testing.T) {
			f, ds := assemble(t, g.dir)
			if f == nil {
				t.Fatalf("discover failed:\n%s", render(t, ds))
			}
			for _, d := range ds {
				if d.Severity == diag.Error {
					t.Fatalf("tree has errors:\n%s", render(t, ds))
				}
			}
			golden.Assert(t, filepath.Join("testdata", g.name+".json"), marshal(t, resolve.Resolve(f)))
		})
	}
}

func TestResolveDeterministic(t *testing.T) {
	dir := corpus + "/valid/kitchen-sink"
	a, _ := assemble(t, dir)
	b, _ := assemble(t, dir)
	if string(marshal(t, resolve.Resolve(a))) != string(marshal(t, resolve.Resolve(b))) {
		t.Error("two resolutions differ")
	}
}

// trees returns every valid or spec-example tree.
func validTrees(t *testing.T) []string {
	t.Helper()
	var out []string
	for _, sub := range []string{"valid", "spec-examples"} {
		for _, n := range subdirs(t, filepath.Join(corpus, sub)) {
			out = append(out, filepath.Join(corpus, sub, n))
		}
	}
	return out
}

func TestProvenanceEverywhere(t *testing.T) {
	for _, dir := range validTrees(t) {
		t.Run(filepath.Base(dir), func(t *testing.T) {
			r := resolve.Resolve(load(t, dir))
			chk := func(what string, s resolve.Source, needLine bool) {
				t.Helper()
				if s.File == "" || s.Level == "" || (needLine && s.Line == 0) {
					t.Errorf("%s: incomplete source %+v", what, s)
				}
			}
			cfg := func(what string, c *resolve.Config) {
				t.Helper()
				for _, s := range c.Settings() {
					if s.State != resolve.Unset {
						chk(what+" "+s.Key, s.Source, true)
					}
				}
				for _, h := range []resolve.Value[string]{c.Harness.Type, c.Harness.Model} {
					if h.State != resolve.Set {
						t.Errorf("%s: harness type or model is not set", what)
					}
				}
				for _, rr := range c.RequiredRepos {
					chk(what+" requiredRepos", rr.Source, true)
				}
				for _, repo := range c.Repositories {
					chk(what+" declared", repo.Declared, true)
					for _, s := range repo.RequiredBy {
						chk(what+" requiredBy", s, true)
					}
				}
				for _, sk := range c.Skills {
					chk(what+" skill "+sk.Name, sk.Source, false)
					for _, s := range sk.Shadows {
						chk(what+" shadow "+sk.Name, s, false)
					}
				}
			}
			for _, w := range r.Workers {
				cfg("worker "+w.Name, &w.Config)
			}
			for _, a := range r.Automations {
				if a.Target.Kind == resolve.TargetWorker && a.Target.Name != "" {
					chk("automation "+a.Name+" target", a.Target.Source, true)
				}
				if a.Config != nil {
					cfg("automation "+a.Name, a.Config)
				} else if a.Target.Kind == resolve.TargetWorker {
					t.Errorf("automation %s: worker target without config", a.Name)
				}
			}
			for _, s := range r.Scorers {
				for _, st := range s.Config.Settings() {
					if st.State != resolve.Unset {
						chk("scorer "+s.Slug+" "+st.Key, st.Source, true)
					}
				}
			}
		})
	}
}

func TestResolveInvalidCorpusNoPanic(t *testing.T) {
	for _, n := range subdirs(t, filepath.Join(corpus, "invalid")) {
		t.Run(n, func(t *testing.T) {
			f, _ := assemble(t, filepath.Join(corpus, "invalid", n))
			if f == nil {
				t.Skip("discover failed")
			}
			if _, err := json.Marshal(resolve.Resolve(f)); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestResolveBrokenTrees(t *testing.T) {
	autoNoWorker := "---\ntriggers:\n  - provider: github\n    event: issue_opened\n---\nRun it.\n"
	t.Run("manifest invalid", func(t *testing.T) {
		files := tree(map[string]string{fy: swap(t, baseFactory, "name: resolve-test", "name: 5"), bw: builder("runner: big\n")})
		f, _ := assemble(t, writeTree(t, files))
		if f.Manifest() != nil {
			t.Fatal("manifest decoded")
		}
		w := mustWorker(t, resolve.Resolve(f), "builder")
		if w.Config.Harness.Type.State != resolve.Unset || w.Config.NetworkPolicy.State != resolve.Unset || len(w.Config.Repositories) != 0 {
			t.Errorf("defaults leaked: %+v", w.Config)
		}
		if w.Config.Runner.State != resolve.Set || w.Config.Runner.Value != "big" {
			t.Errorf("runner = %+v", w.Config.Runner)
		}
	})
	t.Run("unknown worker", func(t *testing.T) {
		f, _ := assemble(t, writeTree(t, tree(map[string]string{an: "---\nworker: ghost\ntriggers:\n  - provider: github\n    event: issue_opened\n---\nRun it.\n"})))
		a := mustAutomation(t, resolve.Resolve(f), "nightly")
		if a.Target.Name != "ghost" || a.Config != nil {
			t.Errorf("automation = %+v", a)
		}
	})
	t.Run("no foreman", func(t *testing.T) {
		f, _ := assemble(t, writeTree(t, tree(map[string]string{an: autoNoWorker, "workers/foreman/worker.md": ""})))
		a := mustAutomation(t, resolve.Resolve(f), "nightly")
		if a.Target.Name != "" || a.Target.Source != (resolve.Source{}) || a.Config != nil {
			t.Errorf("automation = %+v", a)
		}
	})
	t.Run("two foremen", func(t *testing.T) {
		f, _ := assemble(t, writeTree(t, tree(map[string]string{an: autoNoWorker, bw: "---\nworkerRole: foreman\n---\nYou build.\n"})))
		a := mustAutomation(t, resolve.Resolve(f), "nightly")
		if a.Target.Name != "" || a.Target.Source != (resolve.Source{}) || a.Config != nil {
			t.Errorf("automation = %+v", a)
		}
	})
	t.Run("undeclared requiredRepos", func(t *testing.T) {
		f, _ := assemble(t, writeTree(t, tree(map[string]string{bw: builder("requiredRepos:\n  - owner: ghost\n    name: repo\n")})))
		w := mustWorker(t, resolve.Resolve(f), "builder")
		if len(w.Config.RequiredRepos) != 1 || len(w.Config.Repositories) != 1 {
			t.Errorf("requiredRepos = %d, repositories = %d", len(w.Config.RequiredRepos), len(w.Config.Repositories))
		}
	})
}
