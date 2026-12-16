package schemas

import (
	"net/url"
	"strings"

	"github.com/santhosh-tekuri/jsonschema/v6"
)

// locIndex maps schema locations, relative to base, to compiled schemas.
// Set and XFctlSet embed it, so both satisfy pkg/validate's schemaIndex.
type locIndex struct {
	base  string
	byLoc map[string]*jsonschema.Schema
}

// Relative returns location, an absolute schema location as found in
// jsonschema.Schema.Location or jsonschema.ValidationError.SchemaURL, relative
// to the index's base URL with each fragment token percent-decoded, for example
// "common.schema.json#/$defs/nonEmptyString" or "factory.schema.json#".
// A location outside the set is returned unchanged.
func (s *locIndex) Relative(location string) string {
	rest, ok := strings.CutPrefix(location, s.base)
	if !ok {
		return location
	}
	file, frag, hasFrag := strings.Cut(rest, "#")
	if !hasFrag {
		return file
	}
	if frag == "" {
		return file + "#"
	}
	toks := strings.Split(frag, "/")
	for i, t := range toks {
		if d, err := url.PathUnescape(t); err == nil {
			toks[i] = d
		}
	}
	return file + "#" + strings.Join(toks, "/")
}

// Lookup returns the compiled schema or subschema at rel, a location in the
// form Relative returns.
func (s *locIndex) Lookup(rel string) (*jsonschema.Schema, bool) {
	sch, ok := s.byLoc[rel]
	return sch, ok
}

// index records sch and every schema reachable from it under its relative
// location.
func (s *locIndex) index(sch *jsonschema.Schema) {
	if sch == nil {
		return
	}
	key := s.Relative(sch.Location)
	if _, seen := s.byLoc[key]; seen {
		return
	}
	s.byLoc[key] = sch

	s.index(sch.Ref)
	s.index(sch.RecursiveRef)
	if sch.DynamicRef != nil {
		s.index(sch.DynamicRef.Ref)
	}
	for _, list := range [][]*jsonschema.Schema{sch.AllOf, sch.AnyOf, sch.OneOf, sch.PrefixItems} {
		for _, c := range list {
			s.index(c)
		}
	}
	for _, c := range []*jsonschema.Schema{
		sch.Not, sch.If, sch.Then, sch.Else, sch.PropertyNames, sch.Items2020,
		sch.Contains, sch.UnevaluatedProperties, sch.UnevaluatedItems, sch.ContentSchema,
	} {
		s.index(c)
	}
	for _, c := range sch.Properties {
		s.index(c)
	}
	for _, c := range sch.PatternProperties {
		s.index(c)
	}
	for _, c := range sch.DependentSchemas {
		s.index(c)
	}
	switch v := sch.AdditionalProperties.(type) {
	case *jsonschema.Schema:
		s.index(v)
	}
	switch v := sch.Items.(type) {
	case *jsonschema.Schema:
		s.index(v)
	case []*jsonschema.Schema:
		for _, c := range v {
			s.index(c)
		}
	}
	if v, ok := sch.AdditionalItems.(*jsonschema.Schema); ok {
		s.index(v)
	}
}
