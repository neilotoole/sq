# Maintaining JSON Schemas

Run `go run . generate` or `go run . check` here. Generation uses the source types
in this checkout via a local module replacement. The validator can run anywhere.
Give it a local schema and either one input file or a document on stdin.

```sh
sq driver ls --json -M | go run . validate ../../jsonschema/cmd/driver/ls.schema.json
go test ./...
```

The catalog test uses a local copy of the
[SchemaStore catalog schema](https://www.schemastore.org/schema-catalog.json).
Review and retest the fixture when updating the catalog format.
