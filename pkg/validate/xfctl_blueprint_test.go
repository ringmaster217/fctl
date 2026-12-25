package validate

import (
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/ringmaster217/fctl/pkg/diag"
)

// bpTree is the base tree with foreman, builder and reviewer workers and the
// given blueprint stages (indented by 4, under "stages:"); the root starts at
// the first stage named by start. Stage text starts on line 15.
func bpTree(start, stages string) map[string]string {
	return tree(map[string]string{
		"workers/builder/worker.md":  builderMD,
		"workers/reviewer/worker.md": reviewerMD,
		"factory.yaml":               baseFactory + "blueprint:\n  worker: foreman\n  start:\n    to: " + start + "\n  stages:\n" + stages,
	})
}

// jobs is a parallel scope "jobs" (line 15) whose x-fctl is on line 17 and
// whose start and stages follow (stage text indented by 8, from line 20).
func jobs(startTo, children string) map[string]string {
	return bpTree("jobs", `    jobs:
      worker: foreman
      x-fctl: {parallel: true}
      start:
        to: `+startTo+`
      stages:
`+children+`      to: end
`)
}

// job is a leaf child of jobs, run by worker, going to "to", with extra
// lines (indented by 10) after it.
func job(name, worker, to, extra string) string {
	return "        " + name + ":\n          worker: " + worker + "\n          prompt: Do " + name + ".\n          to: " + to + "\n" + extra
}

const readOnly = "          x-fctl: {readOnly: true}\n"

// bpCase is one x-fctl blueprint case: the codes and lines (brief form) and
// substrings that some diagnostic must contain.
type bpCase struct {
	name     string
	files    map[string]string
	want     []string
	contains []string
}

// execPrefix on a files key writes that file with mode 0755.
const execPrefix = "+x "

func runBPCases(t *testing.T, cases []bpCase) {
	t.Helper()
	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			files, exec := map[string]string{}, []string{}
			for p, c := range tt.files {
				if q, ok := strings.CutPrefix(p, execPrefix); ok {
					p, exec = q, append(exec, q)
				}
				files[p] = c
			}
			dir := writeTree(t, files)
			for _, p := range exec {
				if err := os.Chmod(filepath.Join(dir, filepath.FromSlash(p)), 0o755); err != nil {
					t.Fatal(err)
				}
			}
			ds := pipelineWith(t, dir, xfctlCheck(t))
			got := brief(ds)
			if got == nil {
				got = []string{}
			}
			if tt.want == nil {
				tt.want = []string{}
			}
			if !slices.Equal(got, tt.want) {
				t.Fatalf("diagnostics\n got: %q\nwant: %q\n%s", got, tt.want, renderDiags(t, ds))
			}
			for _, sub := range tt.contains {
				if !slices.ContainsFunc(ds, func(d diag.Diagnostic) bool {
					return strings.Contains(d.Message, sub) || strings.Contains(d.Hint, sub)
				}) {
					t.Errorf("no diagnostic contains %q\n%s", sub, renderDiags(t, ds))
				}
			}
		})
	}
}

