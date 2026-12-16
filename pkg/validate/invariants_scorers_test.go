package validate

import "testing"

func scorerMD(workers, labels, passing, body string) string {
	return "---\nname: Q\n" + workers + "labels:\n" + labels + "passingScore: " + passing + "\n---\n" + body
}

func lbl(v, score string) string { return "  - value: " + v + "\n    score: " + score + "\n" }

func TestInvariantsScorers(t *testing.T) {
	const w = "workers: [foreman]\n"
	good := lbl("a", "1") + lbl("b", "0")
	runInvCases(t, []invCase{
		{name: "whitespace body", files: tree(map[string]string{"scorers/q/scorer.md": scorerMD(w, good, "0.5", "  \n\n")}),
			want: []string{"scorer.rubric-empty scorers/q/scorer.md:10"}},
		{name: "three same names", files: tree(map[string]string{
			"scorers/a/scorer.md": scorerMD(w, good, "0.5", "R\n"),
			"scorers/b/scorer.md": scorerMD(w, good, "0.5", "R\n"),
			"scorers/c/scorer.md": scorerMD(w, good, "0.5", "R\n")}),
			want: []string{"scorer.name-duplicate scorers/b/scorer.md:2", "scorer.name-duplicate scorers/c/scorer.md:2"}},
		{name: "one unknown worker", files: tree(map[string]string{"scorers/q/scorer.md": scorerMD("workers: [foreman, ghost]\n", good, "0.5", "R\n")}),
			want: []string{"scorer.worker-not-found scorers/q/scorer.md:3"}},
		{name: "stages under extends", files: tree(map[string]string{
			"factory.yaml":        baseFactory + "blueprint:\n  extends: warp/core@^1\n",
			"scorers/q/scorer.md": scorerMD("stages: [anything]\n", good, "0.5", "R\n")}),
			want: []string{}},
		{name: "boundary passes", files: tree(map[string]string{"scorers/q/scorer.md": scorerMD(w, lbl("a", "0.5")+lbl("b", "0"), "0.5", "R\n")}),
			want: []string{}},
		{name: "all pass", files: tree(map[string]string{"scorers/q/scorer.md": scorerMD(w, lbl("a", "1")+lbl("b", "0.7"), "0.5", "R\n")}),
			want: []string{"scorer.labels-one-sided scorers/q/scorer.md:9"}, contains: []string{"no label scores below passingScore 0.5"}},
		{name: "all fail", files: tree(map[string]string{"scorers/q/scorer.md": scorerMD(w, lbl("a", "0.1")+lbl("b", "0"), "0.5", "R\n")}),
			want: []string{"scorer.labels-one-sided scorers/q/scorer.md:9"}, contains: []string{"no label scores at or above passingScore 0.5"}},
		{name: "three equal labels", files: tree(map[string]string{"scorers/q/scorer.md": scorerMD(w, lbl("a", "1")+lbl("a", "0")+lbl("a", "0"), "0.5", "R\n")}),
			want: []string{"scorer.label-duplicate scorers/q/scorer.md:7", "scorer.label-duplicate scorers/q/scorer.md:9"}},
	})
}
