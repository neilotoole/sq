# JSON Schemas for `sq` output

Each file below [jsonschema/cmd](../jsonschema/cmd) validates a successful, uncolored
JSON response from one command or mode. The six `inspect` modes and `driver ls` are
covered. A subcommand adds a path component. An output mode adds a double hyphen.
For example, `driver/ls.schema.json` and `inspect--table.schema.json` each contain
all the definitions they need. A validator can use them offline.

## Previewing JSON output

Append `--jsonschema` to a supported command to print the schema for its JSON output.

```sh
sq inspect @sakila/pg --overview --jsonschema
sq inspect @sakila/pg.actor --jsonschema
sq driver ls --jsonschema
```

The CLI checks the arguments and flag combinations before looking up the schema. It
skips config loading, credential resolution, stdin and source access. The source and
table can be fictitious. A successful lookup says nothing about whether the command
would succeed against a particular database.

The CLI generates the schema on demand. `--json` is optional. Other output formats
and `--output` are incompatible with `--jsonschema`. By default, the schema uses the
same indentation as the published file. Use `--compact` (`-c`) to print it on one line.

Like other JSON output, schemas use color on supported terminals. Redirecting stdout
produces plain JSON unless `FORCE_COLOR` enables color. Use `-M` or set `NO_COLOR`
to disable color. For example, `sq driver ls --jsonschema -M > ls.schema.json` saves
the published formatting and `sq driver ls --jsonschema -Mc` prints compact JSON.

## Reading examples

Each schema includes a complete example of the command's JSON output. The first
element of `examples` is one response, even when the command returns an array.

```sh
sq inspect @sakila/pg.actor --jsonschema -M | jq '.examples[0]'
sq driver ls --jsonschema -M | jq '.examples[0][] | .type'
sq inspect .actor --jsonschema -M | jq '."$defs".Column.properties.base_type.examples'
```

The examples use a small, fictional subset of Sakila and a fixed selection of drivers.
They illustrate the shape of the response. The installed drivers and the contents of
the selected source have no effect on these values.

## Building and packaging

A normal `go build` or `go install` includes the renderer. Use the usual SQLite build
tags for distribution. Keep `jsonschema/REVISION` in the source package. Building the
CLI requires no schema generation step, Git checkout, release flags, Bun, validators
or `tools/jsonschemer` module. The JSON files in `jsonschema/` are publication outputs.
An installed binary works without those files or the Go toolchain.

The [command registry](../cli/jsonschema.go) belongs to one Cobra command tree.
Each command that offers `--jsonschema` registers a function that builds its contracts.
The CLI selects a mode and looks up the contract for that command. Ordinary invocations
skip contract construction. For publication, `jsonschemer` calls `cli.OutputContracts()`
to collect all the contracts in schema path order without running any commands.

Building `jsonschemer` requires the same CGO toolchain as `sq` because it imports the CLI
and its drivers. The Makefile passes the same SQLite build tags to both programs so Go
can reuse the compiled drivers.

The [shared renderer](../internal/outputschema/render.go) reflects the selected Go type,
applies the contract's constraints and orders the result. Go reflection omits comments.
The compiler embeds selected source files from [libsq](../libsq/metadata_docs.go) and
[the CLI](../cli/jsonschema_docs.go). The first schema request parses those declarations
in memory. Later requests in that process reuse the field comments.

Rebuilding after an edit to a field or its comment picks up that change immediately.
The revision still comes from `REVISION` until a maintainer regenerates the collection.
For a modified build, use its own `--jsonschema` output. The release checks require
the registered schemas to match the published files byte for byte.

## Changing a contract

Run `make jsonschema`, inspect the generated diff and use `make jsonschema-check` to
verify a clean regeneration. Edit field descriptions in the first paragraph of the
corresponding Go field comments. When adding declarations in a new file, include it in
the appropriate `go:embed` directive. Regeneration overwrites manual edits to the
schema files.