func TestXFctlParallel(t *testing.T) {
	const (
		NS = "xfctl.parallel-not-scope"
		NC = "xfctl.parallel-not-chain"
		G  = "xfctl.parallel-gate"
		W  = "xfctl.parallel-writers"
	)
	runBPCases(t, []bpCase{
		{"one writer", jobs("a", job("a", "builder", "b", "")+job("b", "reviewer", "c", readOnly)+job("c", "foreman", "end", readOnly)), nil, nil},
		{"chain in any order", jobs("c", job("a", "builder", "end", "")+job("b", "reviewer", "a", readOnly)+job("c", "foreman", "b", readOnly)), nil, nil},
		{"all read-only", jobs("a", job("a", "builder", "b", readOnly)+job("b", "reviewer", "end", readOnly)), nil, nil},
		{"single job", jobs("a", job("a", "builder", "end", "")), nil, nil},
		{"parallel false", bpTree("jobs", `    jobs:
      worker: foreman
      x-fctl: {parallel: false}
      start:
        to: a
      stages:
`+job("a", "builder", "end", "")+job("b", "builder", "end", "")+"      to: end\n"), nil, nil},
		{"leaf", bpTree("a", "    a:\n      worker: builder\n      prompt: Go.\n      to: end\n      x-fctl: {parallel: true}\n"),
			[]string{NS + " factory.yaml:19"}, []string{`stage "a" is a leaf stage`, "make \"a\" a nested scope"}},
		{"conditional start", jobs("\n          - stage: a\n            when: always\n", job("a", "builder", "end", "")),
			[]string{NC + " factory.yaml:19"}, []string{"start of parallel scope \"jobs\" has conditional edges"}},
		{"conditional job edge", jobs("a", job("a", "builder", "", "            - stage: b\n              when: done\n")+job("b", "reviewer", "end", readOnly)),
			[]string{NC + " factory.yaml:24"}, []string{`stage "a" is a job of parallel scope "jobs"`}},
		{"job left out", jobs("a", job("a", "builder", "end", "")+job("b", "reviewer", "end", readOnly)),
			[]string{NC + " factory.yaml:17"}, []string{`(start → a → end) leaves out "b"`}},
		{"loop", jobs("a", job("a", "builder", "b", "")+job("b", "reviewer", "a", readOnly)),
			[]string{NC + " factory.yaml:17"}, []string{`visits "a" twice (start → a → b → a)`}},
		{"unresolved edge left to blueprint checks", jobs("a", job("a", "builder", "nowhere", "")), nil, nil},
		{"gate on job", jobs("a", job("a", "builder", "b", "          gates:\n            ok:\n              prompt: OK?\n              outputs: yes or no\n")+job("b", "reviewer", "end", readOnly)),
			[]string{G + " factory.yaml:25"}, []string{`move the gate to stage "jobs"`}},
		{"gate on parallel scope", bpTree("jobs", `    jobs:
      worker: foreman
      x-fctl: {parallel: true}
      start:
        to: a
      stages:
`+job("a", "builder", "end", "")+`      gates:
        ok:
          prompt: OK?
          outputs: yes or no
      to: end
`), nil, nil},
		{"two writers", jobs("a", job("a", "builder", "b", "")+job("b", "reviewer", "c", "")+job("c", "foreman", "end", readOnly)),
			[]string{W + " factory.yaml:17"}, []string{`2 jobs of parallel scope "jobs" may change code ("a" and "b")`, "readOnly: true"}},
		{"nested scope writes", jobs("a", job("a", "builder", "inner", "")+`        inner:
          worker: reviewer
          start:
            to: fix
          stages:
            fix:
              worker: builder
              prompt: Fix.
              to: end
          to: end
`), []string{W + " factory.yaml:17"}, []string{`("a" and "inner")`}},
		{"read-only nested scope", jobs("a", job("a", "builder", "inner", "")+`        inner:
          worker: reviewer
          x-fctl: {readOnly: true}
          start:
            to: fix
          stages:
            fix:
              worker: builder
              prompt: Fix.
              to: end
          to: end
`), nil, nil},
		{"read-only parallel scope", bpTree("jobs", `    jobs:
      worker: foreman
      x-fctl: {parallel: true, readOnly: true}
      start:
        to: a
      stages:
`+job("a", "builder", "b", "")+job("b", "reviewer", "end", "")+"      to: end\n"), nil, nil},
		{"nested parallel", jobs("a", job("a", "builder", "inner", "")+`        inner:
          worker: reviewer
          x-fctl: {parallel: true, readOnly: true}
          start:
            to: x
          stages:
            x:
              worker: builder
              prompt: X.
              to: y
            y:
              worker: builder
              prompt: Y.
              to: end
          to: end
`), nil, nil},
		{"everything at once", jobs("\n          - stage: a\n            when: always\n", job("a", "builder", "b", "          gates:\n            ok:\n              prompt: OK?\n              outputs: yes or no\n")+job("b", "reviewer", "end", "")),
			[]string{W + " factory.yaml:17", NC + " factory.yaml:19", G + " factory.yaml:28"}, nil},
	})
}

