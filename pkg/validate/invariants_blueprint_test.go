package validate

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const reviewerMD = "---\nworkerRole: review\n---\nYou review.\n"

// bpFiles returns a tree whose factory.yaml is the base factory plus body
// (a "blueprint:" block), with foreman, builder and reviewer workers and the
// extra files.
func bpFiles(body string, extra map[string]string) map[string]string {
	files := map[string]string{
		"factory.yaml":               baseFactory + body,
		"workers/builder/worker.md":  builderMD,
		"workers/reviewer/worker.md": reviewerMD,
	}
	for p, c := range extra {
		files[p] = c
	}
	return tree(files)
}

// wantAt formats an expected diagnostic at the first line of body that
// contains needle (skipping `skip` earlier matches); body includes the header.
func wantAt(code, body, needle string, skip int) string {
	for i, l := range strings.Split(body, "\n") {
		if strings.Contains(l, needle) {
			if skip == 0 {
				return fmt.Sprintf("%s factory.yaml:%d", code, i+1)
			}
			skip--
		}
	}
	panic("needle not found: " + needle)
}

// leafBP is a one-stage blueprint whose triage stage has the given prompt YAML.
func leafBP(prompt string) string {
	return "blueprint:\n  worker: foreman\n  start:\n    to: triage\n  stages:\n    triage:\n      worker: foreman\n" + prompt + "      to: end\n"
}

func TestBlueprintRootAndWorkers(t *testing.T) {
	root := func(w string) string {
		return "blueprint:\n  worker: " + w + "\n  start:\n    to: t\n  stages:\n    t:\n      worker: builder\n      prompt: x\n      to: end\n"
	}
	stage := func(w string) string {
		return "blueprint:\n  worker: foreman\n  start:\n    to: t\n  stages:\n    t:\n      worker: " + w + "\n      prompt: x\n      to: end\n"
	}
	twoForemen := map[string]string{"workers/second/worker.md": foremanMD}
	runInvCases(t, []invCase{
		{name: "root is a builder", files: bpFiles(root("builder"), nil),
			want:     []string{wantAt("blueprint.root-not-foreman", baseFactory+root("builder"), "worker: builder", 0)},
			contains: []string{`"implement"`, `set blueprint worker to "foreman"`}},
		{name: "root extends a shared foreman without a role", files: bpFiles(root("lead"), map[string]string{
			"workers/lead/worker.md": "---\nextends: warp/core/foreman@^1\n---\nLead.\n"}), want: []string{}},
		{name: "root fails the schema", files: bpFiles(root("builder"), map[string]string{
			"workers/builder/worker.md": "---\nworkerRole: implement\nbogus: 1\n---\nYou build.\n"}),
			want: []string{"schema.unknown-key workers/builder/worker.md:3"}},
		{name: "root is a shared reference", files: bpFiles(root("warp/core/foreman@^1"), nil), want: []string{}},
		{name: "two foremen only duplicate", files: bpFiles(root("second"), twoForemen),
			want: []string{"worker.foreman-duplicate workers/foreman/worker.md:2", "worker.foreman-duplicate workers/second/worker.md:2"}},
		{name: "missing root worker", files: bpFiles(root("foremen"), nil),
			want: []string{wantAt("blueprint.worker-not-found", baseFactory+root("foremen"), "worker: foremen", 0)}, contains: []string{`did you mean "foreman"`}},
		{name: "stage typo", files: bpFiles(stage("bulider"), nil),
			want: []string{wantAt("blueprint.worker-not-found", baseFactory+stage("bulider"), "worker: bulider", 0)}, contains: []string{"did you mean"}},
		{name: "stage shared reference", files: bpFiles(stage("warp/core/task-worker@^1"), nil), want: []string{}},
	})
}

func TestBlueprintStageNameDuplicate(t *testing.T) {
	body := `blueprint:
  worker: foreman
  start:
    to: a
  stages:
    a:
      worker: builder
      start:
        to: dup
      stages:
        dup:
          worker: builder
          prompt: x
          to: end
      to: b
    b:
      worker: reviewer
      start:
        to: dup
      stages:
        dup:
          worker: reviewer
          prompt: x
          to: c
        c:
          worker: builder
          start:
            to: dup
          stages:
            dup:
              worker: builder
              prompt: x
              to: end
          to: end
      to: end
`
	runInvCases(t, []invCase{{name: "three scopes", files: bpFiles(body, nil),
		want: []string{
			wantAt("blueprint.stage-name-duplicate", baseFactory+body, "dup:", 1),
			wantAt("blueprint.stage-name-duplicate", baseFactory+body, "dup:", 2),
		}}})
	ds := runInvariants(t, bpFiles(body, nil))
	for _, d := range ds {
		if d.Code == "blueprint.stage-name-duplicate" && !strings.Contains(d.Message, "at line 20") {
			t.Errorf("message %q does not cite the first stage", d.Message)
		}
	}
}

