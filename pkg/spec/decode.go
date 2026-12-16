package spec

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"math/big"
	"strconv"
	"strings"

	"go.yaml.in/yaml/v3"

	"github.com/ringmaster217/fctl/pkg/diag"
)

// decoder turns one schema-valid Document into Go values. It has no
// diagnostics: the schema already rejected every bad shape, so any mismatch
// is a bug in fctl and is recorded as the first error.
type decoder struct {
	file string
	err  error
	exts []ExtensionUse // every x-* key taken by ext, in decoding order
}

func (d *decoder) failf(n *yaml.Node, ptr, format string, args ...any) {
	if d.err != nil {
		return
	}
	line := 0
	if n != nil {
		line = n.Line
	}
	where := ptr
	if where == "" {
		where = "the document root"
	}
	d.err = fmt.Errorf("spec: cannot decode %s:%d at %s: %s (the document passed schema validation, so this is an fctl bug)",
		d.file, line, where, fmt.Sprintf(format, args...))
}

func (d *decoder) pos(n *yaml.Node, ptr string) diag.Pos {
	return diag.Pos{File: d.file, Line: n.Line, Column: n.Column, Pointer: ptr}
}

// isNull reports an explicit null: null, ~, Null, NULL, or an empty value.
// A quoted "null" is a string, so always use ShortTag, never compare Value.
func isNull(n *yaml.Node) bool { return n.Kind == yaml.ScalarNode && n.ShortTag() == "!!null" }

// object walks one mapping whose keys are fixed by the schema.
type object struct {
	d     *decoder
	node  *yaml.Node
	ptr   string
	taken []bool // one per key, index i/2
}

func (d *decoder) object(n *yaml.Node, ptr string) *object {
	if n.Kind != yaml.MappingNode {
		d.failf(n, ptr, "want a mapping")
		n = &yaml.Node{Kind: yaml.MappingNode, Line: n.Line, Column: n.Column}
	}
	return &object{d: d, node: n, ptr: ptr, taken: make([]bool, len(n.Content)/2)}
}

func (o *object) pos() diag.Pos { return o.d.pos(o.node, o.ptr) }

// take returns the nodes for key and marks it handled. ok is false when the
// key is absent.
func (o *object) take(key string) (k, v *yaml.Node, ptr string, ok bool) {
	for i := 0; i+1 < len(o.node.Content); i += 2 {
		if o.taken[i/2] {
			continue
		}
		kn := o.node.Content[i]
		if kn.Kind == yaml.ScalarNode && kn.Value == key {
			o.taken[i/2] = true
			return kn, o.node.Content[i+1], o.ptr + "/" + escapePointer(key), true
		}
	}
	return nil, nil, "", false
}

// ext takes every x-* key, in document order. Call it only on objects whose
// schema has patternProperties ^x-, after all fixed keys and before done.
func (o *object) ext() Extensions {
	out := Extensions{}
	for i := 0; i+1 < len(o.node.Content); i += 2 {
		kn, vn := o.node.Content[i], o.node.Content[i+1]
		if o.taken[i/2] || kn.Kind != yaml.ScalarNode || !strings.HasPrefix(kn.Value, "x-") {
			continue
		}
		o.taken[i/2] = true
		ptr := o.ptr + "/" + escapePointer(kn.Value)
		entry := MapEntry[Field[any]]{
			Key:    kn.Value,
			KeyPos: o.d.pos(kn, ptr),
			Value:  makeField(o.d, kn, vn, ptr, decAny),
		}
		out = append(out, entry)
		o.d.exts = append(o.d.exts, ExtensionUse{File: o.d.file, Object: o.ptr, Key: entry.Key, KeyPos: entry.KeyPos, Value: entry.Value})
	}
	return out
}

// done records an error for the first key nothing took. This catches decoder
// typos and schema refreshes that add keys.
func (o *object) done() {
	for i := 0; i+1 < len(o.node.Content); i += 2 {
		if !o.taken[i/2] {
			kn := o.node.Content[i]
			o.d.failf(kn, o.ptr+"/"+escapePointer(kn.Value), "key %q was not decoded", kn.Value)
			return
		}
	}
}

// decodeFunc decodes one non-null value node found at ptr.
type decodeFunc[T any] func(d *decoder, n *yaml.Node, ptr string) T

// makeField builds a Field from a key node (nil for list items) and a value
// node.
func makeField[T any](d *decoder, k, v *yaml.Node, ptr string, dec decodeFunc[T]) Field[T] {
	vp := d.pos(v, ptr)
	kp := vp
	if k != nil {
		kp = d.pos(k, ptr)
	}
	if isNull(v) {
		return NullField[T](kp, vp)
	}
	return FieldOf(dec(d, v, ptr), kp, vp)
}

// field decodes key of o.
func field[T any](o *object, key string, dec decodeFunc[T]) Field[T] {
	k, v, ptr, ok := o.take(key)
	if !ok {
		return Field[T]{}
	}
	return makeField(o.d, k, v, ptr, dec)
}

// item wraps dec for list items that are Fields (nullable).
func item[T any](dec decodeFunc[T]) decodeFunc[Field[T]] {
	return func(d *decoder, n *yaml.Node, ptr string) Field[T] {
		return makeField(d, nil, n, ptr, dec)
	}
}

