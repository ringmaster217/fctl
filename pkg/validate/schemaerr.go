package validate

import (
	"cmp"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/santhosh-tekuri/jsonschema/v6"
	"github.com/santhosh-tekuri/jsonschema/v6/kind"

	"github.com/ringmaster217/fctl/pkg/diag"
	"github.com/ringmaster217/fctl/pkg/spec"
)

// schemaIndex is what the converter needs from a schema set. *schemas.Set
// implements it.
type schemaIndex interface {
	Relative(location string) string
	Lookup(rel string) (*jsonschema.Schema, bool)
}

type reporter struct {
	idx schemaIndex
	doc *spec.Document
}

func newReporter(idx schemaIndex, doc *spec.Document) *reporter {
	return &reporter{idx: idx, doc: doc}
}

// finding is one problem before it becomes a diag.Diagnostic.
type finding struct {
	code    diag.Code
	ptr     string // JSON pointer reported in diag.Pos.Pointer
	keyPos  bool   // position from doc.KeyPos(ptr) instead of doc.Pos(ptr)
	message string
	hint    string

	// For the merge and dedupe passes.
	objPtr    string   // pointer of the object a key-level finding is about
	at        []string // tokens of that object
	holder    *jsonschema.Schema
	missing   []string // Required: keys still missing (message is rebuilt if this shrinks)
	groupKeys []string // group-missing: every key the message names
	suggest   string   // unknown key: the single typo suggestion, "" if none or ambiguous
	depth     int      // len(InstanceLocation) of the source error, for branch choice
	shape     bool     // Type or Const failure on the value itself
	wants     []string // Type: Want, for collapsing
	valueRank int      // >0 for value-level findings; lowest rank wins per ptr
}

func (f finding) diagnostic(doc *spec.Document) diag.Diagnostic {
	pos := doc.Pos(f.ptr)
	if f.keyPos {
		pos = doc.KeyPos(f.ptr)
	}
	return diag.Diagnostic{Code: f.code, Pos: pos, Message: f.message, Hint: f.hint}
}

// groupCtx says a branch is being reduced as one alternative of an
// exclusive-keys group, so a forbidden key can name the keys it conflicts with.
type groupCtx struct {
	ptr     string   // the object the group applies to
	partner []string // the keys that select this branch
}

func (r *reporter) findings(root *jsonschema.ValidationError) ([]finding, error) {
	fs, err := r.reduce(root, nil, nil)
	if err != nil {
		return nil, err
	}
	fs = r.mergeTypos(fs)
	return dedupe(fs), nil
}

func (r *reporter) lookup(schemaURL string) *jsonschema.Schema {
	sch, _ := r.idx.Lookup(r.idx.Relative(schemaURL))
	return sch
}

// reduce turns an error subtree into findings. parent is the instance location
// of the enclosing error, which the library gets right where it does not for
// propertyNames errors (see propertyNameFindings).
func (r *reporter) reduce(e *jsonschema.ValidationError, g *groupCtx, parent []string) ([]finding, error) {
	switch k := e.ErrorKind.(type) {
	case *kind.Schema, *kind.Group, *kind.Reference, *kind.AllOf:
		if len(e.Causes) == 0 {
			return []finding{r.fallback(e)}, nil
		}
		var out []finding
		for _, c := range e.Causes {
			fs, err := r.reduce(c, g, e.InstanceLocation)
			if err != nil {
				return nil, err
			}
			out = append(out, fs...)
		}
		return out, nil
	case *kind.OneOf:
		if k.Subschemas != nil {
			return []finding{r.multiMatch(e)}, nil
		}
		return r.choose(e, "oneOf")
	case *kind.AnyOf:
		return r.choose(e, "anyOf")
	case *kind.InvalidJsonValue:
		return nil, fmt.Errorf("validate %s: internal: invalid JSON value of type %T at %q", r.doc.Path, k.Value, pointer(e.InstanceLocation))
	case *kind.RefCycle:
		return nil, fmt.Errorf("validate %s: internal: reference cycle at %q", r.doc.Path, pointer(e.InstanceLocation))
	}
	return r.leaf(e, g, parent), nil
}

