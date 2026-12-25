package spec_test

import (
	"encoding/json"
	"fmt"
	"reflect"
	"strconv"
	"strings"

	"github.com/ringmaster217/fctl/pkg/diag"
	"github.com/ringmaster217/fctl/pkg/spec"
)

// encoder turns decoded values back into JSON-shaped values using the `key`
// struct tags. It is test code that cross-checks the hand-written decoder: if
// a key, null, list item, extension or union branch were lost, the result
// would differ from the document's own JSON value.
type encoder struct {
	// onField sees every non-absent Field with the pointer the walk computed.
	// viaKey says whether the Field came from a mapping key (so KeyPos is the
	// key) rather than a list item or a union part (KeyPos == Pos).
	onField func(f spec.AnyField, ptr string, viaKey bool)
	// onPos sees the Pos of every object and union.
	onPos func(p diag.Pos, ptr string)
	// onKey sees the KeyPos of every data-keyed map entry.
	onKey func(p diag.Pos, ptr string)
	// onExt sees the Extensions of every object, with the object's pointer.
	onExt func(objPtr string, ext spec.Extensions)
}

func escape(tok string) string {
	tok = strings.ReplaceAll(tok, "~", "~0")
	return strings.ReplaceAll(tok, "/", "~1")
}

var (
	anyFieldType    = reflect.TypeFor[spec.AnyField]()
	extensionsType  = reflect.TypeFor[spec.Extensions]()
	promptType      = reflect.TypeFor[spec.Prompt]()
	edgesType       = reflect.TypeFor[spec.Edges]()
	promptParamType = reflect.TypeFor[spec.PromptParam]()
	repoPinType     = reflect.TypeFor[spec.RepoPin]()
)

func (e *encoder) field(f spec.AnyField, ptr string, viaKey bool) {
	if e.onField != nil {
		e.onField(f, ptr, viaKey)
	}
}

func (e *encoder) pos(v reflect.Value, ptr string) {
	if e.onPos != nil {
		e.onPos(v.FieldByName("Pos").Interface().(diag.Pos), ptr)
	}
}

// encode returns the JSON form of v and whether it is present at all.
func (e *encoder) encode(v reflect.Value, ptr string, viaKey bool) (any, bool) {
	if v.Kind() == reflect.Pointer {
		if v.IsNil() {
			return nil, false
		}
		v = v.Elem()
	}
	t := v.Type()

	if t.Implements(anyFieldType) {
		f := v.Interface().(spec.AnyField)
		switch f.State() {
		case spec.FieldAbsent:
			return nil, false
		case spec.FieldNull:
			e.field(f, ptr, viaKey)
			return nil, true
		}
		e.field(f, ptr, viaKey)
		av := f.AnyValue()
		switch av.(type) {
		case map[string]any, []any, json.Number:
			return av, true // free-form JSON, already in its final shape
		}
		return e.encode(reflect.ValueOf(av), ptr, viaKey)
	}

	switch t {
	case promptType:
		e.pos(v, ptr)
		if v.FieldByName("Kind").Uint() == uint64(spec.PromptInline) {
			return e.encode(v.FieldByName("Text"), ptr, false)
		}
	case edgesType:
		e.pos(v, ptr)
		if v.FieldByName("Kind").Uint() == uint64(spec.EdgeSingle) {
			return e.encode(v.FieldByName("Target"), ptr, false)
		}
		return e.list(v.FieldByName("Conditional"), ptr), true
	case promptParamType:
		e.pos(v, ptr)
		if v.FieldByName("Kind").Uint() == uint64(spec.ParamString) {
			return e.encode(v.FieldByName("Value"), ptr, false)
		}
		text, _ := e.encode(v.FieldByName("Value"), ptr+"/text", false)
		return map[string]any{"text": text}, true
	case repoPinType:
		e.pos(v, ptr)
		if v.FieldByName("Form").Uint() == uint64(spec.PinShorthand) {
			for _, name := range []string{"Owner", "Repo", "Ref"} {
				e.encode(v.FieldByName(name), ptr, false)
			}
			return v.FieldByName("Text").String(), true
		}
	}

	switch v.Kind() {
	case reflect.Slice:
		if strings.HasPrefix(t.Elem().Name(), "MapEntry[") {
			return e.mapping(v, ptr), true
		}
		return e.list(v, ptr), true
	case reflect.Struct:
		return e.object(v, ptr), true
	case reflect.String:
		return v.String(), true
	case reflect.Bool:
		return v.Bool(), true
	case reflect.Int64:
		return v.Int(), true
	case reflect.Float64:
		return v.Float(), true
	case reflect.Interface:
		return v.Interface(), true
	}
	panic(fmt.Sprintf("encode: unsupported %s at %q", t, ptr))
}

func (e *encoder) list(v reflect.Value, ptr string) []any {
	out := make([]any, 0, v.Len())
	for i := range v.Len() {
		item, _ := e.encode(v.Index(i), ptr+"/"+strconv.Itoa(i), false)
		out = append(out, item)
	}
	return out
}

func (e *encoder) mapping(v reflect.Value, ptr string) map[string]any {
	out := make(map[string]any, v.Len())
	for i := range v.Len() {
		ent := v.Index(i)
		key := ent.FieldByName("Key").String()
		child := ptr + "/" + escape(key)
		kp := ent.FieldByName("KeyPos").Interface().(diag.Pos)
		if kp.Pointer != child {
			panic(fmt.Sprintf("map entry %q has pointer %q, want %q", key, kp.Pointer, child))
		}
		if e.onKey != nil {
			e.onKey(kp, child)
		}
		val, _ := e.encode(ent.FieldByName("Value"), child, true)
		out[key] = val
	}
	return out
}

func (e *encoder) object(v reflect.Value, ptr string) map[string]any {
	t := v.Type()
	if _, ok := t.FieldByName("Pos"); ok {
		e.pos(v, ptr)
	}
	out := map[string]any{}
	for i := range t.NumField() {
		sf := t.Field(i)
		fv := v.Field(i)
		switch {
		case sf.Anonymous:
			for k, val := range e.object(fv, ptr) {
				out[k] = val
			}
		case sf.Type == extensionsType:
			if e.onExt != nil {
				e.onExt(ptr, fv.Interface().(spec.Extensions))
			}
			for k, val := range e.mapping(fv, ptr) {
				out[k] = val
			}
		case sf.Tag.Get("key") != "":
			key := sf.Tag.Get("key")
			if val, ok := e.encode(fv, ptr+"/"+escape(key), true); ok {
				out[key] = val
			}
		}
	}
	return out
}

// normalize turns every number into a float64 so json.Number, int64 and
// float64 compare equal.
func normalize(v any) any {
	switch x := v.(type) {
	case map[string]any:
		out := make(map[string]any, len(x))
		for k, val := range x {
			out[k] = normalize(val)
		}
		return out
	case []any:
		out := make([]any, len(x))
		for i, val := range x {
			out[i] = normalize(val)
		}
		return out
	case int64:
		return float64(x)
	case interface{ Float64() (float64, error) }:
		f, err := x.Float64()
		if err != nil {
			panic(err)
		}
		return f
	}
	return v
}
