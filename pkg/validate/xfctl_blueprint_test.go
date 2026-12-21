package validate

import (
	"slices"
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

func runBPCases(t *testing.T, cases []bpCase) {
	t.Helper()
	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			ds := xfctlOnly(t, tt.files)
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
