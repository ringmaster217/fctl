package validate

import (
	"encoding/json"
	"fmt"
	"math/big"
	"regexp"
	"strconv"
	"strings"
)

// pointer builds an RFC 6901 JSON pointer from unescaped tokens.
func pointer(tokens []string) string {
	if len(tokens) == 0 {
		return ""
	}
	var b strings.Builder
	for _, t := range tokens {
		b.WriteByte('/')
		t = strings.ReplaceAll(t, "~", "~0")
		b.WriteString(strings.ReplaceAll(t, "/", "~1"))
	}
	return b.String()
}

// splitPointer is the inverse of pointer: it splits an RFC 6901 JSON pointer
// into unescaped tokens. "" gives nil.
func splitPointer(p string) []string {
	if p == "" {
		return nil
	}
	toks := strings.Split(strings.TrimPrefix(p, "/"), "/")
	for i, t := range toks {
		t = strings.ReplaceAll(t, "~1", "/")
		toks[i] = strings.ReplaceAll(t, "~0", "~")
	}
	return toks
}

// child returns tokens plus one more, without sharing a backing array.
func child(tokens []string, more ...string) []string {
	out := make([]string, 0, len(tokens)+len(more))
	out = append(out, tokens...)
	return append(out, more...)
}

// valueAt walks root by tokens: map keys, and list indexes as decimal strings.
func valueAt(root any, tokens []string) (any, bool) {
	cur := root
	for _, t := range tokens {
		switch v := cur.(type) {
		case map[string]any:
			next, ok := v[t]
			if !ok {
				return nil, false
			}
			cur = next
		case []any:
			i, err := strconv.Atoi(t)
			if err != nil || i < 0 || i >= len(v) {
				return nil, false
			}
			cur = v[i]
		default:
			return nil, false
		}
	}
	return cur, true
}

var plainKey = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_-]*$`)

// displayPath renders tokens the way a person would write them in a message:
// blueprint.stages.triage.to[0] or mcpServers["my server"].url. The root is "".
func displayPath(root any, tokens []string) string {
	var b strings.Builder
	cur := root
	for _, t := range tokens {
		switch v := cur.(type) {
		case []any:
			b.WriteString("[" + t + "]")
			if i, err := strconv.Atoi(t); err == nil && i >= 0 && i < len(v) {
				cur = v[i]
			} else {
				cur = nil
			}
			continue
		case map[string]any:
			cur = v[t]
		default:
			cur = nil
		}
		if plainKey.MatchString(t) {
			if b.Len() > 0 {
				b.WriteByte('.')
			}
			b.WriteString(t)
		} else {
			b.WriteString("[" + strconv.Quote(t) + "]")
		}
	}
	return b.String()
}

// describeValue names a document value for use after "not".
func describeValue(v any) string {
	switch v := v.(type) {
	case nil:
		return "null"
	case string:
		return "the string " + quoteTrunc(v)
	case json.Number:
		return "the number " + v.String()
	case bool:
		return fmt.Sprintf("the boolean %t", v)
	case []any:
		return "a list"
	case map[string]any:
		return "a mapping"
	}
	return fmt.Sprintf("%v", v)
}

func quoteTrunc(s string) string {
	const limit = 60
	r := []rune(s)
	if len(r) > limit {
		return strconv.Quote(string(r[:limit])) + "…"
	}
	return strconv.Quote(s)
}

// typeNoun turns a JSON Schema type name into something a person says.
func typeNoun(t string) string {
	switch t {
	case "string":
		return "a string"
	case "object":
		return "a mapping"
	case "array":
		return "a list"
	case "integer":
		return "a whole number"
	case "number":
		return "a number"
	case "boolean":
		return "true or false"
	case "null":
		return "null"
	}
	return t
}

// wantList renders the allowed types, with null last.
func wantList(types []string) string {
	var nouns []string
	hasNull := false
	for _, t := range types {
		if t == "null" {
			hasNull = true
			continue
		}
		n := typeNoun(t)
		if !contains(nouns, n) {
			nouns = append(nouns, n)
		}
	}
	if hasNull {
		nouns = append(nouns, "null")
	}
	return orList(nouns)
}

func contains(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

// orList joins already-quoted items: a / a or b / a, b or c.
func orList(items []string) string { return joinWith(items, "or") }

// andList joins already-quoted items: a / a and b / a, b and c.
func andList(items []string) string { return joinWith(items, "and") }

func joinWith(items []string, word string) string {
	switch len(items) {
	case 0:
		return ""
	case 1:
		return items[0]
	}
	return strings.Join(items[:len(items)-1], ", ") + " " + word + " " + items[len(items)-1]
}

// quoteAll quotes each key with %q.
func quoteAll(keys []string) []string {
	out := make([]string, len(keys))
	for i, k := range keys {
		out[i] = strconv.Quote(k)
	}
	return out
}

// ratString prints a schema bound without trailing zeros.
func ratString(r *big.Rat) string {
	if r.IsInt() {
		return r.Num().String()
	}
	s := r.FloatString(10)
	s = strings.TrimRight(s, "0")
	return strings.TrimSuffix(s, ".")
}
