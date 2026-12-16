package spec

import "strings"

// utf8BOM is the byte order mark some editors put at the start of a file.
const utf8BOM = "\xEF\xBB\xBF"

// frontmatterFence is the line that opens and closes Markdown frontmatter.
const frontmatterFence = "---"

// normalizeText strips a UTF-8 byte order mark and turns CRLF and bare CR into
// LF, so line numbers and parsing do not depend on the file's line endings.
func normalizeText(data []byte) string {
	s := strings.TrimPrefix(string(data), utf8BOM)
	s = strings.ReplaceAll(s, "\r\n", "\n")
	return strings.ReplaceAll(s, "\r", "\n")
}

func isFence(line string) bool {
	return strings.TrimRight(line, " \t") == frontmatterFence
}

// frontmatterError says why splitFrontmatter failed.
type frontmatterError int

const (
	fmOK frontmatterError = iota
	fmMissing
	fmUnclosed
)

// split is the result of splitFrontmatter. All line numbers are 1-based and
// refer to the normalized text, which has the same line count as the original.
type split struct {
	// Frontmatter is the text between the fences. The first line of it is on
	// file line 2, so a YAML parser needs a line offset of 1.
	Frontmatter string
	// Body is everything after the closing fence, unmodified.
	Body string
	// BodyLine is the file line the body starts on.
	BodyLine int
}

// splitFrontmatter splits normalized text into frontmatter and body. The
// opening fence must be on line 1 and the first later fence closes it. It
// returns fmMissing or fmUnclosed when the text has no usable frontmatter.
func splitFrontmatter(text string) (split, frontmatterError) {
	lines := strings.Split(text, "\n")
	if !isFence(lines[0]) {
		return split{}, fmMissing
	}
	for i := 1; i < len(lines); i++ {
		if !isFence(lines[i]) {
			continue
		}
		return split{
			Frontmatter: strings.Join(lines[1:i], "\n"),
			Body:        strings.Join(lines[i+1:], "\n"),
			BodyLine:    i + 2,
		}, fmOK
	}
	return split{}, fmUnclosed
}