func TestBlueprintPromptFiles(t *testing.T) {
	file := func(p string) string { return "      prompt:\n        file: " + p + "\n" }
	bp := func(p string) string { return leafBP(file(p)) }
	at := func(code, p string) string { return wantAt(code, baseFactory+bp(p), "file: ", 0) }
	md := map[string]string{"stages/a.md": "A.\n"}
	runInvCases(t, []invCase{
		{name: "absolute slash", files: bpFiles(bp("/x.md"), nil), want: []string{at("blueprint.prompt-path-absolute", "/x.md")}},
		{name: "absolute backslash", files: bpFiles(bp(`\x.md`), nil), want: []string{at("blueprint.prompt-path-absolute", `\x.md`)}},
		{name: "absolute drive", files: bpFiles(bp("C:/x.md"), nil), want: []string{at("blueprint.prompt-path-absolute", "C:/x.md")}},
		{name: "escapes", files: bpFiles(bp("../x.md"), nil), want: []string{at("blueprint.prompt-path-escapes", "../x.md")}},
		{name: "escapes after cleaning", files: bpFiles(bp("stages/../../x.md"), nil), want: []string{at("blueprint.prompt-path-escapes", "x")}},
		{name: "inner dotdot stays inside", files: bpFiles(bp("stages/../stages/a.md"), md), want: []string{}},
		{name: "missing", files: bpFiles(bp("stages/b.md"), md), want: []string{at("blueprint.prompt-file-missing", "")},
			contains: []string{`did you mean "stages/a.md"`}},
		{name: "directory", files: bpFiles(bp("stages"), md), want: []string{at("blueprint.prompt-file-missing", "")},
			contains: []string{"is a directory"}},
		{name: "file used as directory", files: bpFiles(bp("stages/a.md/b.md"), md), want: []string{at("blueprint.prompt-file-missing", "")},
			contains: []string{"does not exist"}},
		{name: "outside stages", files: bpFiles(bp("prompts/a.md"), map[string]string{"prompts/a.md": "A.\n"}), want: []string{}},
		{name: "README in stages", files: bpFiles(bp("stages/README.md"), map[string]string{"stages/README.md": "R.\n"}), want: []string{}},
	})
}

func TestPromptFileSymlink(t *testing.T) {
	files := bpFiles(leafBP("      prompt:\n        file: stages/link.md\n"), map[string]string{
		"stages/real.md": "A.\n", "prompts/inner/real.md": "B.\n",
	})
	dir := writeTree(t, files)
	if err := os.Symlink("real.md", filepath.Join(dir, "stages", "link.md")); err != nil {
		t.Skip("symlinks unavailable:", err)
	}
	ds := pipelineInvariants(t, dir)
	var got []string
	for _, d := range ds {
		got = append(got, string(d.Code))
		if d.Code == "blueprint.prompt-file-missing" && !strings.Contains(d.Message, "symlink") {
			t.Errorf("message %q does not mention the symlink", d.Message)
		}
	}
	if strings.Join(got, ",") != "blueprint.prompt-file-missing,tree.symlink-skipped" &&
		strings.Join(got, ",") != "tree.symlink-skipped,blueprint.prompt-file-missing" {
		t.Errorf("codes = %v\n%s", got, renderDiags(t, ds))
	}

	files = bpFiles(leafBP("      prompt:\n        file: prompts/linked/real.md\n"), map[string]string{"prompts/inner/real.md": "B.\n"})
	dir = writeTree(t, files)
	if err := os.Symlink("inner", filepath.Join(dir, "prompts", "linked")); err != nil {
		t.Skip("symlinks unavailable:", err)
	}
	ds = pipelineInvariants(t, dir)
	if len(ds) != 1 || ds[0].Code != "blueprint.prompt-file-missing" || !strings.Contains(ds[0].Message, `"prompts/linked"`) {
		t.Errorf("diagnostics:\n%s", renderDiags(t, ds))
	}
}

