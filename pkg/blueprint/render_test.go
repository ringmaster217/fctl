package blueprint_test

import (
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/ringmaster217/fctl/internal/golden"
	"github.com/ringmaster217/fctl/pkg/blueprint"
	"github.com/ringmaster217/fctl/pkg/validate"
)

const (
	corpusDir = "../../testdata/factories"
	graphDir  = "testdata/graph"
)

var corpusGroups = []string{"spec-examples", "valid", "invalid"}

var formatExt = map[blueprint.Format]string{blueprint.Mermaid: ".mmd", blueprint.DOT: ".dot"}

// corpusTree is one corpus tree with a blueprint.
type corpusTree struct {
	group, name string
	graph       func() *blueprint.Graph
}

// blueprintTrees returns every corpus tree whose factory.yaml decoded and has a
// blueprint (inline or extending), in directory order.
func blueprintTrees(t *testing.T) []corpusTree {
	t.Helper()
	var out []corpusTree
	for _, group := range corpusGroups {
		entries, err := os.ReadDir(filepath.Join(corpusDir, group))
		if err != nil {
			t.Fatal(err)
		}
		for _, e := range entries {
			if !e.IsDir() {
				continue
			}
			dir := filepath.Join(corpusDir, group, e.Name())
			load := func() *blueprint.Graph {
				r, err := validate.Run(dir)
				if err != nil {
					t.Fatalf("%s: %v", dir, err)
				}
				bp, ok := r.Factory.Blueprint()
				if !ok {
					return nil
				}
				return blueprint.New(bp)
			}
			if load() == nil {
				continue
			}
			out = append(out, corpusTree{group, e.Name(), load})
		}
	}
	return out
}

func TestRenderCorpus(t *testing.T) {
	drawn := map[string]int{}
	for _, tr := range blueprintTrees(t) {
		g := tr.graph()
		for _, f := range blueprint.Formats() {
			t.Run(tr.group+"/"+tr.name+"/"+string(f), func(t *testing.T) {
				got, err := blueprint.Render(g, f)
				if g.IsExtends() {
					if !errors.Is(err, blueprint.ErrNoInlineGraph) {
						t.Fatalf("err = %v, want ErrNoInlineGraph", err)
					}
					return
				}
				if err != nil {
					t.Fatal(err)
				}
				drawn[tr.group]++
				golden.Assert(t, filepath.Join(graphDir, tr.group, tr.name+formatExt[f]), []byte(got))
			})
		}
	}
	for _, group := range corpusGroups {
		if drawn[group] == 0 {
			t.Errorf("no tree of group %s was drawn", group)
		}
	}
}

