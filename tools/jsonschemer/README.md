# Maintaining JSON Schemas

Run `go run . generate` or `go run . check` here. Generation uses the source types
and [renderer](../../internal/outputschema) in this checkout via a local module replacement.
Rebuild the tool after editing field comments or types. A normal build of `sq` does
not require this module. The validator can run anywhere.
Give it a local schema and either one input file or a document on stdin.

```sh
sq driver ls --json -M | go run . validate ../../jsonschema/cmd/driver/ls.schema.json
go test ./...
```

Generation and freshness checks require a top-level example for every command
schema and validate the examples on definitions and properties too. See
[Maintaining examples](../../docs/JSONSCHEMA.md#maintaining-examples).

The catalog test uses a local copy of the
[SchemaStore catalog schema](https://www.schemastore.org/schema-catalog.json).
Review and retest the fixture when updating the catalog format.

## Preparing a release

Use `go run . release prepare VERSION` to update a candidate and build its archive.
Run `go run . release verify VERSION` for a read-only check. Both commands use Git and
the GitHub CLI to check published history. Run `go run . release archive` to reproduce
the archive at `dist-jsonschema/sq-jsonschema.tar`. Use `--output` to change its location
and `--root` to package another checkout. See [release preparation](../../docs/RELEASING.md)
before using `--supersede`.

Generation, freshness, preparation and verification depend on the compiled types. Run
these commands from the target checkout's tool module. Use `generate --output DIR` to
write a separate collection for comparison. Pass a dedicated output directory because
generation removes obsolete schema files under its `cmd/` subtree.
