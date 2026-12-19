# JSON Schemas for `sq` output

Each file below [jsonschema/cmd](../jsonschema/cmd) validates a successful, uncolored
JSON response from one command or mode. The six `inspect` modes and `driver ls` are
covered. A subcommand adds a path component. An output mode adds a double hyphen.
For example, `driver/ls.schema.json` and `inspect--table.schema.json` each contain
all the definitions they need. A validator can use them offline.

## Changing a contract

Run `make jsonschema`, inspect the generated diff and use `make jsonschema-check` to
verify a clean regeneration. The generator reflects Go types, extracts the first
paragraph of comments and applies writer-specific rules in
[inspect.go](../tools/jsonschemer/inspect.go). Fix inaccurate descriptions in
the source comments. An edit to a generated file will be lost at regeneration.
Test the actual writer with `go test -count=1 -run '^TestJSONSchema$' ./cli`.
Use the [Sakila configuration](SAKILA.md) for external databases.

For a new command, register the entry point in [generate.go](../tools/jsonschemer/generate.go),
check every writer transformation and add acceptance cases. Test valid and invalid
inputs. Keep driver-specific properties open. For metadata objects, name the allowed
keys, including optional ones. Verify omissions, explicit zeros and nulls against
serialized output. The first revision permits null tables on empty sources and
null columns on zero-column Postgres tables.

## Identity and discovery

`jsonschema/REVISION` identifies the entire collection. A standard Go build embeds
it in `sq`. Read `sq version -j` for the revision and the catalog URL. A catalog
entry links to the canonical schema identified by its `$id`. The catalog format
version is independent of the collection revision.

The development identifier is `dev`. Local generation retains a matching numbered
revision. Changes to schema or catalog bytes, including descriptions, return the
collection to `dev`. A revert stays at `dev` until release preparation compares
the collection with its published baseline. These local checks need no Git history.

Numbered revisions are immutable. Application releases may share a revision, and
each tagged checkout stores its current collection. The `introduced` field in
`revisions.json` identifies the original release for each revision. Read a release
tag's `REVISION` to find the applicable revision. See the [release procedure](RELEASING.md)
for preparation and verification.

The offline distribution is an uncompressed USTAR archive with one `sq-jsonschema/`
directory. Rebuild a reused revision from the originating tag's inputs, including
the original README and license. Verify the complete archive size and SHA-256 against
the manifest. Keep the manifest itself outside the archive.

A revision number makes no promise of compatibility. Check for changes to field
meanings as well as structure. For example, a database type name can change spelling
while remaining a valid string.
