package validate

import (
	"os"
	"testing"
)

func autoMD(front string) string {
	return "---\n" + front + "---\nGo.\n"
}

const gh = "  - provider: github\n    event: issue_labeled\n"

func sched(name string) string {
	s := "  - provider: schedule\n    event: cron_fired\n    schedule:\n"
	switch name {
	case "":
	case "NULL":
		s += "      name: null\n"
	case "BLANK":
		s += "      name: \"\"\n"
	default:
		s += "      name: " + name + "\n"
	}
	return s + "      cron: \"0 3 * * *\"\n"
}

func TestInvariantsAutomations(t *testing.T) {
	extendsBP, err := os.ReadFile("../spec/testdata/decode/blueprint-extends/factory.yaml")
	if err != nil {
		t.Fatal(err)
	}
	importedScope := baseFactory + `blueprint:
  worker: foreman
  start:
    to: engineering
  stages:
    engineering:
      extends: warp/core@^1
      to: end
`
	nestedBP := baseFactory + `blueprint:
  worker: foreman
  start:
    to: outer
  stages:
    outer:
      worker: builder
      start:
        to: inner
      stages:
        inner:
          worker: builder
          prompt: Do it.
          to: end
      to: end
`
	stageAuto := func(stage string) string { return autoMD("stage: " + stage + "\ntriggers:\n" + gh) }
	at := func(name, body string) map[string]string {
		return map[string]string{"automations/" + name + "/automation.md": body}
	}
	merge := func(ms ...map[string]string) map[string]string {
		out := map[string]string{}
		for _, m := range ms {
			for k, v := range m {
				out[k] = v
			}
		}
		return out
	}
	runInvCases(t, []invCase{
		{name: "stage with blueprint extends", files: tree(merge(map[string]string{"factory.yaml": string(extendsBP)}, at("a", stageAuto("anything")))), want: []string{}},
		{name: "stage under imported scope", files: tree(merge(map[string]string{"factory.yaml": importedScope}, at("a", stageAuto("anything")))), want: []string{}},
		{name: "nested stage", files: tree(merge(map[string]string{"factory.yaml": nestedBP}, at("a", stageAuto("inner")), map[string]string{"workers/builder/worker.md": builderMD})), want: []string{}},
		{name: "neither worker nor stage", files: tree(at("a", autoMD("triggers:\n"+gh))), want: []string{}},
		{name: "no blueprint only reports no-blueprint", files: tree(at("a", stageAuto("triage"))),
			want: []string{"automation.no-blueprint automations/a/automation.md:2"}},
		{name: "three unnamed", files: tree(at("a", autoMD("triggers:\n"+sched("")+sched("")+sched("")))),
			want:     []string{"automation.schedule-name-missing automations/a/automation.md:10", "automation.schedule-name-missing automations/a/automation.md:14"},
			contains: []string{"at line 6"}},
		{name: "null and blank count as unnamed", files: tree(at("a", autoMD("triggers:\n"+sched("NULL")+sched("BLANK")))),
			want: []string{"automation.schedule-name-missing automations/a/automation.md:11"}},
		{name: "duplicate a a b", files: tree(at("a", autoMD("triggers:\n"+sched("a")+sched("a")+sched("b")))),
			want: []string{"automation.schedule-name-duplicate automations/a/automation.md:11"}},
		{name: "github trigger ignored", files: tree(at("a", autoMD("triggers:\n"+gh+gh+sched("")))), want: []string{}},
	})
}
