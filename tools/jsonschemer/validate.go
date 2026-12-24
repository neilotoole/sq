package main

import (
	"io"
	"maps"
	"slices"

	validator "github.com/pb33f/jsonschema/v6"

	"github.com/neilotoole/sq/libsq/core/errz"
)

func compileSchema(reader io.Reader) (*validator.Schema, error) {
	doc, err := validator.UnmarshalJSON(reader)
	if err != nil {
		return nil, errz.Wrap(err, "schema")
	}
	const base = "https://example.invalid/schema.json"
	c := validator.NewCompiler()
	c.DefaultDraft(validator.Draft2020)
	c.UseLoader(validator.SchemeURLLoader{})
	if err = c.AddResource(base, doc); err != nil {
		return nil, errz.Err(err)
	}
	schema, err := c.Compile(base)
	return schema, errz.Err(err)
}

// Examples are annotations. Compiling a schema does not check their values.
// Follow the compiled references so a nested example keeps the enclosing
// document's definitions. Only generated schemas require a root example.
func validateExamples(root *validator.Schema) error {
	if len(root.Examples) == 0 {
		return errz.New("missing root example")
	}
	seen := make(map[*validator.Schema]bool)
	var visit func(*validator.Schema) error
	visit = func(s *validator.Schema) error {
		if s == nil || seen[s] {
			return nil
		}
		seen[s] = true
		for i, value := range s.Examples {
			if err := s.Validate(value); err != nil {
				return errz.Wrapf(err, "%s/examples/%d", s.Location, i)
			}
		}
		for _, name := range slices.Sorted(maps.Keys(s.Properties)) {
			if err := visit(s.Properties[name]); err != nil {
				return err
			}
		}
		if sub, ok := s.AdditionalProperties.(*validator.Schema); ok {
			if err := visit(sub); err != nil {
				return err
			}
		}
		for _, children := range [][]*validator.Schema{
			{s.Items2020, s.PropertyNames, s.Ref, s.If, s.Then, s.Else}, s.AnyOf, s.OneOf, s.AllOf,
		} {
			for _, child := range children {
				if err := visit(child); err != nil {
					return err
				}
			}
		}
		return nil
	}
	return visit(root)
}

func validate(schema, input io.Reader) error {
	s, err := compileSchema(schema)
	if err != nil {
		return err
	}
	v, err := validator.UnmarshalJSON(input)
	if err != nil {
		return errz.Wrap(err, "input")
	}
	return errz.Err(s.Validate(v))
}
