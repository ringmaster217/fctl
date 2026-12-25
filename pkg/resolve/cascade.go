package resolve

import (
	"github.com/ringmaster217/fctl/pkg/harness"
	"github.com/ringmaster217/fctl/pkg/spec"
)

func sourceOf[T any](level Level, f spec.Field[T]) Source {
	return Source{Level: level, Pos: f.KeyPos()}
}

func same[T any](v T) T { return v }

// nullable applies one level of a nullable override (SPEC §4: model, runner,
// networkPolicy, harness.type; harness.model per common.schema.json): a set
// value replaces, null and absent inherit.
func nullable[T, U any](cur Value[U], f spec.Field[T], level Level, conv func(T) U) Value[U] {
	if v, ok := f.Get(); ok {
		return Value[U]{State: Set, Value: conv(v), Source: sourceOf(level, f)}
	}
	return cur
}

// clearable applies one level of a clearable field (harness.reasoningLevel,
// harness.auth): null clears, a set value replaces unless clears(v) says it is
// a clearing value (reasoningLevel ""), absent inherits.
func clearable[T, U any](cur Value[U], f spec.Field[T], level Level, conv func(T) U, clears func(T) bool) Value[U] {
	switch f.State() {
	case spec.FieldNull:
		return Value[U]{State: Cleared, Source: sourceOf(level, f)}
	case spec.FieldSet:
		v := f.Value()
		if clears != nil && clears(v) {
			return Value[U]{State: Cleared, Source: sourceOf(level, f)}
		}
		return Value[U]{State: Set, Value: conv(v), Source: sourceOf(level, f)}
	}
	return cur
}

// collection applies one level of a list or map (secrets, mcpServers, hooks):
// a non-empty value replaces, an empty one clears, absent inherits. The
// schemas never allow null here; a null is treated like absent.
func collection[T, U any](cur Value[U], f spec.Field[T], level Level, conv func(T) U, empty func(T) bool) Value[U] {
	v, ok := f.Get()
	if !ok {
		return cur
	}
	if empty(v) {
		return Value[U]{State: Cleared, Source: sourceOf(level, f)}
	}
	return Value[U]{State: Set, Value: conv(v), Source: sourceOf(level, f)}
}

func emptyStrs(s []spec.Field[string]) bool    { return len(s) == 0 }
func emptyMCP(m spec.Map[spec.MCPServer]) bool { return len(m) == 0 }
func emptyHooks(h []spec.HookSource) bool      { return len(h) == 0 }
func clearsReasoning(s string) bool            { return s == "" }

// applySelection applies one level's model and harness keys to the inherited
// harness selection h.
func applySelection(h Harness, model spec.Field[string], hf spec.Field[spec.Harness], level Level) Harness {
	if m, ok := model.Get(); ok {
		src := sourceOf(level, model)
		src.Shorthand = true
		next := Harness{
			Type:  Value[string]{State: Set, Value: harness.Default, Source: src},
			Model: Value[string]{State: Set, Value: m, Source: src},
		}
		// model replaces the whole selection: say so for anything it dropped.
		if h.ReasoningLevel.State != Unset {
			next.ReasoningLevel = Value[string]{State: Cleared, Source: src}
		}
		if h.Auth.State != Unset {
			next.Auth = Value[HarnessAuth]{State: Cleared, Source: src}
		}
		h = next
	}
	// model: null inherits: nothing to do.
	if x, ok := hf.Get(); ok {
		h.Type = nullable(h.Type, x.Type, level, same[string])
		h.Model = nullable(h.Model, x.Model, level, same[string]) // "" is a value
		h.ReasoningLevel = clearable(h.ReasoningLevel, x.ReasoningLevel, level, same[string], clearsReasoning)
		h.Auth = clearable(h.Auth, x.Auth, level, harnessAuth, nil)
	}
	return h
}