// listOf decodes a sequence. It always returns a non-nil slice so [] stays
// distinct from absent.
func listOf[T any](dec decodeFunc[T]) decodeFunc[[]T] {
	return func(d *decoder, n *yaml.Node, ptr string) []T {
		if n.Kind != yaml.SequenceNode {
			d.failf(n, ptr, "want a list")
			return []T{}
		}
		out := make([]T, 0, len(n.Content))
		for i, c := range n.Content {
			out = append(out, dec(d, c, ptr+"/"+strconv.Itoa(i)))
		}
		return out
	}
}

// eachEntry calls fn for every key of the data-keyed mapping n.
func eachEntry(d *decoder, n *yaml.Node, ptr string, fn func(k, v *yaml.Node, key, child string)) {
	if n.Kind != yaml.MappingNode {
		d.failf(n, ptr, "want a mapping")
		return
	}
	for i := 0; i+1 < len(n.Content); i += 2 {
		k, v := n.Content[i], n.Content[i+1]
		fn(k, v, k.Value, ptr+"/"+escapePointer(k.Value))
	}
}

// mapOf decodes a data-keyed mapping (stage names, server names...). x-* keys
// are ordinary entries here. It always returns a non-nil Map.
func mapOf[V any](dec decodeFunc[V]) decodeFunc[Map[V]] {
	return func(d *decoder, n *yaml.Node, ptr string) Map[V] {
		out := Map[V]{}
		eachEntry(d, n, ptr, func(k, v *yaml.Node, key, child string) {
			out = append(out, MapEntry[V]{Key: key, KeyPos: d.pos(k, child), Value: dec(d, v, child)})
		})
		return out
	}
}

// fieldMapOf is mapOf for nullable or scalar values: each value is a Field
// whose KeyPos is the entry's key.
func fieldMapOf[T any](dec decodeFunc[T]) decodeFunc[Map[Field[T]]] {
	return func(d *decoder, n *yaml.Node, ptr string) Map[Field[T]] {
		out := Map[Field[T]]{}
		eachEntry(d, n, ptr, func(k, v *yaml.Node, key, child string) {
			out = append(out, MapEntry[Field[T]]{Key: key, KeyPos: d.pos(k, child), Value: makeField(d, k, v, child, dec)})
		})
		return out
	}
}

func decString(d *decoder, n *yaml.Node, ptr string) string {
	if n.Kind == yaml.ScalarNode {
		switch n.ShortTag() {
		case "!!str", "!!timestamp":
			return n.Value
		}
	}
	d.failf(n, ptr, "want a string")
	return ""
}

func decBool(d *decoder, n *yaml.Node, ptr string) bool {
	if n.Kind == yaml.ScalarNode && n.ShortTag() == "!!bool" {
		return strings.EqualFold(n.Value, "true")
	}
	d.failf(n, ptr, "want a boolean")
	return false
}

// decNumber reuses T5's converter so hex, underscores and the like read the
// same way the schema saw them.
func decNumber(d *decoder, n *yaml.Node, ptr string) json.Number {
	if n.Kind == yaml.ScalarNode {
		var c diag.Collector
		cv := newConverter(d.file, &c)
		if num, ok := cv.scalar(n, ptr).(json.Number); ok && cv.ok {
			return num
		}
	}
	d.failf(n, ptr, "want a number")
	return "0"
}

// decInt reads an integer. JSON Schema accepts 4.0 as an integer and T5 turns
// 0x10 into "16", so the text goes through big.Rat, not json.Number.Int64.
// Values beyond int64 saturate; the schema's minimum of 1 means only absurd
// sizes get there.
func decInt(d *decoder, n *yaml.Node, ptr string) int64 {
	num := decNumber(d, n, ptr)
	r, ok := new(big.Rat).SetString(string(num))
	if !ok || !r.IsInt() {
		d.failf(n, ptr, "want an integer, got %s", num)
		return 0
	}
	i := r.Num()
	switch {
	case i.IsInt64():
		return i.Int64()
	case i.Sign() < 0:
		return math.MinInt64
	}
	return math.MaxInt64
}

func decFloat(d *decoder, n *yaml.Node, ptr string) float64 {
	num := decNumber(d, n, ptr)
	f, err := strconv.ParseFloat(string(num), 64)
	// Underflow reports ErrRange with a finite result; accept it.
	if (err == nil || errors.Is(err, strconv.ErrRange)) && !math.IsInf(f, 0) && !math.IsNaN(f) {
		return f
	}
	d.failf(n, ptr, "want a finite number, got %s", num)
	return 0
}

// decAny returns the JSON value of n, built by T5's converter, for free-form
// data (filters, x-* values).
func decAny(d *decoder, n *yaml.Node, ptr string) any {
	var c diag.Collector
	cv := newConverter(d.file, &c)
	v := cv.convert(n, ptr, nil)
	if !cv.ok {
		d.failf(n, ptr, "value has no JSON form")
		return nil
	}
	return v
}

func decObjectValue(d *decoder, n *yaml.Node, ptr string) map[string]any {
	m, ok := decAny(d, n, ptr).(map[string]any)
	if !ok {
		d.failf(n, ptr, "want a mapping")
		return map[string]any{}
	}
	return m
}

func decStrings(d *decoder, n *yaml.Node, ptr string) []Field[string] {
	return listOf(item(decString))(d, n, ptr)
}