// scope renders a nested scope stage at indent depth.
func scope(depth int, name, worker, inner string) string {
	p := func(n int) string { return strings.Repeat(" ", depth+n) }
	return p(0) + name + ":\n" + p(2) + "worker: " + worker + "\n" + p(2) + "start:\n" + p(4) + "to: " + name + "-leaf\n" + p(2) + "stages:\n" +
		inner + p(4) + name + "-leaf:\n" + p(6) + "worker: " + worker + "\n" + p(6) + "prompt: x\n" + p(6) + "to: end\n" + p(2) + "to: end\n"
}

func rootOf(first, stages string) string {
	return "blueprint:\n  worker: foreman\n  start:\n    to: " + first + "\n  stages:\n" + stages
}

func TestBlueprintForemanAndContainment(t *testing.T) {
	nestedForeman := rootOf("a", scope(4, "a", "builder", "")+"")
	nestedForeman = strings.Replace(nestedForeman, "        a-leaf:\n          worker: builder", "        a-leaf:\n          worker: foreman", 1)
	foremanScope := rootOf("a", scope(4, "a", "foreman", ""))
	rootLeaf := "blueprint:\n  worker: foreman\n  start:\n    to: t\n  stages:\n    t:\n      worker: foreman\n      prompt: x\n      to: end\n"
	selfLoop := rootOf("a", scope(4, "a", "builder", scope(8, "b", "builder", "")))
	chain := rootOf("a", scope(4, "a", "builder", scope(8, "b", "reviewer", scope(12, "c", "builder", ""))))
	cross := rootOf("a", scope(4, "a", "builder", scope(8, "b", "reviewer", ""))+scope(4, "c", "reviewer", scope(8, "d", "builder", "")))
	runInvCases(t, []invCase{
		{name: "foreman leaf in nested scope", files: bpFiles(nestedForeman, nil),
			want: []string{wantAt("blueprint.foreman-nested", baseFactory+nestedForeman, "worker: foreman", 1)}},
		{name: "foreman scope with foreman leaves", files: bpFiles(foremanScope, nil),
			want: []string{
				wantAt("blueprint.foreman-nested", baseFactory+foremanScope, "worker: foreman", 1),
				wantAt("blueprint.foreman-nested", baseFactory+foremanScope, "worker: foreman", 2),
			}},
		{name: "foreman leaf in root", files: bpFiles(rootLeaf, nil), want: []string{}},
		{name: "self loop", files: bpFiles(selfLoop, nil),
			want:     []string{wantAt("blueprint.containment-cycle", baseFactory+selfLoop, "worker: builder", 1)},
			contains: []string{`which already drives the enclosing scope "a"`}},
		{name: "chain", files: bpFiles(chain, nil),
			want: []string{wantAt("blueprint.containment-cycle", baseFactory+chain, "worker: builder", 1)}},
		{name: "opposite order in separate branches", files: bpFiles(cross, nil), want: []string{}},
	})
}

