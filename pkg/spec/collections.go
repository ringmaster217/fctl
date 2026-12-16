package spec

import "github.com/ringmaster217/fctl/pkg/diag"

// MapEntry is one key of a mapping whose keys are data (stage names, server
// names, environment variables) rather than schema keys. (Entry is taken by
// the tree inventory.)
type MapEntry[V any] struct {
	Key string
	// KeyPos is where the key was written; its Pointer is the pointer of the
	// value.
	KeyPos diag.Pos
	Value  V
}

// Map is a mapping kept in document order. Order matters: blueprint stages
// are listed "in workflow order" and gates are "ordered" (SPEC §5.3).
type Map[V any] []MapEntry[V]

// Get returns the value for key.
func (m Map[V]) Get(key string) (V, bool) {
	e, ok := m.Lookup(key)
	return e.Value, ok
}

// Lookup returns the entry for key.
func (m Map[V]) Lookup(key string) (MapEntry[V], bool) {
	for _, e := range m {
		if e.Key == key {
			return e, true
		}
	}
	return MapEntry[V]{}, false
}

// Keys returns the keys in document order.
func (m Map[V]) Keys() []string {
	keys := make([]string, 0, len(m))
	for _, e := range m {
		keys = append(keys, e.Key)
	}
	return keys
}

// Extensions holds the x-* keys of one object, in document order. The value
// is the key's JSON value as T5 builds it (nil, bool, json.Number, string,
// []any, map[string]any); an explicit null is a null Field. T11 validates
// "x-fctl" from here.
type Extensions = Map[Field[any]]
