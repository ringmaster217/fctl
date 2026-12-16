package diag

import (
	"fmt"
	"regexp"
	"slices"
	"strings"
)

// CodeInfo describes one registered code.
type CodeInfo struct {
	Code     Code
	Severity Severity
	Summary  string
}

var (
	codePattern = regexp.MustCompile(`^[a-z][a-z0-9]*\.[a-z0-9]+(-[a-z0-9]+)*$`)
	registry    = map[Code]CodeInfo{}
)

// define registers a code and returns it. It runs from package-level var
// declarations, so a malformed or duplicate code panics at program start.
func define(code string, sev Severity, summary string) Code {
	if !codePattern.MatchString(code) {
		panic(fmt.Sprintf("diag: malformed code %q (want <domain>.<kebab-name>)", code))
	}
	if sev != Error && sev != Warning {
		panic(fmt.Sprintf("diag: code %q has invalid severity", code))
	}
	if strings.TrimSpace(summary) == "" {
		panic(fmt.Sprintf("diag: code %q has no summary", code))
	}
	c := Code(code)
	if _, dup := registry[c]; dup {
		panic(fmt.Sprintf("diag: duplicate code %q", code))
	}
	registry[c] = CodeInfo{Code: c, Severity: sev, Summary: summary}
	return c
}

// Codes returns every registered code, sorted by code. The fixture coverage
// gate (plan_m0.md T16) uses it to require an invalid fixture for each one.
func Codes() []CodeInfo {
	out := make([]CodeInfo, 0, len(registry))
	for _, info := range registry {
		out = append(out, info)
	}
	slices.SortFunc(out, func(a, b CodeInfo) int { return strings.Compare(string(a.Code), string(b.Code)) })
	return out
}

// Lookup returns the registry entry for c.
func Lookup(c Code) (CodeInfo, bool) {
	info, ok := registry[c]
	return info, ok
}

// Adding a code
//
// Declare it below, in the same change as the check that emits it, grouped by
// domain:
//
//	// TreeSymlinkSkipped is reported for each symlink the walk skips.
//	var TreeSymlinkSkipped = define("tree.symlink-skipped", Warning, "symlink not followed")
//
// Then add an invalid/<code>/ fixture with an expected.txt (T16). The
// coverage gate fails until it exists.

// Codes for tree discovery (pkg/spec/tree.go).
var (
	// TreeFactoryMissing is reported when the root has no regular factory.yaml.
	TreeFactoryMissing = define("tree.factory-missing", Error, "factory.yaml not found at the factory root")
	// TreeSymlinkSkipped is reported for each symlink the walk skips.
	TreeSymlinkSkipped = define("tree.symlink-skipped", Warning, "symlink not followed")
	// TreeUnexpectedFile is reported for a file or directory that is not part of the factory layout.
	TreeUnexpectedFile = define("tree.unexpected-file", Warning, "file or directory not part of the factory layout")
	// TreeDefinitionMissing is reported when a resource directory lacks its definition file.
	TreeDefinitionMissing = define("tree.definition-missing", Error, "resource directory has no definition file")
)

// Codes for reading definition files (pkg/spec/parse.go).
var (
	// ParseYAMLSyntax is reported when a file or its frontmatter is not valid YAML.
	ParseYAMLSyntax = define("parse.yaml-syntax", Error, "invalid YAML syntax")
	// ParseNotMapping is reported when a document's root is not a mapping.
	ParseNotMapping = define("parse.not-mapping", Error, "document root is not a mapping")
	// ParseMultipleDocuments is reported when a YAML file holds more than one document.
	ParseMultipleDocuments = define("parse.multiple-documents", Error, "file holds more than one YAML document")
	// ParseDuplicateKey is reported when a mapping repeats a key.
	ParseDuplicateKey = define("parse.duplicate-key", Error, "mapping repeats a key")
	// ParseFrontmatterMissing is reported when a Markdown definition does not start with a --- fence.
	ParseFrontmatterMissing = define("parse.frontmatter-missing", Error, "Markdown file has no frontmatter")
	// ParseFrontmatterUnclosed is reported when the frontmatter has no closing --- fence.
	ParseFrontmatterUnclosed = define("parse.frontmatter-unclosed", Error, "frontmatter has no closing fence")
	// ParseUnsupportedYAML is reported for YAML features that have no faithful JSON form.
	ParseUnsupportedYAML = define("parse.unsupported-yaml", Error, "YAML feature not supported in factory files")
)

// Codes for schema validation (pkg/validate/schema.go).
var (
	// SchemaVersionMissing is reported when factory.yaml has no schemaVersion key.
	SchemaVersionMissing = define("schema.version-missing", Error, "factory.yaml does not declare schemaVersion")
	// SchemaVersionUnsupported is reported when schemaVersion is not a version fctl supports.
	SchemaVersionUnsupported = define("schema.version-unsupported", Error, "schemaVersion is not a version fctl supports")
	// SchemaUnknownKey is reported for a key the schema does not define for that object.
	SchemaUnknownKey = define("schema.unknown-key", Error, "key not defined by the schema")
	// SchemaMissingKey is reported when a required key, or one of a required set of keys, is missing.
	SchemaMissingKey = define("schema.missing-key", Error, "required key missing")
	// SchemaConflictingKeys is reported for keys that cannot be used together or a key not allowed in this context.
	SchemaConflictingKeys = define("schema.conflicting-keys", Error, "keys cannot be used together")
	// SchemaWrongType is reported when a value has the wrong type.
	SchemaWrongType = define("schema.wrong-type", Error, "value has the wrong type")
	// SchemaInvalidValue is reported when a value has the right type but is not allowed.
	SchemaInvalidValue = define("schema.invalid-value", Error, "value not allowed by the schema")
)
