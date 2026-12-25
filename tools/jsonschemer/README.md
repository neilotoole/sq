# Maintaining JSON Schemas

Run `go run . generate` or `go run . check` here. The tool imports the
[command contracts](../../cli/jsonschema.go) and [renderer](../../cli/schemagen)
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

## Comparing collections

Build with `make jsonschemer` and run these examples from the repository root.

```sh
dist/jsonschemer diff v0.57.0
dist/jsonschemer diff v0.57.0 HEAD --command inspect
dist/jsonschemer diff HEAD --command "driver ls"
dist/jsonschemer diff HEAD --generated
dist/jsonschemer diff v0.57.0 HEAD --command inspect --markdown > inspect.md
```

Each input is a local Git revision or a directory containing `REVISION`,
`schemacatalog.json` and the schemas. Use `git:REF` if a directory has the same name.
Omitting the second input compares against `jsonschema/` on disk. Use `--generated`
in place of the second input to compare with fresh schemas in memory. Rebuild
`jsonschemer` after editing Go types. This mode uses the current Git checkout and leaves
the files on disk untouched. It links to `HEAD` only if the generated collection matches
the committed files byte for byte.

The report groups changes by command and mode. By default it prints aligned text columns.
Use `--markdown` for Markdown tables and `--command "jsonschema error"` for the shared
error document. Paths use `[]` for array items and `[*]` for dictionary
values. `[propertyNames]` marks a rule for the keys themselves. For example, adding a
theme element changes `styles[propertyNames]` and the corresponding rules under
`dark.styles` and `light.styles`. A key such as `options["driver.mysql.tinyint1-as"]` contains literal dots.

In Markdown, the report header links to each catalog. The **Before** and **After** headings
link to the schema on each side of the comparison. Offline comparisons link all Git inputs
to exact commits on GitHub. This includes tags because a failed release can leave a tag
whose schemas were never published. For a working tree
comparison, save the report in the directory where you ran the command so the relative links
to `jsonschema/` work. Other directories, such as `scratch/candidate`, have no links.

The comparison covers the constraints emitted by `sq`. It follows local references and
ignores annotations. The report summarizes a new object in one row. When a dictionary
key gets or loses a declaration, the report shows the field's own rules, such as an
enum or a minimum, even if the dictionary allows any value. For a dictionary with a
value schema, it also compares nested fields. A driver can change how it spells a
value without changing its type. Review those changes separately. A difference exits
successfully. A malformed collection or unknown command fails.

Conditional edits use `[if]`, `[then]` and `[else]` to identify the predicate and
branches. For example, `$[else][then].options` is an options rule in the second
case of a chain. The comparison follows local references in each branch and
preserves the order of nested conditions. It summarizes an entire added or
removed conditional in one row.

The tool combines independent constraints alongside a local `$ref` with the referenced
definition. It takes the union of both `required` lists. Other conflicting constraints
on the same keyword or separate scopes for `properties` and `additionalProperties`
stop the comparison.

The tool also stops when it cannot tell which rules repeat during recursion. For
example, a `minProperties` bound on the root group can differ from a bound on every
subgroup. This ambiguity can arise when a recursive `$ref` has sibling constraints
or when recursion targets a conditional or a branch of `allOf`, `anyOf` or `oneOf`
at the same output path. Other unsupported constructs include `dependencies`,
`$recursiveRef`, `patternProperties` and tuple validation.

## Preparing a release

Use `go run . release prepare VERSION` to update an untagged candidate and write its
archive. It prints structural changes since the previous published release and writes
`comparison.md` and `comparison-inspect.md` beside the archive in `dist-jsonschema/`.
These reports link to the permanent revision URLs on [sq.io](https://sq.io). A new
revision's links work after publication. Once tagged, preparation only verifies the
existing candidate.

Use `go run . release verify VERSION` for a read-only check at either stage. Verification
checks the candidate on disk and then builds the comparison in memory. An unsupported
comparison fails verification. Add `--markdown` to print the full report. Both commands
use Git and the GitHub CLI to check published history. Run `go run . release archive` to reproduce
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
  It also checks that `/jsonschema` and `/jsonschema/` return HTTP 302 to `/docs/jsonschema/`
  on the same site. The redirects and JSON files must all send
  `Cache-Control: public, max-age=0, must-revalidate`.
  To check an isolated draft, give its origin with `--url`.
  Use `--nightly` for scheduled verification, where the development snapshot can lag behind
  `master`. Until the first deployment of the redirect, nightly verification skips the two
  root paths. Both modes reject redirects on JSON files, including aliases.

On a release checkout, pass `--release vX.Y.Z` and `--dev-ref COMMIT` to both commands.
Use the SHA of the freshly fetched `origin/master` for the development collection.
On a manual `master` deployment, omit `--release` and use the same commit for both
documentation and development schemas. See [site publication](../../site/README.md#publishing-json-schemas).
