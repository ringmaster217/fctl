package validate

import (
	"os"
	"testing"
)

func TestInvariantsWorkers(t *testing.T) {
	extendsBP, err := os.ReadFile("../spec/testdata/decode/blueprint-extends/factory.yaml")
	if err != nil {
		t.Fatal(err)
	}
	runInvCases(t, []invCase{
		{name: "no workers", files: tree(map[string]string{"workers/foreman/worker.md": "-"}),
			want: []string{"worker.none :0"}},
		{name: "only foreman is broken", files: tree(map[string]string{
			"workers/foreman/worker.md": "---\nworkerRoel: foreman\n---\nGo.\n"}),
			want: []string{"schema.unknown-key workers/foreman/worker.md:2"}},
		{name: "two foremen and a broken worker", files: tree(map[string]string{
			"workers/lead/worker.md": foremanMD,
			"workers/bad/worker.md":  "---\nworkerRoel: x\n---\nGo.\n"}),
			want: []string{"schema.unknown-key workers/bad/worker.md:2",
				"worker.foreman-duplicate workers/foreman/worker.md:2",
				"worker.foreman-duplicate workers/lead/worker.md:2"}},
		{name: "extends hides the role", files: tree(map[string]string{
			"workers/foreman/worker.md": "---\nextends: warp/core/task-worker@^1\n---\nGo.\n"}),
			want: []string{}},
		{name: "spawnableBy broken worker still exists", files: tree(map[string]string{
			"workers/builder/worker.md": "---\nspawnableBy: [ghost]\n---\nGo.\n",
			"workers/ghost/worker.md":   "---\nworkerRoel: x\n---\nGo.\n"}),
			want: []string{"schema.unknown-key workers/ghost/worker.md:2"}},
		{name: "empty spawnableBy with blueprint", files: tree(map[string]string{
			"factory.yaml":              withBlueprint(),
			"workers/builder/worker.md": "---\nspawnableBy: []\n---\nGo.\n"}),
			want: []string{"worker.spawnable-with-blueprint workers/builder/worker.md:2"}},
		{name: "spawnableBy with blueprint extends", files: tree(map[string]string{
			"factory.yaml":              string(extendsBP),
			"workers/builder/worker.md": "---\nspawnableBy: []\n---\nGo.\n"}),
			want: []string{"worker.spawnable-with-blueprint workers/builder/worker.md:2"}},
		{name: "unknown name next to blueprint", files: tree(map[string]string{
			"factory.yaml":              withBlueprint(),
			"workers/builder/worker.md": "---\nspawnableBy: [ghost]\n---\nGo.\n"}),
			want: []string{"worker.spawnable-with-blueprint workers/builder/worker.md:2",
				"worker.spawnable-unknown workers/builder/worker.md:2"}},
		{name: "broken factory.yaml skips count checks", files: tree(map[string]string{
			"factory.yaml":              baseFactory + "bogus: 1\n",
			"workers/foreman/worker.md": "-",
			"workers/builder/worker.md": "---\nspawnableBy: [ghost]\n---\nGo.\n"}),
			want: []string{"schema.unknown-key factory.yaml:10", "worker.spawnable-unknown workers/builder/worker.md:2"}},
	})
}
