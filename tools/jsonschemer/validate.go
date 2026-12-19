package main

import (
	"io"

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
