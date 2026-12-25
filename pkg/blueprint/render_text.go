package blueprint

import (
	"fmt"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"
)

// wrapWidth is the width, in runes, that conditions are wrapped at.
const wrapWidth = 40

// clean makes s safe for a one-line label: control runes that are not
// whitespace become U+FFFD, and every run of whitespace becomes one space.
func clean(s string) string {
	s = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) && !unicode.IsSpace(r) {
			return unicode.ReplacementChar
		}
		return r
	}, s)
	return strings.Join(strings.Fields(s), " ")
}

// wrap cleans s and breaks it into lines of at most width runes at spaces. A
// word longer than width sits alone on its line, unbroken.
func wrap(s string, width int) []string {
	words := strings.Fields(clean(s))
	var lines []string
	line, n := "", 0
	for _, w := range words {
		wn := utf8.RuneCountInString(w)
		switch {
		case line == "":
			line, n = w, wn
		case n+1+wn <= width:
			line += " " + w
			n += 1 + wn
		default:
			lines = append(lines, line)
			line, n = w, wn
		}
	}
	if line != "" {
		lines = append(lines, line)
	}
	return lines
}

// idSuffix turns a stage name into ASCII usable in a node ID: every rune that
// is not an ASCII letter, digit or underscore becomes one underscore.
func idSuffix(name string) string {
	var b strings.Builder
	for _, r := range name {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '_':
			b.WriteRune(r)
		default:
			b.WriteByte('_')
		}
	}
	return b.String()
}

// listMarker matches a line that starts like a Markdown list item; the marker
// is the captured rune.
var listMarker = regexp.MustCompile(`^(?:([-+*])|\d+([.)]))(?:\s|$)`)

var mermaidEntities = map[rune]string{
	'"': "#34;", '#': "#35;", '%': "#37;", '&': "#38;", '<': "#60;", '>': "#62;", '`': "#96;", '|': "#124;",
}

var markerEntities = map[rune]string{
	'-': "#45;", '+': "#43;", '*': "#42;", '.': "#46;", ')': "#41;",
}

// mermaidLine escapes one label line for a quoted Mermaid label. Characters
// that Mermaid might read as syntax (a %% comment, a | edge-label delimiter),
// an HTML tag, an entity or a Markdown string become decimal entity codes; so does the marker of a line that would
// otherwise start a Markdown list ("1. x", "- x"). The caller joins lines with
// <br/>, which is not escaped.
func mermaidLine(raw string) string {
	guard := -1 // byte index of the list marker to escape
	if m := listMarker.FindStringSubmatchIndex(raw); m != nil {
		guard = m[2]
		if guard < 0 {
			guard = m[4]
		}
	}
	var b strings.Builder
	for i, r := range raw {
		if i == guard {
			b.WriteString(markerEntities[r])
			continue
		}
		if e, ok := mermaidEntities[r]; ok {
			b.WriteString(e)
			continue
		}
		b.WriteRune(r)
	}
	return b.String()
}

// Graphviz decodes HTML entities (&amp;, &lt;) in plain labels, so a literal &
// is written as &amp;.
var dotEscaper = strings.NewReplacer(`\`, `\\`, `"`, `\"`, `&`, `&amp;`)

// dotString escapes one label line for a quoted DOT string.
func dotString(raw string) string { return dotEscaper.Replace(raw) }

// condLabel returns the lines of the label of a conditional edge: its
// evaluation order and condition, wrapped.
func condLabel(index int, when string) []string {
	return wrap(fmt.Sprintf("(%d) %s", index+1, when), wrapWidth)
}
