package resolve

import (
	"slices"
	"strings"

	"github.com/ringmaster217/fctl/pkg/diag"
	"github.com/ringmaster217/fctl/pkg/spec"
)

// skillsFor returns the skills worker sees, sorted by name: its own
// (workers/<worker>/skills/**) win over factory ones (skills/**) on a name
// collision; within one scope the first by path wins. Losers go in Shadows.
func skillsFor(entries []spec.Entry, worker string) []Skill {
	out := []Skill{}
	idx := map[string]int{}
	pass := func(level Level, owner string) {
		for _, e := range entries {
			if e.Owner != owner {
				continue
			}
			src := Source{Level: level, Pos: diag.Pos{File: e.Path}}
			if i, ok := idx[e.Name]; ok {
				out[i].Shadows = append(out[i].Shadows, src)
				continue
			}
			idx[e.Name] = len(out)
			out = append(out, Skill{Name: e.Name, Source: src})
		}
	}
	pass(LevelWorker, worker)
	pass(LevelFactory, "")
	slices.SortFunc(out, func(a, b Skill) int { return strings.Compare(a.Name, b.Name) })
	return out
}
