# Maintaining JSON Schemas

Run `go run . generate` or `go run . check` here. The tool imports the
[command contracts](../../cli/jsonschema.go) and [renderer](../../internal/outputschema)
from this checkout via a local module replacement. Building it requires the same CGO
toolchain as `sq`. Run `make jsonschemer` at the repository root to reuse the SQLite
build tags from `make build`. Rebuild after editing contracts, examples or field comments.

A normal build of `sq` does not require this module. Once built, the validator can run
outside the checkout. Give it a local schema and either one input file or a document
on stdin. The following example runs from `tools/jsonschemer/` with `sq` on your PATH.

```sh
sq driver ls --json -M | go run . validate ../../jsonschema/cmd/driver/driver-ls.schema.json
go test ./...
```

Generation and freshness checks require a top-level example for every
schema and validate the examples on definitions and properties too. See
[Maintaining examples](../../docs/JSONSCHEMA.md#maintaining-examples).

The catalog test uses a local copy of the
[SchemaStore catalog schema](https://www.schemastore.org/schema-catalog.json).
Review and retest the fixture when updating the catalog format.

## Preparing a release

Use `go run . release prepare VERSION` to update an untagged candidate and write its
archive. Once tagged, preparation only verifies the existing candidate. Use
`go run . release verify VERSION` for a read-only check at either stage. Both commands use
Git and the GitHub CLI to check published history. Run `go run . release archive` to reproduce
the archive at `dist-jsonschema/sq-jsonschema.tar`. Use `--output` to change its location
and `--root` to package another checkout. See [release preparation](../../docs/RELEASING.md)
before using `--supersede`.

Generation, freshness, preparation and verification depend on the compiled types. Run
these commands from the target checkout's tool module. Use `generate --output DIR` to
write a separate collection for comparison. Pass a dedicated output directory because
generation removes obsolete `*.schema.json` files at its root and under `cmd/`.
