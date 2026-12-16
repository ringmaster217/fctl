package spec

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"go.yaml.in/yaml/v3"

	"github.com/ringmaster217/fctl/pkg/diag"
)

// Document is one definition file after parsing. It holds the YAML node tree
// (for decoding into Go types), the same data as a JSON value (for schema
// validation), and an index from JSON pointers to source positions.
type Document struct {
	Entry

	// Root is the root mapping. Its lines, and those of every node under it,
	// are file lines, even when the YAML came from frontmatter.
	Root *yaml.Node
	// Value is the JSON form of Root: nil, bool, json.Number, string, []any
	// or map[string]any. An explicit null is a key present with a nil value,
	// so it stays distinct from a missing key.
	Value map[string]any
	// Body is the Markdown after the frontmatter, with LF line endings. It is
	// empty for YAML files.
	Body string
	// BodyLine is the file line Body starts on, or 0 for YAML files.
	BodyLine int

	index map[string]loc
}

// Pos returns the position of the value at the JSON pointer ptr. A pointer
// that names nothing in the file (a missing required key, say) gets the
// position of its nearest ancestor that exists. The result's Pointer is ptr.
func (d *Document) Pos(ptr string) diag.Pos { return d.pos(ptr, false) }

// KeyPos is like Pos but returns where the key was written, which is where
// to point for an unknown key. List items and the root have no key, so for
// them it returns the position of the value.
func (d *Document) KeyPos(ptr string) diag.Pos { return d.pos(ptr, true) }

func (d *Document) pos(ptr string, wantKey bool) diag.Pos {
	for p := ptr; ; {
		if l, ok := d.index[p]; ok {
			lc := l.val
			if wantKey && p == ptr && l.key != (lineCol{}) {
				lc = l.key
			}
			return diag.Pos{File: d.Path, Line: lc.line, Column: lc.col, Pointer: ptr}
		}
		i := strings.LastIndexByte(p, '/')
		if i < 0 {
			return diag.Pos{File: d.Path, Pointer: ptr}
		}
		p = p[:i]
	}
}

// ParseYAML parses a file that is one YAML mapping. It reports problems to c
// and returns false if the file cannot be used.
func ParseYAML(e Entry, data []byte, c *diag.Collector) (*Document, bool) {
	doc := &Document{Entry: e}
	ok := parseMapping(doc, normalizeText(data), 0, c)
	return doc, ok
}

// ParseMarkdown parses a Markdown file with YAML frontmatter. It reports
// problems to c and returns false if the file cannot be used.
func ParseMarkdown(e Entry, data []byte, c *diag.Collector) (*Document, bool) {
	doc := &Document{Entry: e}
	sp, ferr := splitFrontmatter(normalizeText(data))
	name := filepath.Base(e.Path)
	switch ferr {
	case fmMissing:
		c.Add(diag.Diagnostic{
			Code:    diag.ParseFrontmatterMissing,
			Pos:     diag.Pos{File: e.Path, Line: 1, Column: 1},
			Message: fmt.Sprintf("%s must start with a %s frontmatter fence on line 1", name, frontmatterFence),
			Hint:    "put --- on the first line, the settings after it, then a closing ---; an empty frontmatter is fine",
		})
		return doc, false
	case fmUnclosed:
		c.Add(diag.Diagnostic{
			Code:    diag.ParseFrontmatterUnclosed,
			Pos:     diag.Pos{File: e.Path, Line: 1, Column: 1},
			Message: fmt.Sprintf("the frontmatter in %s is never closed", name),
			Hint:    "add a line holding only --- after the settings",
		})
		return doc, false
	}
	doc.Body, doc.BodyLine = sp.Body, sp.BodyLine
	// The frontmatter's first line is line 2 of the file.
	return doc, parseMapping(doc, sp.Frontmatter, 1, c)
}

