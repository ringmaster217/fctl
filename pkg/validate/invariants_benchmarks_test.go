package validate

import "testing"

func TestInvariantsBenchmarks(t *testing.T) {
	const task = "title: T\nprompt: Fix it.\nsuccessCriteria: It works.\n"
	suite := func(extra string) string { return "name: S\nworker: foreman\n" + extra }
	runInvCases(t, []invCase{
		{name: "typo in task slug", files: tree(map[string]string{
			"benchmarks/s/suite.yaml":       suite("tasks: [frist]\n"),
			"benchmarks/s/tasks/first.yaml": task}),
			want:     []string{"benchmark.task-unlisted benchmarks/s/suite.yaml:3", "benchmark.task-file-missing benchmarks/s/suite.yaml:3"},
			contains: []string{`did you mean "first"?`}},
		{name: "no tasks key", files: tree(map[string]string{
			"benchmarks/s/suite.yaml":        suite(""),
			"benchmarks/s/tasks/first.yaml":  task,
			"benchmarks/s/tasks/second.yaml": task}),
			want: []string{"benchmark.task-unlisted benchmarks/s/suite.yaml:1", "benchmark.task-unlisted benchmarks/s/suite.yaml:1"}},
		{name: "listed task fails schema", files: tree(map[string]string{
			"benchmarks/s/suite.yaml":       suite("tasks: [first]\n"),
			"benchmarks/s/tasks/first.yaml": "title: T\n"}),
			want: []string{"schema.missing-key benchmarks/s/tasks/first.yaml:1"}},
		{name: "suite fails schema", files: tree(map[string]string{
			"benchmarks/s/suite.yaml":       "name: S\n",
			"benchmarks/s/tasks/first.yaml": task}),
			want: []string{"schema.missing-key benchmarks/s/suite.yaml:1"}},
		{name: "duplicate configuration and unknown worker", files: tree(map[string]string{
			"benchmarks/s/suite.yaml": suite("configurations:\n  - name: a\n    workers:\n      - worker: ghost\n        model: m\n  - name: a\n    workers:\n      - worker: foreman\n        model: m\n")}),
			want: []string{"benchmark.configuration-worker-not-found benchmarks/s/suite.yaml:6", "benchmark.configuration-name-duplicate benchmarks/s/suite.yaml:8"}},
		{name: "stage under imports", files: tree(map[string]string{
			"factory.yaml":            baseFactory + "blueprint:\n  extends: warp/core@^1\n",
			"benchmarks/s/suite.yaml": "name: S\nstage: anything\n"}),
			want: []string{}},
	})
}

func TestInvariantsGraceful(t *testing.T) {
	runInvCases(t, []invCase{
		{name: "unsupported version", files: map[string]string{"factory.yaml": "schemaVersion: \"0.3.0\"\nname: f\n"},
			want: []string{"schema.version-unsupported factory.yaml:1"}},
		{name: "broken manifest, duplicate scorers", files: tree(map[string]string{
			"factory.yaml":        baseFactory + "bogus: 1\n",
			"scorers/a/scorer.md": scorerMD("stages: [x]\n", lbl("a", "1")+lbl("b", "0"), "0.5", "R\n"),
			"scorers/b/scorer.md": scorerMD("stages: [x]\n", lbl("a", "1")+lbl("b", "0"), "0.5", "R\n")}),
			want: []string{"schema.unknown-key factory.yaml:10", "scorer.name-duplicate scorers/b/scorer.md:2"}},
	})
}
