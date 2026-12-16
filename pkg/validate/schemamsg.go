package validate

import (
	"encoding/json"
	"fmt"
	"math"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"

	"github.com/santhosh-tekuri/jsonschema/v6"
	"github.com/santhosh-tekuri/jsonschema/v6/kind"

	"github.com/ringmaster217/fctl/pkg/diag"
)

// Ranks for value-level findings: when one value breaks several rules, the
// lowest rank is the one reported.
const (
	rankType = 1 + iota
	rankConst
	rankEnum
	rankMinLength
	rankMaxLength
	rankPattern
	rankBound
	rankMultiple
	rankNot
	rankOther
)

// inP renders " in P", or "" at the root.
func inP(p string) string {
	if p == "" {
		return ""
	}
	return " in " + p
}

// hereP renders " in P", or " here" at the root.
func hereP(p string) string {
	if p == "" {
		return " here"
	}
	return " in " + p
}

// descriptionOf returns the first description along a $ref chain.
func descriptionOf(s *jsonschema.Schema) string {
	for ; s != nil; s = s.Ref {
		if s.Description != "" {
			return s.Description
		}
	}
	return ""
}

// display renders a schema constant or document value inside a message.
func display(v any) string {
	switch v := v.(type) {
	case nil:
		return "null"
	case string:
		return strconv.Quote(v)
	case json.Number:
		return v.String()
	case bool:
		return strconv.FormatBool(v)
	case float64:
		return strconv.FormatFloat(v, 'f', -1, 64)
	}
	b, err := json.Marshal(v)
	if err != nil {
		return fmt.Sprint(v)
	}
	return string(b)
}

func literal(v any) string {
	if n, ok := v.(json.Number); ok {
		return n.String()
	}
	return display(v)
}

func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

