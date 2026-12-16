package validate

import "testing"

func TestInvariantsRunners(t *testing.T) {
	const linux = "platform:\n  linux:\n    dockerImage: ubuntu:24.04\n"
	runInvCases(t, []invCase{
		{name: "six levels", files: tree(map[string]string{
			"factory.yaml": "schemaVersion: \"0.2.0\"\nname: f\nrepositories:\n  - owner: acme\n    name: app\n" +
				"workerDefaults:\n  runner: r1\n  harness:\n    type: claude-code\n    model: m\n" +
				"scorerDefaults:\n  model: m\n  runner: r2\n",
			"workers/foreman/worker.md":   "---\nworkerRole: foreman\nrunner: r3\n---\nGo.\n",
			"automations/a/automation.md": "---\nrunner: r4\ntriggers:\n  - provider: github\n    event: issue_labeled\n---\nGo.\n",
			"scorers/s/scorer.md":         "---\nname: S\nscopeMode: task\nrunner: r5\nlabels:\n  - value: a\n    score: 1\n  - value: b\n    score: 0\npassingScore: 1\n---\nRate.\n",
			"benchmarks/b/suite.yaml":     "name: B\nscopeMode: task\ncorrectnessScorer:\n  runner: r6\n",
		}), want: []string{
			"runner.not-found automations/a/automation.md:2",
			"runner.not-found benchmarks/b/suite.yaml:4",
			"runner.not-found factory.yaml:7",
			"runner.not-found factory.yaml:13",
			"runner.not-found scorers/s/scorer.md:4",
			"runner.not-found workers/foreman/worker.md:3",
		}},
		{name: "null inherits", files: tree(map[string]string{
			"workers/foreman/worker.md": "---\nworkerRole: foreman\nrunner: null\n---\nGo.\n"}),
			want: []string{}},
		{name: "broken runner still exists", files: tree(map[string]string{
			"runners/linux.yaml":        "platform: 5\n",
			"workers/foreman/worker.md": "---\nworkerRole: foreman\nrunner: linux\n---\nGo.\n"}),
			want: []string{"schema.wrong-type runners/linux.yaml:1"}},
		{name: "typo suggests", files: tree(map[string]string{
			"runners/linux.yaml":        linux,
			"workers/foreman/worker.md": "---\nworkerRole: foreman\nrunner: linx\n---\nGo.\n"}),
			want: []string{"runner.not-found workers/foreman/worker.md:3"}, contains: []string{`did you mean "linux"?`}},
	})
}
