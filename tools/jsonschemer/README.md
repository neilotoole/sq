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

## Website checks

Run these commands from a full checkout with release tags, GitHub CLI read access and
the generated Hugo site. Both commands read upstream tags and published GitHub releases.
Neither command uploads files. For transient network failures and HTTP 500, 502,
503 or 504 responses, the tool retries the affected request after one second and
again after three seconds. It reports retries on stderr. Missing files, incorrect
headers and content mismatches get no retries.

- `site build` replaces only the generated `site/public/jsonschema/` subtree and
  appends the Netlify rules to `_redirects` and `_headers`. Use `--output` for a separate
  Hugo output directory. Assembly checks the live inventory on sq.io before returning.
- `site verify` checks the inventory, catalogs and every schema at their canonical paths
  and aliases. It checks response bytes, content type, CORS and cache directives.
  To check an isolated draft, give its origin with `--url`. Use `--nightly` for scheduled
  verification, where the development snapshot can lag behind `master`.

On a release checkout, pass `--release vX.Y.Z` and `--dev-ref COMMIT` to both commands.
Use the SHA of the freshly fetched `origin/master` for the development collection.
On a manual `master` deployment, omit `--release` and use the same commit for both
documentation and development schemas. See [site publication](../../site/README.md#publishing-json-schemas).