// leaf converts one keyword failure into a finding.
func (r *reporter) leaf(e *jsonschema.ValidationError, g *groupCtx, parent []string) []finding {
	at := slices.Clone(e.InstanceLocation)
	p := displayPath(r.doc.Value, at)
	ptr := pointer(at)
	v, _ := valueAt(r.doc.Value, at)
	holder := r.lookup(e.SchemaURL)
	loc := r.idx.Relative(e.SchemaURL)
	f := finding{code: diag.SchemaInvalidValue, ptr: ptr, depth: len(at)}
	var fallback string

	switch k := e.ErrorKind.(type) {
	case *kind.AdditionalProperties:
		return r.unknownKeys(k, at, holder)
	case *kind.Required:
		return []finding{r.requiredFinding(at, k.Missing, holder, len(at))}
	case *kind.DependentRequired:
		f.code, f.ptr, f.keyPos = diag.SchemaMissingKey, pointer(child(at, k.Prop)), true
		f.message = fmt.Sprintf("key %q%s needs %s to be set too", k.Prop, inP(p), andList(quoteAll(k.Missing)))
		f.depth = len(at) + 1
	case *kind.FalseSchema:
		key := ""
		parent := at
		if len(at) > 0 {
			key, parent = at[len(at)-1], at[:len(at)-1]
		}
		pp := displayPath(r.doc.Value, parent)
		f.code, f.keyPos = diag.SchemaConflictingKeys, true
		if g != nil && g.ptr == pointer(parent) && len(g.partner) > 0 {
			f.message = fmt.Sprintf("key %q cannot be used together with %s%s", key, andList(quoteAll(g.partner)), inP(pp))
		} else {
			f.message = fmt.Sprintf("key %q is not allowed%s", key, hereP(pp))
		}
	case *kind.Not:
		return []finding{r.notFinding(at, p, holder, loc)}
	case *kind.Type:
		f.code, f.shape, f.valueRank, f.wants = diag.SchemaWrongType, true, rankType, k.Want
		f.message = fmt.Sprintf("%s must be %s, not %s", subject(p), wantList(k.Want), describeValue(v))
		f.hint = typeHint(k, v)
	case *kind.Const:
		f.shape, f.valueRank = true, rankConst
		f.message = fmt.Sprintf("%s must be %s, not %s", subject(p), display(k.Want), display(v))
	case *kind.Enum:
		f.valueRank = rankEnum
		vals := make([]string, len(k.Want))
		var strs []string
		for i, w := range k.Want {
			vals[i] = display(w)
			if s, ok := w.(string); ok {
				strs = append(strs, s)
			}
		}
		if len(vals) == 1 {
			f.message = fmt.Sprintf("%s must be %s, not %s", subject(p), vals[0], display(v))
		} else {
			f.message = fmt.Sprintf("%s must be one of %s, not %s", subject(p), orList(vals), display(v))
		}
		if s, ok := v.(string); ok {
			f.hint = didYouMean(suggest(s, strs))
		}
	case *kind.MinLength:
		f.valueRank = rankMinLength
		if k.Got == 0 {
			f.message = subject(p) + " must not be empty"
		} else {
			f.message = fmt.Sprintf("%s must be at least %d characters long", subject(p), k.Want)
		}
	case *kind.MaxLength:
		f.valueRank = rankMaxLength
		f.message = fmt.Sprintf("%s must be at most %d characters long", subject(p), k.Want)
	case *kind.Pattern:
		f.valueRank = rankPattern
		if k.Want == `\S` {
			f.message = subject(p) + " must not be blank"
			break
		}
		f.message = fmt.Sprintf("%s has an invalid format: %s", subject(p), strconv.Quote(k.Got))
		fallback = descriptionOf(holder)
		if fallback == "" {
			fallback = "it must match the regular expression " + k.Want
		}
	case *kind.Minimum:
		f.valueRank = rankBound
		f.message = fmt.Sprintf("%s must be at least %s, not %s", subject(p), ratString(k.Want), literal(v))
	case *kind.Maximum:
		f.valueRank = rankBound
		f.message = fmt.Sprintf("%s must be at most %s, not %s", subject(p), ratString(k.Want), literal(v))
	case *kind.ExclusiveMinimum:
		f.valueRank = rankBound
		f.message = fmt.Sprintf("%s must be greater than %s, not %s", subject(p), ratString(k.Want), literal(v))
	case *kind.ExclusiveMaximum:
		f.valueRank = rankBound
		f.message = fmt.Sprintf("%s must be less than %s, not %s", subject(p), ratString(k.Want), literal(v))
	case *kind.MultipleOf:
		f.valueRank = rankMultiple
		f.message = fmt.Sprintf("%s must be a multiple of %s, not %s", subject(p), ratString(k.Want), literal(v))
	case *kind.MinItems:
		if k.Got == 0 {
			f.message = subject(p) + " must not be empty"
		} else {
			f.message = fmt.Sprintf("%s needs at least %d entries, not %d", subject(p), k.Want, k.Got)
		}
	case *kind.MaxItems:
		f.message = fmt.Sprintf("%s allows at most %d entries, not %d", subject(p), k.Want, k.Got)
	case *kind.MinProperties:
		if k.Got == 0 {
			f.message = subject(p) + " must not be empty"
		} else {
			f.message = fmt.Sprintf("%s needs at least %d entries, not %d", subject(p), k.Want, k.Got)
		}
	case *kind.MaxProperties:
		f.message = fmt.Sprintf("%s allows at most %d entries, not %d", subject(p), k.Want, k.Got)
	case *kind.UniqueItems:
		i, j := k.Duplicates[0], k.Duplicates[1]
		f.ptr = pointer(child(at, itoa(j)))
		f.depth = len(at) + 1
		f.message = fmt.Sprintf("%s repeats %s; entries in %s must be unique",
			displayPath(r.doc.Value, child(at, itoa(j))), displayPath(r.doc.Value, child(at, itoa(i))), subject(p))
	case *kind.PropertyNames:
		return r.propertyNameFindings(e, k, parent, holder)
	default:
		f.valueRank = rankOther
		f.message = fmt.Sprintf("%s does not satisfy the schema's %q rule", subject(p), strings.Join(e.ErrorKind.KeywordPath(), "/"))
	}
	f.hint = firstNonEmpty(f.hint, tableHint(loc), fallback)
	return []finding{f}
}

func firstNonEmpty(ss ...string) string {
	for _, s := range ss {
		if s != "" {
			return s
		}
	}
	return ""
}

func (r *reporter) fallback(e *jsonschema.ValidationError) finding {
	at := slices.Clone(e.InstanceLocation)
	p := displayPath(r.doc.Value, at)
	return finding{
		code: diag.SchemaInvalidValue, ptr: pointer(at), depth: len(at), valueRank: rankOther,
		message: fmt.Sprintf("%s does not satisfy the schema's %q rule", subject(p), strings.Join(e.ErrorKind.KeywordPath(), "/")),
		hint:    tableHint(r.idx.Relative(e.SchemaURL)),
	}
}

var (
	intLiteral = regexp.MustCompile(`^-?\d+$`)
	xKeyRegexp = "^x-"
)

