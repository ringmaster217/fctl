package resolve

import (
	"fmt"
	"strings"

	"github.com/ringmaster217/fctl/pkg/diag"
	"github.com/ringmaster217/fctl/pkg/spec"
)

// ImplicitConfiguration names the one configuration of a benchmark suite
// that declares none: the factory as it is.
const ImplicitConfiguration = "factory"

// levelConfigurationPrefix starts the level of a benchmark configuration's
// override: "benchmark configuration <name>".
const levelConfigurationPrefix = "benchmark configuration "

// ConfigurationLevel is the cascade level of a benchmark configuration's
// worker overrides, above the worker.
func ConfigurationLevel(name string) Level { return Level(levelConfigurationPrefix + name) }

// IsConfigurationLevel reports whether l is a benchmark configuration's level.
func IsConfigurationLevel(l Level) bool {
	return strings.HasPrefix(string(l), levelConfigurationPrefix)
}

// WorkerOverride is one worker override of a benchmark configuration. Model
// sets the harness model and keeps the type; Harness replaces type, model
// and auth as a group.
type WorkerOverride struct {
	Worker  string
	Model   *string
	Harness *HarnessOverride
	Pos     diag.Pos // where the override is written; zero when unknown (a stored run)
}

// HarnessOverride is a configuration's harness for a worker.
type HarnessOverride struct {
	Type  string
	Model string
	Auth  *HarnessAuth // nil: no auth (an inherited one is cleared)
}

// Configurations returns a suite's configuration names, in order: the
// implicit "factory" when it declares none.
func Configurations(s *spec.BenchmarkSuite) []string {
	cs := s.Configurations.Value()
	if len(cs) == 0 {
		return []string{ImplicitConfiguration}
	}
	out := make([]string, 0, len(cs))
	for _, c := range cs {
		out = append(out, c.Name.Value())
	}
	return out
}

// ConfigurationOverrides returns the worker overrides of a suite's
// configuration. The implicit configuration has none.
func ConfigurationOverrides(s *spec.BenchmarkSuite, name string) ([]WorkerOverride, error) {
	cs := s.Configurations.Value()
	if len(cs) == 0 && name == ImplicitConfiguration {
		return nil, nil
	}
	for _, c := range cs {
		if c.Name.Value() != name {
			continue
		}
		var out []WorkerOverride
		for _, wo := range c.Workers.Value() {
			o := WorkerOverride{Worker: wo.Worker.Value(), Pos: wo.Pos}
			if m, ok := wo.Model.Get(); ok {
				o.Model = &m
				o.Pos = wo.Model.KeyPos()
			}
			if h, ok := wo.Harness.Get(); ok {
				ho := &HarnessOverride{Type: h.Type.Value(), Model: h.Model.Value()}
				if a, ok := h.Auth.Get(); ok {
					auth := harnessAuth(a)
					ho.Auth = &auth
				}
				o.Harness = ho
				o.Pos = wo.Harness.KeyPos()
			}
			out = append(out, o)
		}
		return out, nil
	}
	return nil, fmt.Errorf("suite %s has no configuration %q", s.Name.Value(), name)
}

// ApplyConfiguration returns r with a suite configuration's worker
// overrides applied (see ApplyOverrides).
func ApplyConfiguration(r *Resolution, s *spec.BenchmarkSuite, name string) (*Resolution, error) {
	ovs, err := ConfigurationOverrides(s, name)
	if err != nil {
		return nil, err
	}
	return ApplyOverrides(r, name, ovs)
}

// ApplyOverrides returns a copy of r whose overridden workers carry the
// overrides at level "benchmark configuration <name>". r is not changed;
// workers without an override are shared. Automations keep the
// configuration-free values: benchmarks never fire them.
func ApplyOverrides(r *Resolution, name string, ovs []WorkerOverride) (*Resolution, error) {
	if len(ovs) == 0 {
		return r, nil
	}
	out := *r
	out.Workers = make([]*Worker, len(r.Workers))
	copy(out.Workers, r.Workers)
	level := ConfigurationLevel(name)
	for _, o := range ovs {
		i := -1
		for j, w := range out.Workers {
			if w.Name == o.Worker {
				i = j
			}
		}
		if i < 0 {
			return nil, fmt.Errorf("configuration %s overrides worker %q, which does not exist", name, o.Worker)
		}
		w := *out.Workers[i]
		w.Config.Harness = overrideHarness(w.Config.Harness, o, Source{Level: level, Pos: o.Pos})
		out.Workers[i] = &w
	}
	return &out, nil
}

func overrideHarness(h Harness, o WorkerOverride, src Source) Harness {
	if o.Model != nil {
		h.Model = Value[string]{State: Set, Value: *o.Model, Source: src}
	}
	if x := o.Harness; x != nil {
		h.Type = Value[string]{State: Set, Value: x.Type, Source: src}
		h.Model = Value[string]{State: Set, Value: x.Model, Source: src}
		switch {
		case x.Auth != nil:
			h.Auth = Value[HarnessAuth]{State: Set, Value: *x.Auth, Source: src}
		case h.Auth.State != Unset:
			h.Auth = Value[HarnessAuth]{State: Cleared, Source: src}
		}
	}
	return h
}