// scriptStage is a leaf stage "lint" (line 15) run by builder whose x-fctl
// (line 19) is xfctl, followed by extra lines (indented by 6).
func scriptStage(xfctl, extra string) map[string]string {
	return bpTree("lint", "    lint:\n      worker: builder\n      prompt: Lint.\n      to: end\n      x-fctl: "+xfctl+"\n"+extra)
}

// gate is a gate (indented by 8) with optional when and x-fctl lines.
func gate(name, when, xfctl string) string {
	s := "        " + name + ":\n          prompt: Check.\n          outputs: pass or fail\n"
	if when != "" {
		s += "          when: " + when + "\n"
	}
	if xfctl != "" {
		s += "          x-fctl: " + xfctl + "\n"
	}
	return s
}

func TestXFctlScripts(t *testing.T) {
	const (
		NL = "xfctl.script-not-leaf"
		MU = "xfctl.script-multiple"
		GW = "xfctl.script-gate-when"
		PA = "xfctl.script-path-absolute"
		PE = "xfctl.script-path-escapes"
		FM = "xfctl.script-file-missing"
		NX = "xfctl.script-not-executable"
	)
	withFile := func(files map[string]string) map[string]string {
		files["scripts/check.sh"] = "#!/bin/sh\nexit 0\n"
		return files
	}
	withExec := func(files map[string]string) map[string]string {
		files[execPrefix+"scripts/check.sh"] = "#!/bin/sh\nexit 0\n"
		return files
	}
	runBPCases(t, []bpCase{
		{name: "inline script stage", files: scriptStage("{script: make lint, timeout: 10m}", "")},
		{name: "file script stage", files: withExec(scriptStage("{script: {file: scripts/check.sh}}", ""))},
		{name: "inner dot-dot stays inside", files: withExec(scriptStage("{script: {file: scripts/../scripts/check.sh}}", ""))},
		{name: "script gate", files: bpTree("a", "    a:\n      worker: builder\n      prompt: A.\n      gates:\n"+gate("tests", "", "{script: make test}")+"      to: end\n")},
		{name: "human gate beside script gate", files: bpTree("a", "    a:\n      worker: builder\n      prompt: A.\n      gates:\n"+gate("approve", "the change is risky", "")+gate("tests", "", "{script: make test}")+"      to: end\n")},
		{name: "script on scope", files: bpTree("build", `    build:
      worker: builder
      x-fctl: {script: make check}
      start:
        to: a
      stages:
        a:
          worker: builder
          prompt: A.
          to: end
      to: end
`), want: []string{NL + " factory.yaml:17"}, contains: []string{`stage "build" is a nested scope`, `put it on a gate of "build"`}},
		{name: "script stage and script gate", files: scriptStage("{script: make lint}", "      gates:\n"+gate("tests", "", "{script: make test}")),
			want: []string{MU + " factory.yaml:24"}, contains: []string{`stage "lint" has 2 scripts (stage "lint" and gate "tests" of stage "lint")`}},
		{name: "two script gates", files: bpTree("a", "    a:\n      worker: builder\n      prompt: A.\n      gates:\n"+gate("unit", "", "{script: make unit}")+gate("e2e", "", "{script: make e2e}")+"      to: end\n"),
			want: []string{MU + " factory.yaml:26"}, contains: []string{`(gate "unit" of stage "a" and gate "e2e" of stage "a")`}},
		{name: "script gate with when", files: bpTree("a", "    a:\n      worker: builder\n      prompt: A.\n      gates:\n"+gate("tests", "code changed", "{script: make test}")+"      to: end\n"),
			want: []string{GW + " factory.yaml:22"}, contains: []string{"cannot have when", "exit 0 when there is nothing to check"}},
		{name: "human gate with when", files: bpTree("a", "    a:\n      worker: builder\n      prompt: A.\n      gates:\n"+gate("approve", "risky", "{}")+"      to: end\n")},
		{name: "absolute", files: scriptStage("{script: {file: /usr/local/bin/check}}", ""), want: []string{PA + " factory.yaml:19"}, contains: []string{`"/usr/local/bin/check" of stage "lint" is an absolute path`}},
		{name: "escapes", files: scriptStage("{script: {file: ../check.sh}}", ""), want: []string{PE + " factory.yaml:19"}, contains: []string{"outside the factory root"}},
		{name: "missing", files: scriptStage("{script: {file: scripts/none.sh}}", ""), want: []string{FM + " factory.yaml:19"}, contains: []string{"does not exist"}},
		{name: "directory", files: withFile(scriptStage("{script: {file: scripts}}", "")), want: []string{FM + " factory.yaml:19"}, contains: []string{"is a directory"}},
		{name: "not executable", files: withFile(scriptStage("{script: {file: scripts/check.sh}}", "")), want: []string{NX + " factory.yaml:19"}, contains: []string{"chmod +x scripts/check.sh"}},
		{name: "gate file missing", files: bpTree("a", "    a:\n      worker: builder\n      prompt: A.\n      gates:\n"+gate("tests", "", "{script: {file: scripts/none.sh}}")+"      to: end\n"),
			want: []string{FM + " factory.yaml:22"}, contains: []string{`of gate "tests" of stage "a"`}},
		{name: "scope file script checked too", files: bpTree("build", `    build:
      worker: builder
      x-fctl: {script: {file: scripts/none.sh}}
      start:
        to: a
      stages:
        a:
          worker: builder
          prompt: A.
          to: end
      to: end
`), want: []string{NL + " factory.yaml:17", FM + " factory.yaml:17"}},
	})
}