// typeHint suggests a fix for the common YAML slips: an empty value, a number
// where a string is wanted, and quotes around a number or boolean.
func typeHint(k *kind.Type, v any) string {
	if v == nil {
		return "an empty value in YAML is null; write a value or remove the key"
	}
	switch v := v.(type) {
	case json.Number:
		if slices.Contains(k.Want, "string") {
			return fmt.Sprintf("quote it to make it a string: %q", v.String())
		}
	case bool:
		if slices.Contains(k.Want, "string") {
			return fmt.Sprintf("quote it to make it a string: %q", strconv.FormatBool(v))
		}
	case string:
		s := strings.TrimSpace(v)
		switch {
		case slices.Contains(k.Want, "boolean") && (s == "true" || s == "false"):
			return "write it without quotes: " + s
		case slices.Contains(k.Want, "integer") && intLiteral.MatchString(s):
			return "write it without quotes: " + s
		case slices.Contains(k.Want, "number"):
			if n, err := strconv.ParseFloat(s, 64); err == nil && !math.IsNaN(n) && !math.IsInf(n, 0) {
				return "write it without quotes: " + s
			}
		}
	}
	return ""
}

// unknownKeys reports one finding per unexpected key, sorted by key name.
func (r *reporter) unknownKeys(k *kind.AdditionalProperties, at []string, holder *jsonschema.Schema) []finding {
	p := displayPath(r.doc.Value, at)
	val, _ := valueAt(r.doc.Value, at)
	obj, _ := val.(map[string]any)
	var known []string
	allowsX := false
	if holder != nil {
		known = sortedKeys(holder.Properties)
		for re := range holder.PatternProperties {
			if re.String() == xKeyRegexp {
				allowsX = true
			}
		}
	}
	var candidates []string
	for _, kn := range known {
		if _, present := obj[kn]; !present {
			candidates = append(candidates, kn)
		}
	}
	allowed := ""
	if len(known) > 0 {
		allowed = "allowed keys are " + strings.Join(quoteAll(known), ", ")
		if allowsX {
			allowed += ` (and any key starting with "x-")`
		}
	}
	keys := slices.Clone(k.Properties)
	sort.Strings(keys)
	out := make([]finding, 0, len(keys))
	for _, key := range keys {
		sugg := suggest(key, candidates)
		f := finding{
			code: diag.SchemaUnknownKey, ptr: pointer(child(at, key)), keyPos: true,
			message: fmt.Sprintf("unknown key %q%s", key, inP(p)),
			objPtr:  pointer(at), depth: len(at) + 1,
		}
		if len(sugg) == 1 {
			f.suggest = sugg[0]
		}
		loc := ""
		if holder != nil {
			loc = r.idx.Relative(holder.Location)
		}
		f.hint = firstNonEmpty(didYouMean(sugg), tableHint(loc), allowed)
		out = append(out, f)
	}
	return out
}

// requiredFinding reports keys missing from the object at at.
func (r *reporter) requiredFinding(at []string, missing []string, holder *jsonschema.Schema, depth int) finding {
	p := displayPath(r.doc.Value, at)
	f := finding{
		code: diag.SchemaMissingKey, ptr: pointer(at), keyPos: true,
		objPtr: pointer(at), at: at, holder: holder, missing: missing, depth: depth,
	}
	noun := "key"
	if len(missing) > 1 {
		noun = "keys"
	}
	list := andList(quoteAll(missing))
	if p == "" {
		f.message = fmt.Sprintf("missing required %s %s", noun, list)
	} else {
		f.message = fmt.Sprintf("%s is missing required %s %s", p, noun, list)
	}
	if holder != nil {
		f.hint = tableHint(r.idx.Relative(holder.Location))
		if f.hint == "" && len(missing) == 1 {
			f.hint = descriptionOf(holder.Properties[missing[0]])
		}
	}
	return f
}

