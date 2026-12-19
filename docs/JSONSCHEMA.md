# JSON Schemas for `sq` output

Each file below [jsonschema/cmd](../jsonschema/cmd) validates a successful, uncolored
JSON response from one command or mode. The six `inspect` modes and `driver ls` are
covered. A subcommand adds a path component. An output mode adds a double hyphen.
For example, `driver/ls.schema.json` and `inspect--table.schema.json` each contain
all the definitions they need. A validator can use them offline.

## Changing a contract

Run `make jsonschema`, inspect the generated diff and use `make jsonschema-check` to
verify a clean regeneration. The generator reflects Go types and applies writer-specific
rules in [inspect.go](../tools/jsonschemer/inspect.go). Edit field descriptions in the
first paragraph of the corresponding Go field comments. Regeneration overwrites manual
edits to the schema files.

Register each type emitted under `$defs` in
[definitions.go](../tools/jsonschemer/definitions.go) with a unique PascalCase name and
a short description for users. All schemas that reference the type share that name and
description. Expanded roots and inline values need no registration unless they also
appear under `$defs`. Generation fails for missing or invalid registrations and warns
about entries unused across the entire collection.

Test the actual writer with `go test -count=1 -run '^TestJSONSchema$' ./cli`.
Use the [Sakila configuration](SAKILA.md) for external databases.

For a new command, register the entry point in [generate.go](../tools/jsonschemer/generate.go),
check every writer transformation and add acceptance cases. Test valid and invalid
inputs. Keep driver-specific properties open. For metadata objects, name the allowed
keys, including optional ones. Verify omissions, explicit zeros and nulls against
serialized output. The first revision requires `tables: []` for an empty source and
`columns: []` for a zero-column table, including tables nested in source output.
Empty database properties produce `{}`. Empty catalog and schema listings produce `[]`.
The JSON and YAML writers apply all five rules to successful output.

## Checking schemas

`make jsonschema-lint` runs Vacuum and Sourcemeta offline after installing dependencies.
This is part of `make lint`. The [lint script](../scripts/lint-jsonschema.sh) explains
the rule exceptions. Keep the top-level examples exception until rev2 includes examples.

Run `make jsonschema-test` to check the generator's fixtures and actual CLI output with
both pb33f and Sourcemeta. Use `SQ_TEST_JSONSCHEMA_FULL=1` after `make deps` to enable
the second validator for individual Go tests. For example, run the SQLite case with

```sh
SQ_TEST_JSONSCHEMA_FULL=1 go test -count=1 -run '^TestJSONSchema$/empty-source$' ./cli
```

The default Go tests use pb33f alone. The CLI suite skips under `-short`. The
additional validator is a test dependency and ships with neither binary.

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