// keysetsOf returns the required keys of every branch when each branch
// requires at least one key: the combinator then reads as "set one of these
// keys".
func keysetsOf(branches []*jsonschema.Schema) ([][]string, bool) {
	if len(branches) == 0 {
		return nil, false
	}
	sets := make([][]string, len(branches))
	for i, b := range branches {
		if b == nil || len(b.Required) == 0 {
			return nil, false
		}
		sets[i] = b.Required
	}
	return sets, true
}

func presentKeysets(sets [][]string, obj map[string]any) []int {
	var out []int
	for i, ks := range sets {
		all := true
		for _, k := range ks {
			if _, ok := obj[k]; !ok {
				all = false
				break
			}
		}
		if all {
			out = append(out, i)
		}
	}
	return out
}

func branchesOf(holder *jsonschema.Schema, comb string) []*jsonschema.Schema {
	if holder == nil {
		return nil
	}
	if comb == "oneOf" {
		return holder.OneOf
	}
	return holder.AnyOf
}

// choose reduces a oneOf where nothing matched, or an anyOf that failed.
func (r *reporter) choose(e *jsonschema.ValidationError, comb string) ([]finding, error) {
	holder := r.lookup(e.SchemaURL)
	branches := branchesOf(holder, comb)
	at := slices.Clone(e.InstanceLocation)
	aligned := holder != nil && len(branches) == len(e.Causes)
	val, _ := valueAt(r.doc.Value, at)
	obj, isObj := val.(map[string]any)

	candidates := make([]int, len(e.Causes))
	for i := range candidates {
		candidates[i] = i
	}
	partner := map[int][]string{}

	if aligned && isObj {
		if sets, ok := keysetsOf(branches); ok {
			present := presentKeysets(sets, obj)
			switch {
			case len(present) == 0:
				return []finding{r.groupMissing(e, comb, at, sets)}, nil
			case comb == "oneOf" && len(present) >= 2:
				return []finding{r.groupConflict(e, at, sets, present)}, nil
			}
			candidates = present
			for _, i := range present {
				partner[i] = sets[i]
			}
		}
	}

	type result struct {
		idx int
		fs  []finding
	}
	var all, near []result
	var shapes [][]finding
	for _, i := range candidates {
		var g *groupCtx
		if p, ok := partner[i]; ok {
			g = &groupCtx{ptr: pointer(at), partner: p}
		}
		fs, err := r.reduce(e.Causes[i], g, e.InstanceLocation)
		if err != nil {
			return nil, err
		}
		res := result{i, fs}
		all = append(all, res)
		if len(fs) == 1 && fs[0].shape && fs[0].ptr == pointer(at) {
			shapes = append(shapes, fs)
		} else {
			near = append(near, res)
		}
	}

	switch {
	case len(all) == 0:
		return []finding{r.fallback(e)}, nil
	case len(near) == 0:
		return []finding{r.collapse(at, val, shapes)}, nil
	case len(near) == 1:
		return near[0].fs, nil
	}
	best := near[0]
	for _, c := range near[1:] {
		if betterBranch(c.fs, best.fs) {
			best = c
		}
	}
	return best.fs, nil
}

func maxDepth(fs []finding) int {
	d := 0
	for _, f := range fs {
		d = max(d, f.depth)
	}
	return d
}

// betterBranch reports whether a beats b: deeper into the data, then fewer
// findings. Ties keep the earlier branch, so b stays.
func betterBranch(a, b []finding) bool {
	if da, db := maxDepth(a), maxDepth(b); da != db {
		return da > db
	}
	return len(a) < len(b)
}