// ParseAll reads and parses every inventory entry that has a schema, in path
// order. A file with any parse problem is reported to c and left out of the
// result, so later stages do not pile errors on top of it. The error is
// non-nil only when a file cannot be read.
func ParseAll(inv *Inventory, c *diag.Collector) ([]*Document, error) {
	var docs []*Document
	for _, e := range inv.Entries {
		if _, ok := e.Kind.SchemaKind(); !ok {
			continue
		}
		data, err := os.ReadFile(filepath.Join(inv.Root, filepath.FromSlash(e.Path)))
		if err != nil {
			return nil, err
		}
		var (
			doc  *Document
			good bool
		)
		switch e.Kind {
		case KindWorker, KindAutomation, KindScorer:
			doc, good = ParseMarkdown(e, data, c)
		default:
			doc, good = ParseYAML(e, data, c)
		}
		if good {
			docs = append(docs, doc)
		}
	}
	return docs, nil
}

// yamlErrLine pulls the line out of a yaml/v3 syntax error.
var yamlErrLine = regexp.MustCompile(`^yaml: (?:line (\d+): )?(.*)$`)

// parseMapping parses text as a single YAML mapping into doc. lineOffset is
// the number of file lines before text, so positions point into the file.
func parseMapping(doc *Document, text string, lineOffset int, c *diag.Collector) bool {
	file := doc.Path
	dec := yaml.NewDecoder(bytes.NewReader([]byte(text)))

	syntax := func(err error) bool {
		line, msg := 0, err.Error()
		if m := yamlErrLine.FindStringSubmatch(msg); m != nil {
			if m[1] != "" {
				n, _ := strconv.Atoi(m[1])
				line = n + lineOffset
			}
			msg = m[2]
		}
		c.Add(diag.Diagnostic{
			Code:    diag.ParseYAMLSyntax,
			Pos:     diag.Pos{File: file, Line: line},
			Message: "invalid YAML: " + msg,
		})
		return false
	}

	var top yaml.Node
	switch err := dec.Decode(&top); {
	case errors.Is(err, io.EOF):
		// Empty or comment-only: an empty mapping, so the schema can name
		// whatever is missing.
		setEmpty(doc)
		return true
	case err != nil:
		return syntax(err)
	}

	var next yaml.Node
	switch err := dec.Decode(&next); {
	case errors.Is(err, io.EOF):
	case err != nil:
		return syntax(err)
	default:
		line, col := next.Line+lineOffset, next.Column
		if len(next.Content) > 0 {
			line, col = next.Content[0].Line+lineOffset, next.Content[0].Column
		}
		c.Add(diag.Diagnostic{
			Code:    diag.ParseMultipleDocuments,
			Pos:     diag.Pos{File: file, Line: line, Column: col},
			Message: "the file holds more than one YAML document; only one is allowed",
			Hint:    "remove the extra --- separator and the document after it",
		})
		return false
	}

	shiftLines(&top, lineOffset)
	root := &top
	if root.Kind == yaml.DocumentNode && len(root.Content) == 1 {
		root = root.Content[0]
	}

	switch {
	case root.Kind == yaml.ScalarNode && root.ShortTag() == "!!null" && root.Value == "":
		// A bare "---": nothing was written, same as an empty file.
		setEmpty(doc)
		return true
	case root.Kind != yaml.MappingNode:
		c.Add(diag.Diagnostic{
			Code:    diag.ParseNotMapping,
			Pos:     diag.Pos{File: file, Line: root.Line, Column: root.Column},
			Message: fmt.Sprintf("the document must be a mapping of keys to values, not %s", describeKind(root)),
		})
		return false
	}

	cv := newConverter(file, c)
	val, _ := cv.convert(root, "", nil).(map[string]any)
	if !cv.ok {
		return false
	}
	doc.Root, doc.Value, doc.index = root, val, cv.index
	return true
}

func setEmpty(doc *Document) {
	doc.Root = &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map", Line: 1, Column: 1}
	doc.Value = map[string]any{}
	doc.index = map[string]loc{"": {val: lineCol{1, 1}}}
}

func describeKind(n *yaml.Node) string {
	switch n.Kind {
	case yaml.SequenceNode:
		return "a list"
	case yaml.ScalarNode:
		if n.ShortTag() == "!!null" {
			return "null"
		}
		return "a single value"
	case yaml.AliasNode:
		return "an alias"
	}
	return "something else"
}