Declare contracts, their nested types and any extra constraints beside the command in
`cli/cmd_*_schema.go`. See [driver ls](../cli/cmd_driver_schema.go) for a single output
and [inspect](../cli/cmd_inspect_schema.go) for multiple modes. Reflect the types the
JSON writer serializes, including wrappers such as
[`jsonw.CatalogEntry`](../cli/output/jsonw/metadatawriter.go).

A type under `$defs` needs a PascalCase name and a short description. Names must be
unique within a contract. Share models explicitly where the definitions agree. For
example, the table model is both the root of the table contract and a nested definition
in the source contract. An expanded root needs no definition name of its own.
Generation rejects missing or conflicting definitions and warns about unused ones.

Use `WithConstraints` for rules that Go types and struct tags leave implicit.
For example, `outputschema.MinItems("columns", 1)` applies to the columns of an index.
A table can have zero columns. Use `Contract.Omit` for fields that a writer suppresses
on a plain struct root, such as `tables` in the overview. The renderer excludes those
fields before collecting definitions.

Register the contract factory next to the command's JSON flag. For example,
`schemas.add(cmd, driverListContracts, nil)` also installs the `--jsonschema` flag.
The registry derives the command path from Cobra. A command with one output shape
uses an empty mode and a nil selector. For multiple modes, share a parser with
ordinary execution that can select a mode using only arguments and flags.
Test valid and invalid inputs and add acceptance cases for each output shape.

Test the actual writer with `go test -count=1 -run '^TestJSONSchema$' ./cli`.
Use the [Sakila configuration](SAKILA.md) for external databases.

Keep driver-specific properties open. For metadata objects, name the allowed
keys, including optional ones. Verify omissions, explicit zeros and nulls against
serialized output. The first revision requires `tables: []` for an empty source and
`columns: []` for a zero-column table, including tables nested in source output.
Empty database properties produce `{}`. Empty catalog and schema listings produce `[]`.
The JSON and YAML writers apply all five rules to successful output.

## Maintaining examples

Keep examples short and deterministic. Use typed Go values in
[cmd_driver_examples.go](../cli/cmd_driver_examples.go) and
[cmd_inspect_examples.go](../cli/cmd_inspect_examples.go). Register them alongside
the corresponding models in the command's `*_schema.go` file.

- Use `WithExamples` on the root for complete responses. For metadata, pass
  `metadataExample(exampleSource)` or the corresponding callback for that mode.
  The [adapter](../cli/jsonschema_examples.go) sends fixed inputs through the JSON writer
  to preserve field order and omissions.
- Use `WithExamples` for a nested definition when an example helps explain the type.
- Use `WithPropertyExamples` for selected fields, keyed by the serialized JSON name.
  Generation rejects unknown properties, including fields omitted in that mode.

Examples are part of the published revision. Keep live data, secrets, timestamps from
the current clock and machine-specific paths out of them.

## Checking schemas

`make jsonschema-lint` runs Vacuum and Sourcemeta offline after installing dependencies.
This is part of `make lint`. The [lint script](../scripts/lint-jsonschema.sh) explains
the rule exceptions. Sourcemeta checks the examples during lint. During generation,
`jsonschemer` requires a root example and validates each example against the schema
where it appears, including referenced definitions and individual properties.

Run `make jsonschema-test` to check the generator's fixtures and actual CLI output with
both pb33f and Sourcemeta. Use `SQ_TEST_JSONSCHEMA_FULL=1` after `make deps` to enable
the second validator for individual Go tests. For example, run the SQLite case with

```sh
SQ_TEST_JSONSCHEMA_FULL=1 go test -count=1 -run '^TestJSONSchema$/empty-source$' ./cli
```

The default Go tests use pb33f alone. The writer tests skip under `-short`. The
`--jsonschema` tests run in both suites and compare stdout with the files on disk.
The additional validator is a test dependency and ships with neither binary.

## Identity and discovery

`jsonschema/REVISION` identifies the entire collection. A standard Go build embeds
this identifier in `sq`. Read `sq version -j` for the revision and catalog URL. A catalog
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