// collapse reports "no branch comes close": every branch failed on the type
// of the value itself.
func (r *reporter) collapse(at []string, val any, branches [][]finding) finding {
	var wants []string
	for _, fs := range branches {
		for _, w := range fs[0].wants {
			if !contains(wants, w) {
				wants = append(wants, w)
			}
		}
	}
	p := displayPath(r.doc.Value, at)
	f := finding{ptr: pointer(at), depth: len(at), shape: true, valueRank: 1, wants: wants}
	if len(wants) == 0 {
		f.code = diag.SchemaInvalidValue
		f.message = subject(p) + " does not match any allowed form"
		return f
	}
	f.code = diag.SchemaWrongType
	f.message = fmt.Sprintf("%s must be %s, not %s", subject(p), wantList(wants), describeValue(val))
	return f
}

// subject is the path used at the start of a sentence; the root is "the document".
func subject(p string) string {
	if p == "" {
		return "the document"
	}
	return p
}

// altsString renders alternative key sets: "a", "b" or "c" when each set is one
// key, otherwise "a", or both "b" and "c". The bool says whether every set is
// one key.
func altsString(sets [][]string, idxs []int) (string, bool) {
	parts := make([]string, 0, len(idxs))
	allSingle := true
	for _, i := range idxs {
		q := quoteAll(sets[i])
		switch {
		case len(q) == 1:
			parts = append(parts, q[0])
		case len(q) == 2:
			allSingle = false
			parts = append(parts, "both "+andList(q))
		default:
			allSingle = false
			parts = append(parts, "all of "+andList(q))
		}
	}
	if allSingle {
		return orList(parts), true
	}
	return strings.Join(parts, ", or "), false
}

func (r *reporter) holderHint(e *jsonschema.ValidationError, suffix string) string {
	return tableHint(r.idx.Relative(e.SchemaURL) + suffix)
}

func (r *reporter) groupMissing(e *jsonschema.ValidationError, comb string, at []string, sets [][]string) finding {
	idxs := make([]int, len(sets))
	var flat []string
	for i := range sets {
		idxs[i] = i
		flat = append(flat, sets[i]...)
	}
	alts, single := altsString(sets, idxs)
	want := "exactly one of " + alts
	switch {
	case comb == "anyOf":
		want = "at least one of " + alts
	case !single:
		want = "either " + alts
	}
	p := displayPath(r.doc.Value, at)
	msg := want + " is required"
	if p != "" {
		msg = fmt.Sprintf("%s needs %s", p, want)
	}
	return finding{
		code: diag.SchemaMissingKey, ptr: pointer(at), keyPos: true, message: msg,
		hint:   r.holderHint(e, "/"+comb),
		objPtr: pointer(at), at: at, groupKeys: flat, depth: len(at),
	}
}

func (r *reporter) groupConflict(e *jsonschema.ValidationError, at []string, sets [][]string, present []int) finding {
	// Point at the key written last, which the user most likely added.
	latest := present[0]
	for _, i := range present[1:] {
		if r.laterThan(child(at, sets[i][0]), child(at, sets[latest][0])) {
			latest = i
		}
	}
	p := displayPath(r.doc.Value, at)
	var msg string
	switch {
	case len(present) == 2:
		a, b := sets[present[0]], sets[present[1]]
		if len(a) == 1 && len(b) == 1 {
			msg = fmt.Sprintf("cannot set both %q and %q", a[0], b[0])
		} else {
			msg = fmt.Sprintf("cannot set %s together with %s", andList(quoteAll(a)), andList(quoteAll(b)))
		}
	default:
		alts, _ := altsString(sets, present)
		msg = "cannot set more than one of " + alts
	}
	if p != "" {
		msg = p + " " + msg
	}
	comb := "/oneOf"
	return finding{
		code: diag.SchemaConflictingKeys, ptr: pointer(child(at, sets[latest][0])), keyPos: true,
		message: msg, hint: r.holderHint(e, comb), depth: len(at) + 1,
	}
}