func TestBlueprintEdges(t *testing.T) {
	leaf := func(name, worker, to string) string {
		return "    " + name + ":\n      worker: " + worker + "\n      prompt: x\n      to: " + to + "\n"
	}
	startEnd := "blueprint:\n  worker: foreman\n  start:\n    to: end\n  stages:\n" + leaf("t", "foreman", "end")
	nestedStartEnd := rootOf("a", scope(4, "a", "builder", "")) // replaced below
	nestedStartEnd = strings.Replace(nestedStartEnd, "to: a-leaf", "to: end", 1)
	nestedToRoot := rootOf("a", strings.Replace(scope(4, "a", "builder", ""), "          to: end\n      to: end\n", "          to: h\n      to: end\n", 1)+leaf("h", "foreman", "end"))
	rootToNested := rootOf("a", scope(4, "a", "builder", "")+leaf("h", "foreman", "a-leaf"))
	cousins := rootOf("a", strings.Replace(scope(4, "a", "builder", ""), "          to: end\n      to: end\n", "          to: b-leaf\n      to: end\n", 1)+scope(4, "b", "reviewer", ""))
	startCross := strings.Replace(rootOf("a", scope(4, "a", "builder", "")), "    to: a\n", "    to: a-leaf\n", 1)
	typo := "blueprint:\n  worker: foreman\n  start:\n    to: t\n  stages:\n" + leaf("t", "foreman", "implemnet") + leaf("implement", "builder", "end")
	toStart := "blueprint:\n  worker: foreman\n  start:\n    to: t\n  stages:\n" + leaf("t", "foreman", "start")
	toWorker := "blueprint:\n  worker: foreman\n  start:\n    to: t\n  stages:\n" + leaf("t", "foreman", "builder")
	far := "blueprint:\n  worker: foreman\n  start:\n    to: t\n  stages:\n" + leaf("t", "foreman", "zzzzzzzz")
	ned := "blueprint:\n  worker: foreman\n  start:\n    to: t\n  stages:\n" + leaf("t", "foreman", "ned")
	loop := "blueprint:\n  worker: foreman\n  start:\n    to: a\n  stages:\n" + leaf("a", "foreman", "b") + leaf("b", "foreman", "a")
	nestedLoop := rootOf("a", strings.Replace(scope(4, "a", "builder", ""), "          prompt: x\n          to: end\n", "          prompt: x\n          to: a-leaf\n", 1))
	unknownNoReach := "blueprint:\n  worker: foreman\n  start:\n    to: a\n  stages:\n" + leaf("a", "foreman", "b") + leaf("b", "foreman", "nope")
	runInvCases(t, []invCase{
		{name: "root start to end", files: bpFiles(startEnd, nil), want: []string{wantAt("blueprint.start-to-end", baseFactory+startEnd, "to: end", 0)}},
		{name: "nested start to end", files: bpFiles(nestedStartEnd, nil), want: []string{wantAt("blueprint.start-to-end", baseFactory+nestedStartEnd, "to: end", 0)}},
		{name: "nested to root stage", files: bpFiles(nestedToRoot, nil),
			want:     []string{wantAt("blueprint.edge-not-sibling", baseFactory+nestedToRoot, "to: h", 0)},
			contains: []string{"target end to finish"}},
		{name: "root to nested stage", files: bpFiles(rootToNested, nil),
			want:     []string{wantAt("blueprint.edge-not-sibling", baseFactory+rootToNested, "to: a-leaf", 1)},
			contains: []string{`target "a" instead`}},
		{name: "cousin scopes", files: bpFiles(cousins, nil),
			want:     []string{wantAt("blueprint.edge-not-sibling", baseFactory+cousins, "to: b-leaf", 0)},
			contains: []string{"cannot cross scope boundaries"}},
		{name: "start edge to another scope", files: bpFiles(startCross, nil),
			want: []string{wantAt("blueprint.edge-not-sibling", baseFactory+startCross, "to: a-leaf", 0)}},
		{name: "typo", files: bpFiles(typo, nil), want: []string{wantAt("blueprint.edge-target-unknown", baseFactory+typo, "to: implemnet", 0)},
			contains: []string{`did you mean "implement"`}},
		{name: "to start", files: bpFiles(toStart, nil), want: []string{wantAt("blueprint.edge-target-unknown", baseFactory+toStart, "to: start", 0)},
			contains: []string{"start is not a stage"}},
		{name: "to a worker", files: bpFiles(toWorker, nil), want: []string{wantAt("blueprint.edge-target-unknown", baseFactory+toWorker, "to: builder", 0)},
			contains: []string{"is a worker"}},
		{name: "no close match", files: bpFiles(far, nil), want: []string{wantAt("blueprint.edge-target-unknown", baseFactory+far, "to: zzzzzzzz", 0)},
			contains: []string{`stages in the root scope: "t"`, "or target end"}},
		{name: "ned suggests end", files: bpFiles(ned, nil), want: []string{wantAt("blueprint.edge-target-unknown", baseFactory+ned, "to: ned", 0)},
			contains: []string{`did you mean "end"`}},
		{name: "loop without exit", files: bpFiles(loop, nil), want: []string{wantAt("blueprint.end-unreachable", baseFactory+loop, "start:", 0)}},
		{name: "nested loop without exit", files: bpFiles(nestedLoop, nil), want: []string{wantAt("blueprint.end-unreachable", baseFactory+nestedLoop, "start:", 1)}},
		{name: "unknown target hides unreachable", files: bpFiles(unknownNoReach, nil), want: []string{wantAt("blueprint.edge-target-unknown", baseFactory+unknownNoReach, "to: nope", 0)}},
	})
}

func TestBlueprintChecksSpecTrees(t *testing.T) {
	for _, name := range []string{"spec-only", "blueprint-extends"} {
		for _, d := range pipelineInvariants(t, filepath.Join("..", "spec", "testdata", "decode", name)) {
			if strings.HasPrefix(string(d.Code), "blueprint.") {
				t.Errorf("%s: unexpected %s: %s", name, d.Code, d.Message)
			}
		}
	}
}
