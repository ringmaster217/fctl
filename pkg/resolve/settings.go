package resolve

// Setting is one row of a configuration, in a fixed order.
type Setting struct {
	Key    string
	State  State
	Value  any // when Set: string, []string, HarnessAuth, []MCPServer, NetworkPolicy or []Hook; nil otherwise
	Source Source
}

func setting[T any](key string, v Value[T]) Setting {
	s := Setting{Key: key, State: v.State, Source: v.Source}
	if v.State == Set {
		s.Value = v.Value
	}
	return s
}

// Settings returns the harness, runner, secrets, mcpServers, networkPolicy and
// hooks rows, with the keys harness.type, harness.model, harness.reasoningLevel,
// harness.auth, runner, secrets, mcpServers, networkPolicy, hooks and
// factoryHooks, in that order.
func (c *Config) Settings() []Setting {
	return []Setting{
		setting("harness.type", c.Harness.Type),
		setting("harness.model", c.Harness.Model),
		setting("harness.reasoningLevel", c.Harness.ReasoningLevel),
		setting("harness.auth", c.Harness.Auth),
		setting("runner", c.Runner),
		setting("secrets", c.Secrets),
		setting("mcpServers", c.MCPServers),
		setting("networkPolicy", c.NetworkPolicy),
		setting("hooks", c.Hooks),
		setting("factoryHooks", c.FactoryHooks),
	}
}

// Settings returns the rows model, runner, secrets and mcpServers, in that order.
func (c *ScorerConfig) Settings() []Setting {
	return []Setting{
		setting("model", c.Model),
		setting("runner", c.Runner),
		setting("secrets", c.Secrets),
		setting("mcpServers", c.MCPServers),
	}
}

// EffectiveHooks returns the worker's own hooks followed by the factory's
// (SPEC §4 hook order), as a new slice.
func (c *Config) EffectiveHooks() []Hook {
	out := []Hook{}
	if h, ok := c.Hooks.Get(); ok {
		out = append(out, h...)
	}
	if h, ok := c.FactoryHooks.Get(); ok {
		out = append(out, h...)
	}
	return out
}
