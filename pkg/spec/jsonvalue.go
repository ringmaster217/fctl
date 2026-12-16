package spec

import (
	"encoding/json"
	"fmt"
	"math"
	"math/big"
	"regexp"
	"strconv"
	"strings"

	"go.yaml.in/yaml/v3"

	"github.com/ringmaster217/fctl/pkg/diag"
)

// lineCol is a 1-based source position. The zero value means unknown.
type lineCol struct{ line, col int }

// loc is where a JSON pointer's key and value were written. For list items
// and the document root, key is the zero value.
type loc struct{ key, val lineCol }

// converter turns a yaml.Node tree into a JSON value and a pointer index,
// reporting every unsupported construct it meets instead of stopping at the
// first.
type converter struct {
	file  string
	c     *diag.Collector
	index map[string]loc
	ok    bool
}

func newConverter(file string, c *diag.Collector) *converter {
	return &converter{file: file, c: c, index: map[string]loc{}, ok: true}
}

func (cv *converter) fail(code diag.Code, n *yaml.Node, ptr, format string, args ...any) {
	cv.ok = false
	cv.c.Addf(code, diag.Pos{File: cv.file, Line: n.Line, Column: n.Column, Pointer: ptr}, format, args...)
}

// escapePointer escapes one reference token as RFC 6901 requires.
func escapePointer(tok string) string {
	tok = strings.ReplaceAll(tok, "~", "~0")
	return strings.ReplaceAll(tok, "/", "~1")
}

func at(n *yaml.Node) lineCol { return lineCol{n.Line, n.Column} }

// convert returns the JSON value of n and records its position under ptr.
// The result for a node that was reported is nil and must not be used.
func (cv *converter) convert(n *yaml.Node, ptr string, key *yaml.Node) any {
	l := loc{val: at(n)}
	if key != nil {
		l.key = at(key)
	}
	cv.index[ptr] = l

	if n.Kind == yaml.AliasNode {
		cv.fail(diag.ParseUnsupportedYAML, n, ptr, "YAML aliases are not supported; write the value out in full")
		return nil
	}
	if n.Anchor != "" {
		cv.fail(diag.ParseUnsupportedYAML, n, ptr, "YAML anchors are not supported; write the value out in full")
		return nil
	}

	switch n.Kind {
	case yaml.MappingNode:
		return cv.mapping(n, ptr)
	case yaml.SequenceNode:
		out := make([]any, 0, len(n.Content))
		for i, item := range n.Content {
			out = append(out, cv.convert(item, ptr+"/"+strconv.Itoa(i), nil))
		}
		return out
	case yaml.ScalarNode:
		return cv.scalar(n, ptr)
	}
	cv.fail(diag.ParseUnsupportedYAML, n, ptr, "unsupported YAML node")
	return nil
}

func (cv *converter) mapping(n *yaml.Node, ptr string) map[string]any {
	out := make(map[string]any, len(n.Content)/2)
	firstLine := make(map[string]int, len(n.Content)/2)
	for i := 0; i+1 < len(n.Content); i += 2 {
		k, v := n.Content[i], n.Content[i+1]
		if k.Kind != yaml.ScalarNode {
			cv.fail(diag.ParseUnsupportedYAML, k, ptr, "mapping keys must be plain strings")
			continue
		}
		if k.Anchor != "" {
			cv.fail(diag.ParseUnsupportedYAML, k, ptr, "YAML anchors are not supported; write the value out in full")
			continue
		}
		if k.ShortTag() == "!!merge" {
			cv.fail(diag.ParseUnsupportedYAML, k, ptr, "YAML merge keys (<<) are not supported; write the keys out in full")
			continue
		}
		child := ptr + "/" + escapePointer(k.Value)
		if prev, dup := firstLine[k.Value]; dup {
			cv.ok = false
			cv.c.Add(diag.Diagnostic{
				Code:    diag.ParseDuplicateKey,
				Pos:     diag.Pos{File: cv.file, Line: k.Line, Column: k.Column, Pointer: child},
				Message: fmt.Sprintf("key %q already defined at line %d", k.Value, prev),
				Hint:    "remove or rename one of the two entries",
			})
			continue
		}
		firstLine[k.Value] = k.Line
		out[k.Value] = cv.convert(v, child, k)
	}
	return out
}

// jsonNumber matches the number syntax JSON allows.
var jsonNumber = regexp.MustCompile(`^-?(0|[1-9][0-9]*)(\.[0-9]+)?([eE][+-]?[0-9]+)?$`)

func (cv *converter) scalar(n *yaml.Node, ptr string) any {
	switch tag := n.ShortTag(); tag {
	case "!!str", "!!timestamp":
		// Timestamps stay strings: JSON has no date type, and the schemas
		// only ever see them as text.
		return n.Value
	case "!!null":
		return nil
	case "!!bool":
		return strings.EqualFold(n.Value, "true")
	case "!!int":
		i, ok := new(big.Int).SetString(n.Value, 0)
		if !ok {
			cv.fail(diag.ParseUnsupportedYAML, n, ptr, "cannot read %q as an integer", n.Value)
			return nil
		}
		return json.Number(i.String())
	case "!!float":
		lit := strings.ReplaceAll(n.Value, "_", "")
		f, err := strconv.ParseFloat(lit, 64)
		if err != nil || math.IsInf(f, 0) || math.IsNaN(f) {
			cv.fail(diag.ParseUnsupportedYAML, n, ptr, "number %q has no JSON form", n.Value)
			return nil
		}
		if !jsonNumber.MatchString(lit) {
			lit = strconv.FormatFloat(f, 'g', -1, 64)
		}
		return json.Number(lit)
	default:
		cv.fail(diag.ParseUnsupportedYAML, n, ptr, "YAML tag %s is not supported", tag)
		return nil
	}
}

// shiftLines adds offset to the line of every node under n, so that positions
// in frontmatter point into the original file.
func shiftLines(n *yaml.Node, offset int) {
	if offset == 0 || n == nil {
		return
	}
	n.Line += offset
	for _, ch := range n.Content {
		shiftLines(ch, offset)
	}
}