// routed is a leaf stage "a" (line 15) run by builder. stageX, when not "",
// is its x-fctl (line 18); extra lines (indented by 6) follow it; then a
// conditional to with one entry per edge: {target, x-fctl or ""}.
func routed(stageX, extra string, edges ...[2]string) map[string]string {
	s := "    a:\n      worker: builder\n      prompt: A.\n"
	if stageX != "" {
		s += "      x-fctl: " + stageX + "\n"
	}
	s += extra + "      to:\n"
	for i, e := range edges {
		s += "        - stage: " + e[0] + "\n          when: case " + string(rune('1'+i)) + "\n"
		if e[1] != "" {
			s += "          x-fctl: " + e[1] + "\n"
		}
	}
	return bpTree("a", s)
}

func TestXFctlExitCodes(t *testing.T) {
	const (
		WS = "xfctl.exit-code-without-script"
		MI = "xfctl.exit-code-missing"
		UR = "xfctl.exit-code-unreachable"
		IN = "xfctl.exit-codes-incomplete"
		I  = "xfctl.invalid-value"
		NL = "xfctl.script-not-leaf"
	)
	script := "{script: make check}"
	ec := func(v string) string { return "{exitCode: " + v + "}" }
	runBPCases(t, []bpCase{
		{"zero then any", routed(script, "", [2]string{"end", ec("0")}, [2]string{"a", ec("any")}), nil, nil},
		{"lists", routed(script, "", [2]string{"a", ec("[1, 2]")}, [2]string{"end", ec("0")}, [2]string{"end", ec("any")}), nil, nil},
		{"full list without any", routed(script, "", [2]string{"end", ec("0")}, [2]string{"a", ec("[" + func() string {
			var b strings.Builder
			for i := 1; i <= 255; i++ {
				if i > 1 {
					b.WriteString(", ")
				}
				b.WriteString(strconv.Itoa(i))
			}
			return b.String()
		}() + "]")}), nil, nil},
		{"single to with script", bpTree("a", "    a:\n      worker: builder\n      prompt: A.\n      x-fctl: {script: make check}\n      to: end\n"), nil, nil},
		{"script gate routes", routed("", "      gates:\n"+gate("tests", "", script), [2]string{"end", ec("0")}, [2]string{"a", ec("any")}), nil, nil},
		{"no script", routed("", "", [2]string{"end", ec("0")}, [2]string{"a", ""}),
			[]string{WS + " factory.yaml:21"}, []string{`edge 1 of stage "a" has exitCode, but stage "a" has no script`}},
		{"human gate is no script", routed("", "      gates:\n"+gate("approve", "", ""), [2]string{"end", ec("0")}),
			[]string{WS + " factory.yaml:25"}, nil},
		{"missing", routed(script, "", [2]string{"end", ec("0")}, [2]string{"a", ""}),
			[]string{MI + " factory.yaml:23"}, []string{`edge 2 of stage "a" has no exitCode, but the stage routes on the exit code of its script`}},
		{"missing on gate route", routed("", "      gates:\n"+gate("tests", "", script), [2]string{"end", ""}),
			[]string{MI + " factory.yaml:24"}, []string{`exit code of gate "tests"`}},
		{"unreachable", routed(script, "", [2]string{"end", ec("0")}, [2]string{"a", ec("any")}, [2]string{"end", ec("[1, 2]")}),
			[]string{UR + " factory.yaml:28"}, []string{`edge 3 of stage "a" can never be taken: every exit code it lists (1, 2)`}},
		{"unreachable repeat", routed(script, "", [2]string{"end", ec("[0, 1]")}, [2]string{"a", ec("1")}, [2]string{"end", ec("any")}),
			[]string{UR + " factory.yaml:25"}, nil},
		{"incomplete", routed(script, "", [2]string{"end", ec("0")}),
			[]string{IN + " factory.yaml:19"}, []string{"exit codes 1-255 of its script match no edge", "exitCode: any"}},
		{"incomplete gaps", routed(script, "", [2]string{"end", ec("0")}, [2]string{"a", ec("[2, 4, 5]")}),
			[]string{IN + " factory.yaml:19"}, []string{"exit codes 1, 3, 6-255"}},
		{"incomplete one", routed(script, "", [2]string{"end", ec("[" + func() string {
			var b strings.Builder
			for i := 0; i <= 254; i++ {
				if i > 0 {
					b.WriteString(", ")
				}
				b.WriteString(strconv.Itoa(i))
			}
			return b.String()
		}() + "]")}), []string{IN + " factory.yaml:19"}, []string{"exit code 255 of its script matches no edge"}},
		{"invalid exit code not counted", routed(script, "", [2]string{"end", ec("all")}, [2]string{"a", ec("any")}),
			[]string{I + " factory.yaml:22"}, nil},
		{"invalid script not counted", routed("{script: {}}", "", [2]string{"end", ec("0")}, [2]string{"a", ec("any")}),
			[]string{I + " factory.yaml:18"}, nil},
		{"script on scope", bpTree("build", `    build:
      worker: builder
      x-fctl: {script: make check}
      start:
        to: s
      stages:
        s:
          worker: builder
          prompt: S.
          to: end
      to:
        - stage: end
          when: done
          x-fctl: {exitCode: 0}
`), []string{NL + " factory.yaml:17"}, nil},
	})
}

func TestCodeRanges(t *testing.T) {
	for _, tc := range []struct {
		in   []int
		want string
	}{
		{[]int{255}, "255"},
		{[]int{1, 2}, "1-2"},
		{[]int{1, 3, 4, 5, 9}, "1, 3-5, 9"},
	} {
		if got := codeRanges(tc.in); got != tc.want {
			t.Errorf("codeRanges(%v) = %q, want %q", tc.in, got, tc.want)
		}
	}
}
