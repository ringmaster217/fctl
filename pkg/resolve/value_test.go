package resolve_test

import (
	"encoding/json"
	"testing"

	"github.com/ringmaster217/fctl/pkg/diag"
	"github.com/ringmaster217/fctl/pkg/resolve"
)

func TestStateText(t *testing.T) {
	for s, want := range map[resolve.State]string{resolve.Unset: "unset", resolve.Set: "set", resolve.Cleared: "cleared"} {
		if s.String() != want {
			t.Errorf("String(%d) = %q", s, s.String())
		}
		b, err := s.MarshalText()
		if err != nil || string(b) != want {
			t.Errorf("MarshalText(%d) = %q, %v", s, b, err)
		}
	}
	if _, err := resolve.State(9).MarshalText(); err == nil {
		t.Error("State(9) marshalled")
	}
	if got := resolve.State(9).String(); got != "state(9)" {
		t.Errorf("String(9) = %q", got)
	}
}

func TestSourceStrings(t *testing.T) {
	cases := []struct {
		name     string
		s        resolve.Source
		loc, str string
	}{
		{"zero", resolve.Source{}, "", ""},
		{"file only", resolve.Source{Level: resolve.LevelFactory, Pos: diag.Pos{File: "skills/go/SKILL.md"}}, "skills/go/SKILL.md", "skills/go/SKILL.md (factory)"},
		{"file and line", resolve.Source{Level: resolve.LevelWorker, Pos: diag.Pos{File: "w.md", Line: 3}}, "w.md:3", "w.md:3 (worker)"},
		{"full", resolve.Source{Level: resolve.LevelWorkerDefaults, Pos: diag.Pos{File: "factory.yaml", Line: 21, Column: 3}}, "factory.yaml:21:3", "factory.yaml:21:3 (workerDefaults)"},
		{"shorthand", resolve.Source{Level: resolve.LevelWorker, Pos: diag.Pos{File: "workers/builder/worker.md", Line: 3, Column: 1}, Shorthand: true}, "workers/builder/worker.md:3:1", "workers/builder/worker.md:3:1 (worker, model shorthand)"},
		{"default", resolve.Source{Level: resolve.LevelDefault, Pos: diag.Pos{File: "workers/foreman/worker.md", Line: 2, Column: 1}}, "workers/foreman/worker.md:2:1", "workers/foreman/worker.md:2:1 (default)"},
	}
	for _, c := range cases {
		if got := c.s.Location(); got != c.loc {
			t.Errorf("%s: Location = %q, want %q", c.name, got, c.loc)
		}
		if got := c.s.String(); got != c.str {
			t.Errorf("%s: String = %q, want %q", c.name, got, c.str)
		}
	}
}

func TestValueJSON(t *testing.T) {
	src := resolve.Source{Level: resolve.LevelWorker, Pos: diag.Pos{File: "w.md", Line: 3, Column: 1, Pointer: "/model"}, Shorthand: true}
	const srcJSON = `{"level":"worker","file":"w.md","line":3,"column":1,"pointer":"/model","shorthand":true}`
	marshal := func(v any) string {
		t.Helper()
		b, err := json.Marshal(v)
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	cases := []struct{ name, got, want string }{
		{"unset", marshal(resolve.Value[string]{}), `{"state":"unset"}`},
		{"set empty string", marshal(resolve.Value[string]{State: resolve.Set, Source: src}), `{"state":"set","value":"","source":` + srcJSON + `}`},
		{"cleared", marshal(resolve.Value[string]{State: resolve.Cleared, Source: src}), `{"state":"cleared","source":` + srcJSON + `}`},
		{"empty policy", marshal(resolve.Value[resolve.NetworkPolicy]{State: resolve.Set, Source: src}), `{"state":"set","value":{},"source":` + srcJSON + `}`},
		{"pointer receiver", marshal(&resolve.Value[string]{}), `{"state":"unset"}`},
	}
	for _, c := range cases {
		if c.got != c.want {
			t.Errorf("%s:\n got %s\nwant %s", c.name, c.got, c.want)
		}
	}
}

func TestValueGet(t *testing.T) {
	if _, ok := (resolve.Value[string]{State: resolve.Cleared, Value: "x"}).Get(); ok {
		t.Error("Get on a cleared value reported ok")
	}
	if v, ok := (resolve.Value[string]{State: resolve.Set, Value: "x"}).Get(); !ok || v != "x" {
		t.Errorf("Get = %q, %v", v, ok)
	}
}
