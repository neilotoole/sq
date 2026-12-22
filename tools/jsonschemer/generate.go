package main

import (
	"bytes"
	"io"

	"github.com/neilotoole/sq/cli"
	"github.com/neilotoole/sq/libsq/core/errz"
)

type catalogEntry struct {
	Name        string `json:"name"`
	Description string `json:"description"`
	URL         string `json:"url"`
}

type catalog struct { //nolint:govet // Catalog field order.
	Schema  string         `json:"$schema"`
	Version int            `json:"version"`
	Schemas []catalogEntry `json:"schemas"`
}

func generate(rev string, warnings io.Writer) (collection, error) {
	c := collection{revisionFile: []byte(rev + "\n")}
	cat := catalog{Schema: "https://www.schemastore.org/schema-catalog.json", Version: 1}
	contracts, discoveryErr := cli.OutputContracts()
	if discoveryErr != nil {
		return nil, discoveryErr
	}
	for _, entry := range contracts {
		path := entry.Path()
		if _, exists := c[path]; exists {
			return nil, errz.Errorf("duplicate schema path %s", path)
		}
		data, err := entry.Schema(rev, warnings)
		if err != nil {
			return nil, errz.Wrap(err, path)
		}
		schema, err := compileSchema(bytes.NewReader(data))
		if err != nil {
			return nil, errz.Wrap(err, path)
		}
		if err = validateExamples(schema); err != nil {
			return nil, errz.Wrap(err, path)
		}
		c[path] = data
		cat.Schemas = append(cat.Schemas, catalogEntry{entry.Title, entry.Description, entry.URL(rev)})
	}
	data, err := encode(cat)
	if err != nil {
		return nil, err
	}
	c[catalogFile] = data
	return c, nil
}