// notFinding explains a failed "not": the schemas use it to forbid keys that
// are set together, or to forbid certain values.
func (r *reporter) notFinding(at []string, p string, holder *jsonschema.Schema, loc string) finding {
	val, _ := valueAt(r.doc.Value, at)
	obj, _ := val.(map[string]any)
	f := finding{code: diag.SchemaInvalidValue, ptr: pointer(at), depth: len(at), valueRank: rankNot}
	var not *jsonschema.Schema
	if holder != nil {
		not = holder.Not
	}
	hint := func() string { return firstNonEmpty(tableHint(loc), descriptionOf(holder)) }

	switch {
	case not != nil && len(not.Required) > 0:
		present := keysPresent(obj, not.Required)
		if len(present) > 0 {
			latest := present[0]
			for _, k := range present[1:] {
				if r.laterThan(child(at, k), child(at, latest)) {
					latest = k
				}
			}
			f.code, f.keyPos, f.valueRank, f.depth = diag.SchemaConflictingKeys, true, 0, len(at)+1
			f.ptr = pointer(child(at, latest))
			if len(present) == 1 {
				f.message = fmt.Sprintf("key %q is not allowed%s", present[0], hereP(p))
			} else {
				f.message = fmt.Sprintf("%s cannot be used together%s", andList(quoteAll(present)), inP(p))
			}
			f.hint = hint()
			return f
		}
	case not != nil && len(not.AnyOf) > 0 && allRequire(not.AnyOf):
		var all []string
		for _, b := range not.AnyOf {
			all = append(all, b.Required...)
		}
		if present := keysPresent(obj, all); len(present) > 0 {
			f.code, f.keyPos, f.valueRank, f.depth = diag.SchemaConflictingKeys, true, 0, len(at)+1
			f.ptr = pointer(child(at, present[0]))
			if len(present) == 1 {
				f.message = fmt.Sprintf("key %q is not allowed%s", present[0], hereP(p))
			} else {
				f.message = fmt.Sprintf("keys %s are not allowed%s", andList(quoteAll(present)), hereP(p))
			}
			f.hint = hint()
			return f
		}
	case not != nil && not.Enum != nil:
		vals := make([]string, len(not.Enum.Values))
		for i, w := range not.Enum.Values {
			vals[i] = display(w)
		}
		f.message = fmt.Sprintf("%s must not be %s", subject(p), orList(vals))
		f.hint = tableHint(loc)
		return f
	}
	f.message = fmt.Sprintf("%s is not allowed here", subject(p))
	f.hint = hint()
	return f
}

func allRequire(branches []*jsonschema.Schema) bool {
	for _, b := range branches {
		if b == nil || len(b.Required) == 0 {
			return false
		}
	}
	return true
}

// keysPresent returns the keys of want that obj sets, in want's order.
func keysPresent(obj map[string]any, want []string) []string {
	var out []string
	for _, k := range want {
		if _, ok := obj[k]; ok && !slices.Contains(out, k) {
			out = append(out, k)
		}
	}
	return out
}

// propertyNameFindings reports a key the schema's propertyNames rule rejects.
//
// The library stores the live scratch slice it uses while walking the
// instance as such an error's InstanceLocation, so the tokens are overwritten
// by later siblings; only the length is reliable. The parent error's location
// is a prefix of the real one, so the objects are found by searching the
// document below it for ones that hold the key and fail the rule.
func (r *reporter) propertyNameFindings(e *jsonschema.ValidationError, k *kind.PropertyNames, parent []string, holder *jsonschema.Schema) []finding {
	hint := firstNonEmpty(tableHint(r.idx.Relative(e.SchemaURL)), descriptionOf(holder))
	var out []finding
	for _, at := range objectsAt(r.doc.Value, parent, len(e.InstanceLocation)) {
		obj, _ := valueAtMap(r.doc.Value, at)
		if _, ok := obj[k.Property]; !ok {
			continue
		}
		if holder != nil && holder.Validate(k.Property) == nil {
			continue
		}
		out = append(out, finding{
			code: diag.SchemaInvalidValue, ptr: pointer(child(at, k.Property)), keyPos: true, depth: len(at) + 1,
			message: fmt.Sprintf("invalid key %q%s", k.Property, inP(displayPath(r.doc.Value, at))),
			hint:    hint,
		})
	}
	if len(out) == 0 {
		at := slices.Clone(parent)
		out = append(out, finding{
			code: diag.SchemaInvalidValue, ptr: pointer(child(at, k.Property)), keyPos: true, depth: len(at) + 1,
			message: fmt.Sprintf("invalid key %q%s", k.Property, inP(displayPath(r.doc.Value, at))), hint: hint,
		})
	}
	return out
}

func valueAtMap(root any, tokens []string) (map[string]any, bool) {
	v, ok := valueAt(root, tokens)
	m, isMap := v.(map[string]any)
	return m, ok && isMap
}

// objectsAt returns, in document order, the locations of the mappings that sit
// exactly depth tokens deep and below prefix.
func objectsAt(root any, prefix []string, depth int) [][]string {
	start, ok := valueAt(root, prefix)
	if !ok {
		return nil
	}
	var out [][]string
	var walk func(v any, at []string)
	walk = func(v any, at []string) {
		if len(at) == depth {
			if _, isMap := v.(map[string]any); isMap {
				out = append(out, at)
			}
			return
		}
		switch v := v.(type) {
		case map[string]any:
			for _, key := range sortedKeys(v) {
				walk(v[key], child(at, key))
			}
		case []any:
			for i, item := range v {
				walk(item, child(at, itoa(i)))
			}
		}
	}
	walk(start, slices.Clone(prefix))
	return out
}
