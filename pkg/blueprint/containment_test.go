package blueprint_test

import (
	"slices"
	"testing"
)

// scopeYAML renders a nested scope stage named name, staffed by worker, with
// one leaf and the given nested scopes before it. depth is the indent in spaces.
func scopeYAML(depth int, name, worker, inner string) string {
	pad := func(n int) string { return spaces(depth + n) }
	s := pad(0) + name + ":\n" + pad(2) + "worker: " + worker + "\n" + pad(2) + "start:\n" + pad(4) + "to: " + name + "-leaf\n" + pad(2) + "stages:\n"
	s += inner
	s += pad(4) + name + "-leaf:\n" + pad(6) + "worker: " + worker + "\n" + pad(6) + "prompt: Do it.\n" + pad(6) + "to: end\n"
	s += pad(2) + "to: end\n"
	return s
}

func spaces(n int) string {
	b := make([]byte, n)
	for i := range b {
		b[i] = ' '
	}
	return string(b)
}

// rootBP wraps stage YAML (indented 4) in a root scope whose start enters the first stage.
func rootBP(first, stages string) string {
	return "blueprint:\n  worker: foreman\n  start:\n    to: " + first + "\n  stages:\n" + stages
}

func TestContainmentViolations(t *testing.T) {
	type viol struct {
		stage, worker, ancestor string
	}
	tests := []struct {
		name string
		yaml string
		want []viol
	}{
		{"sibling scopes both staffed by builder",
			rootBP("a", scopeYAML(4, "a", "builder", "")+scopeYAML(4, "b", "builder", "")), nil},
		{"builder scope inside builder scope",
			rootBP("a", scopeYAML(4, "a", "builder", scopeYAML(8, "b", "builder", ""))),
			[]viol{{"b", "builder", "a"}}},
		{"builder reviewer builder chain",
			rootBP("a", scopeYAML(4, "a", "builder", scopeYAML(8, "b", "reviewer", scopeYAML(12, "c", "builder", "")))),
			[]viol{{"c", "builder", "a"}}},
		{"repeat nested deeper names the nearest ancestor",
			rootBP("a", scopeYAML(4, "a", "builder", scopeYAML(8, "b", "builder", scopeYAML(12, "c", "builder", "")))),
			[]viol{{"b", "builder", "a"}, {"c", "builder", "b"}}},
		{"opposite order in separate branches is valid",
			rootBP("a", scopeYAML(4, "a", "builder", scopeYAML(8, "b", "reviewer", ""))+scopeYAML(4, "c", "reviewer", scopeYAML(8, "d", "builder", ""))), nil},
		{"root worker is left to foreman-nested",
			rootBP("a", scopeYAML(4, "a", "foreman", scopeYAML(8, "b", "foreman", ""))), nil},
		{"two independent repeats in document order",
			rootBP("a", scopeYAML(4, "a", "builder", scopeYAML(8, "b", "builder", ""))+scopeYAML(4, "c", "reviewer", scopeYAML(8, "d", "reviewer", ""))),
			[]viol{{"b", "builder", "a"}, {"d", "reviewer", "c"}}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			g := graphFromYAML(t, tt.yaml)
			var got []viol
			for _, v := range g.ContainmentViolations() {
				got = append(got, viol{v.Stage.Name, v.Worker, v.Ancestor.Name()})
			}
			if !slices.Equal(got, tt.want) {
				t.Errorf("got %v, want %v", got, tt.want)
			}
		})
	}
}