// laterThan reports whether the key at a was written after the key at b.
func (r *reporter) laterThan(a, b []string) bool {
	pa, pb := r.doc.KeyPos(pointer(a)), r.doc.KeyPos(pointer(b))
	return cmp.Or(cmp.Compare(pa.Line, pb.Line), cmp.Compare(pa.Column, pb.Column)) > 0
}

// multiMatch handles a oneOf where more than one branch matched: no causes.
func (r *reporter) multiMatch(e *jsonschema.ValidationError) finding {
	at := slices.Clone(e.InstanceLocation)
	if holder := r.lookup(e.SchemaURL); holder != nil {
		val, _ := valueAt(r.doc.Value, at)
		if obj, ok := val.(map[string]any); ok {
			if sets, ok := keysetsOf(holder.OneOf); ok {
				if present := presentKeysets(sets, obj); len(present) >= 2 {
					return r.groupConflict(e, at, sets, present)
				}
			}
		}
	}
	p := displayPath(r.doc.Value, at)
	return finding{
		code: diag.SchemaInvalidValue, ptr: pointer(at), message: subject(p) + " matches more than one allowed form",
		depth: len(at), valueRank: 10,
	}
}

// mergeTypos drops "missing key" findings that an unknown-key typo already
// explains: the user wrote workerDefault, so workerDefaults is not missing,
// it is misspelled.
func (r *reporter) mergeTypos(fs []finding) []finding {
	typos := map[string][]string{} // object pointer -> suggested keys
	for _, f := range fs {
		if f.code == diag.SchemaUnknownKey && f.suggest != "" {
			typos[f.objPtr] = append(typos[f.objPtr], f.suggest)
		}
	}
	if len(typos) == 0 {
		return fs
	}
	var out []finding
	for _, f := range fs {
		sugg := typos[f.objPtr]
		switch {
		case f.code == diag.SchemaMissingKey && len(f.missing) > 0 && len(sugg) > 0:
			left := slices.DeleteFunc(slices.Clone(f.missing), func(k string) bool { return slices.Contains(sugg, k) })
			if len(left) == 0 {
				continue
			}
			if len(left) < len(f.missing) {
				f = r.requiredFinding(f.at, left, f.holder, f.depth)
			}
		case f.code == diag.SchemaMissingKey && len(f.groupKeys) > 0 && len(sugg) > 0:
			if slices.ContainsFunc(f.groupKeys, func(k string) bool { return slices.Contains(sugg, k) }) {
				continue
			}
		}
		out = append(out, f)
	}
	return out
}

// dedupe keeps one value-level finding per location and drops exact repeats.
func dedupe(fs []finding) []finding {
	best := map[string]finding{}
	for _, f := range fs {
		if f.valueRank == 0 {
			continue
		}
		cur, ok := best[f.ptr]
		if !ok || valueLess(f, cur) {
			best[f.ptr] = f
		}
	}
	type key struct {
		code     diag.Code
		ptr, msg string
	}
	seen := map[key]bool{}
	var out []finding
	for _, f := range fs {
		if f.valueRank > 0 {
			if b := best[f.ptr]; b.message != f.message || b.code != f.code {
				continue
			}
		}
		k := key{f.code, f.ptr, f.message}
		if seen[k] {
			continue
		}
		seen[k] = true
		out = append(out, f)
	}
	return out
}

// valueLess orders value-level findings at one location: lowest rank, then
// the stricter type (fewer allowed types), then message text.
func valueLess(a, b finding) bool {
	return cmp.Or(
		cmp.Compare(a.valueRank, b.valueRank),
		cmp.Compare(len(a.wants), len(b.wants)),
		strings.Compare(a.message, b.message),
	) < 0
}

// itoa is strconv.Itoa for list-index tokens.
func itoa(i int) string { return strconv.Itoa(i) }