// TestRenderGoldensHaveTrees fails on a golden whose tree is gone or has no
// inline blueprint.
func TestRenderGoldensHaveTrees(t *testing.T) {
	want := map[string]bool{}
	for _, tr := range blueprintTrees(t) {
		if tr.graph().IsExtends() {
			continue
		}
		for _, ext := range formatExt {
			want[filepath.ToSlash(filepath.Join(tr.group, tr.name+ext))] = true
		}
	}
	err := filepath.WalkDir(graphDir, func(p string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		rel, _ := filepath.Rel(graphDir, p)
		if rel = filepath.ToSlash(rel); !want[rel] {
			t.Errorf("stale golden %s: no corpus tree with an inline blueprint", p)
		}
		delete(want, rel)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	for rel := range want {
		t.Errorf("missing golden %s (run make update-golden)", rel)
	}
}

func TestRenderDeterministic(t *testing.T) {
	for _, tr := range blueprintTrees(t) {
		a, b := tr.graph(), tr.graph()
		if a.IsExtends() {
			continue
		}
		for _, f := range blueprint.Formats() {
			t.Run(tr.group+"/"+tr.name+"/"+string(f), func(t *testing.T) {
				var outs []string
				for _, g := range []*blueprint.Graph{a, b, a, b} {
					s, err := blueprint.Render(g, f)
					if err != nil {
						t.Fatal(err)
					}
					outs = append(outs, s)
				}
				for _, s := range outs[1:] {
					if s != outs[0] {
						t.Fatal("two renders differ")
					}
				}
			})
		}
	}
}

var reservedWords = []string{
	"end", "graph", "subgraph", "flowchart", "style", "class", "classDef", "click",
	"linkStyle", "direction", "default", "node", "edge", "digraph", "strict",
}

var idPattern = regexp.MustCompile(`^[a-z][A-Za-z0-9_]*$`)

func TestRenderParts(t *testing.T) {
	for _, tr := range blueprintTrees(t) {
		g := tr.graph()
		if g.IsExtends() {
			continue
		}
		t.Run(tr.group+"/"+tr.name, func(t *testing.T) {
			nodes, clusters, links, err := blueprint.DiagramParts(g)
			if err != nil {
				t.Fatal(err)
			}
			seen := map[string]bool{}
			for _, id := range slices.Concat(nodes, clusters) {
				if seen[id] {
					t.Errorf("duplicate ID %q", id)
				}
				seen[id] = true
				if !idPattern.MatchString(id) {
					t.Errorf("ID %q does not match %s", id, idPattern)
				}
				for _, w := range reservedWords {
					if strings.EqualFold(id, w) {
						t.Errorf("ID %q is a reserved word", id)
					}
				}
			}
			isNode := map[string]bool{}
			for _, id := range nodes {
				isNode[id] = true
			}
			for _, l := range links {
				for _, end := range l {
					if !isNode[end] {
						t.Errorf("link endpoint %q is not a node", end)
					}
				}
			}
		})
	}
	t.Run("duplicate names get distinct IDs", func(t *testing.T) {
		r, err := validate.Run(filepath.Join(corpusDir, "invalid", "blueprint.stage-name-duplicate"))
		if err != nil {
			t.Fatal(err)
		}
		bp, _ := r.Factory.Blueprint()
		nodes, _, _, err := blueprint.DiagramParts(blueprint.New(bp))
		if err != nil {
			t.Fatal(err)
		}
		var checks []string
		for _, id := range nodes {
			if strings.HasSuffix(id, "_check") {
				checks = append(checks, id)
			}
		}
		if len(checks) != 2 || checks[0] == checks[1] {
			t.Errorf("IDs ending in _check = %v, want two different", checks)
		}
	})
}

func TestRenderWellFormed(t *testing.T) {
	for _, tr := range blueprintTrees(t) {
		g := tr.graph()
		if g.IsExtends() {
			continue
		}
		t.Run(tr.group+"/"+tr.name, func(t *testing.T) {
			m, err := blueprint.Render(g, blueprint.Mermaid)
			if err != nil {
				t.Fatal(err)
			}
			lines := strings.Split(strings.TrimSuffix(m, "\n"), "\n")
			if lines[0] != "flowchart TD" {
				t.Errorf("first line = %q", lines[0])
			}
			open, closed := 0, 0
			for _, l := range lines {
				switch tl := strings.TrimSpace(l); {
				case strings.HasPrefix(tl, "subgraph "):
					open++
				case tl == "end":
					closed++
				}
			}
			if open != closed || open == 0 {
				t.Errorf("subgraph lines = %d, end lines = %d", open, closed)
			}
			d, err := blueprint.Render(g, blueprint.DOT)
			if err != nil {
				t.Fatal(err)
			}
			if strings.Count(d, "{") != strings.Count(d, "}") {
				t.Error("DOT braces do not balance")
			}
			dl := strings.Split(strings.TrimSuffix(d, "\n"), "\n")
			if dl[0] != "digraph blueprint {" || dl[len(dl)-1] != "}" {
				t.Errorf("DOT frame wrong: %q ... %q", dl[0], dl[len(dl)-1])
			}
			for _, out := range []string{m, d} {
				if !strings.HasSuffix(out, "\n") || strings.Contains(out, "\r") {
					t.Error("output must end with a newline and use \\n only")
				}
			}
		})
	}
}

func TestRenderUnknownFormat(t *testing.T) {
	r, err := validate.Run(filepath.Join(corpusDir, "spec-examples", "readme-blueprint"))
	if err != nil {
		t.Fatal(err)
	}
	bp, _ := r.Factory.Blueprint()
	if _, err := blueprint.Render(blueprint.New(bp), "svg"); err == nil {
		t.Error("Render with format svg succeeded")
	}
}

func TestRenderParallelAndScripts(t *testing.T) {
	r, err := validate.Run(filepath.Join(corpusDir, "valid", "parallel"))
	if err != nil {
		t.Fatal(err)
	}
	bp, _ := r.Factory.Blueprint()
	_, _, links, err := blueprint.DiagramParts(blueprint.New(bp))
	if err != nil {
		t.Fatal(err)
	}
	// checks is written as the chain start -> lint -> security -> probes -> fix
	// -> end, but drawn as it runs: start fans out to every job, every job
	// joins at end, and no job links to another.
	var fan [][2]string
	for _, l := range links {
		if strings.HasPrefix(l[0], "s2_checks_start") || strings.HasSuffix(l[1], "s2_checks_end") {
			fan = append(fan, l)
		}
		if l == [2]string{"s4_lint", "s5_security_start"} || l == [2]string{"s8_probes_end", "s3_fix"} {
			t.Errorf("written chain link %v drawn", l)
		}
	}
	want := [][2]string{
		{"s2_checks_start", "s3_fix"}, {"s2_checks_start", "s4_lint"}, {"s2_checks_start", "s5_security_start"}, {"s2_checks_start", "s8_probes_start"},
		{"s3_fix", "s2_checks_end"}, {"s4_lint", "s2_checks_end"}, {"s5_security_end", "s2_checks_end"}, {"s8_probes_end", "s2_checks_end"},
	}
	if !slices.Equal(fan, want) {
		t.Errorf("fan links = %v\nwant %v", fan, want)
	}

	out, err := blueprint.Render(blueprint.New(bp), blueprint.Mermaid)
	if err != nil {
		t.Fatal(err)
	}
	for _, sub := range []string{
		`subgraph s2_checks["Checks and fixes (checks), parallel, driven by builder (child run)"]`,
		`subgraph s5_security["security, read-only, driven by reviewer (child run)"]`,
		`s3_fix[["fix<br/>child run: builder"]]`,
		`s4_lint[["lint<br/>child run: reviewer<br/>read-only"]]`,
	} {
		if !strings.Contains(out, sub) {
			t.Errorf("Mermaid output lacks %q", sub)
		}
	}

	r, err = validate.Run(filepath.Join(corpusDir, "valid", "scripts"))
	if err != nil {
		t.Fatal(err)
	}
	bp, _ = r.Factory.Blueprint()
	for f, subs := range map[blueprint.Format][]string{
		blueprint.Mermaid: {
			`s2_lint[/"lint<br/>script stage: builder<br/>script: make lint"\]`,
			`s1_implement_gate2{{"gate 2: tests<br/>script: scripts/test.sh"}}`,
			`s1_implement -->|"(1) exit 0: the tests pass"| s2_lint`,
			`-->|"(2) exit 1, 2: they fail with a real<br/>failure"|`,
		},
		blueprint.DOT: {
			`s2_lint [label="lint\nscript stage: builder\nscript: make lint", shape=box, style="rounded,dashed"];`,
			`s1_implement -> s2_lint [label="(1) exit 0: the tests pass"];`,
		},
	} {
		out, err := blueprint.Render(blueprint.New(bp), f)
		if err != nil {
			t.Fatal(err)
		}
		for _, sub := range subs {
			if !strings.Contains(out, sub) {
				t.Errorf("%s output lacks %q", f, sub)
			}
		}
	}
}
