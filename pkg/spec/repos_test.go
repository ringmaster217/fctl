package spec

import (
	"reflect"
	"testing"

	"github.com/ringmaster217/fctl/pkg/diag"
)

var posZero diag.Pos

func repo(owner, name, forge string) Repository {
	r := Repository{Owner: FieldOf(owner, posZero, posZero), Name: FieldOf(name, posZero, posZero)}
	if forge != "" {
		r.CodeForge = FieldOf(forge, posZero, posZero)
	}
	return r
}

func manifestWith(forges []string, repos ...Repository) *Manifest {
	m := &Manifest{Repositories: FieldOf(repos, posZero, posZero)}
	if forges != nil {
		var fs []Field[string]
		for _, f := range forges {
			fs = append(fs, FieldOf(f, posZero, posZero))
		}
		m.CodeForges = FieldOf(fs, posZero, posZero)
	}
	return m
}

func TestEffectiveForge(t *testing.T) {
	cases := []struct {
		name string
		m    *Manifest
		r    Repository
		want string
	}{
		{"single forge inherited", manifestWith([]string{"github"}), repo("a", "b", ""), "github"},
		{"own forge wins", manifestWith([]string{"github"}), repo("a", "b", "gitlab"), "gitlab"},
		{"several forges: unknown", manifestWith([]string{"github", "gitlab"}), repo("a", "b", ""), ""},
		{"no forges: unknown", manifestWith(nil), repo("a", "b", ""), ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := c.m.EffectiveForge(c.r); got != c.want {
				t.Errorf("got %q, want %q", got, c.want)
			}
		})
	}
}

func TestMatchRepos(t *testing.T) {
	two := []string{"github", "gitlab"}
	cases := []struct {
		name  string
		m     *Manifest
		forge string
		want  []int
	}{
		{"single forge inherited, no forge in ref", manifestWith([]string{"github"}, repo("a", "b", "")), "", []int{0}},
		{"single forge inherited, ref names it", manifestWith([]string{"github"}, repo("a", "b", "")), "github", []int{0}},
		{"single forge inherited, ref names another", manifestWith([]string{"github"}, repo("a", "b", "")), "gitlab", nil},
		{"two forges, ref without forge matches both", manifestWith(two, repo("a", "b", "github"), repo("a", "b", "gitlab")), "", []int{0, 1}},
		{"two forges, ref with forge matches one", manifestWith(two, repo("a", "b", "github"), repo("a", "b", "gitlab")), "gitlab", []int{1}},
		{"unknown forge matches any named forge", manifestWith(nil, repo("a", "b", "")), "gitlab", []int{0}},
		{"no owner/name match", manifestWith(nil, repo("a", "b", "")), "", nil},
		{"duplicates in order", manifestWith(nil, repo("a", "b", ""), repo("x", "y", ""), repo("a", "b", "")), "", []int{0, 2}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			owner, name := "a", "b"
			if c.name == "no owner/name match" {
				owner = "zzz"
			}
			if got := c.m.MatchRepos(owner, name, c.forge); !reflect.DeepEqual(got, c.want) {
				t.Errorf("got %v, want %v", got, c.want)
			}
		})
	}
}
