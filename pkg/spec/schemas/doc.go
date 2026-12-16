// Package schemas embeds the vendored Open Factory Spec JSON schemas and
// compiles them for validation.
//
// Each spec version lives in its own directory (for example 0.2.0/) so a
// future version adds a directory instead of replacing this one. The files are
// refreshed only by scripts/sync-schemas.sh, which records the upstream commit
// and a checksum per file in the directory's UPSTREAM file.
//
// x-fctl/x-fctl.schema.json is fctl's own schema for the x-fctl extension key.
// It is hand-edited, has its own embed and compiler (LoadXFctl), and is not
// touched by scripts/sync-schemas.sh or listed in any UPSTREAM.
//
// Documents passed to [*jsonschema.Schema.Validate] must be JSON-shaped values:
// map[string]any, []any, string, bool, nil, and json.Number or Go numeric
// types. Callers that decode YAML convert it to this shape first.
package schemas
