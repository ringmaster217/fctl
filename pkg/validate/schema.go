package validate

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/santhosh-tekuri/jsonschema/v6"

	"github.com/ringmaster217/fctl/pkg/diag"
	"github.com/ringmaster217/fctl/pkg/spec"
	"github.com/ringmaster217/fctl/pkg/spec/schemas"
)

// Schemas checks schemaVersion in factory.yaml, then validates every document
// against the schema for its kind, reporting problems to c. It returns the
// documents that passed, in input order; later stages only see these. When
// docs holds no factory document (tree discovery or parsing already reported
// why) or its schemaVersion is missing or unsupported, it returns nil:
// without a known version nothing else can be checked. The error is non-nil
// only for internal failures, never for factory problems.
func Schemas(docs []*spec.Document, c *diag.Collector) ([]*spec.Document, error) {
	var factory *spec.Document
	for _, d := range docs {
		if d.Kind == spec.KindFactory {
			factory = d
			break
		}
	}
	if factory == nil {
		return nil, nil
	}
	set, err := SchemaSet(factory, c)
	if err != nil || set == nil {
		return nil, err
	}
	var passed []*spec.Document
	for _, d := range docs {
		ok, err := CheckDocument(set, d, c)
		if err != nil {
			return nil, err
		}
		if ok {
			passed = append(passed, d)
		}
	}
	return passed, nil
}

// SchemaSet reads schemaVersion from the factory document and returns the
// compiled schemas for it. When the version is missing or unsupported it
// reports exactly one diagnostic and returns a nil set and nil error.
func SchemaSet(factory *spec.Document, c *diag.Collector) (*schemas.Set, error) {
	supported := schemas.Versions()
	quoted := strings.Join(quoteAll(supported), ", ")
	example := supported[len(supported)-1]

	raw, present := factory.Value["schemaVersion"]
	if !present {
		c.Add(diag.Diagnostic{
			Code:    diag.SchemaVersionMissing,
			Pos:     factory.KeyPos(""),
			Message: fmt.Sprintf("factory.yaml does not declare schemaVersion; fctl supports %s", quoted),
			Hint:    fmt.Sprintf("add schemaVersion: %q as the first line of factory.yaml", example),
		})
		return nil, nil
	}
	version, isString := raw.(string)
	if !isString {
		hint := fmt.Sprintf("write schemaVersion: %q", example)
		if _, isNum := raw.(json.Number); isNum {
			hint = fmt.Sprintf("quote it: schemaVersion: %q", example)
		}
		c.Add(diag.Diagnostic{
			Code:    diag.SchemaVersionUnsupported,
			Pos:     factory.Pos("/schemaVersion"),
			Message: fmt.Sprintf("schemaVersion must be the string %s, not %s", quoted, describeValue(raw)),
			Hint:    hint,
		})
		return nil, nil
	}
	set, err := schemas.Load(version)
	if errors.Is(err, schemas.ErrUnsupportedVersion) {
		c.Add(diag.Diagnostic{
			Code:    diag.SchemaVersionUnsupported,
			Pos:     factory.Pos("/schemaVersion"),
			Message: fmt.Sprintf("schemaVersion %q is not supported; fctl supports %s", version, quoted),
			Hint:    fmt.Sprintf("set schemaVersion: %q, or use an fctl release that supports %q", example, version),
		})
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("load schemas %s: %w", version, err)
	}
	return set, nil
}

// CheckDocument validates doc against set's schema for doc.Kind, reports
// every problem to c, and reports whether the document is valid.
func CheckDocument(set *schemas.Set, doc *spec.Document, c *diag.Collector) (bool, error) {
	k, ok := doc.Kind.SchemaKind()
	if !ok {
		return false, fmt.Errorf("validate: %s has no schema (kind %s)", doc.Path, doc.Kind)
	}
	err := set.Schema(k).Validate(doc.Value)
	if err == nil {
		return true, nil
	}
	var verr *jsonschema.ValidationError
	if !errors.As(err, &verr) {
		return false, fmt.Errorf("validate %s: %w", doc.Path, err)
	}
	fs, err := newReporter(set, doc).findings(verr)
	if err != nil {
		return false, err
	}
	for _, f := range fs {
		c.Add(f.diagnostic(doc))
	}
	if len(fs) == 0 {
		// An invalid document must never pass silently.
		c.Add(diag.Diagnostic{
			Code:    diag.SchemaInvalidValue,
			Pos:     doc.Pos(""),
			Message: "the document does not match the schema",
		})
	}
	return false, nil
}
