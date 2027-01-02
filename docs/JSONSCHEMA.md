# JSON Schemas for `sq`

For a list of supported commands and an offline validation example, see the
[consumer guide](../jsonschema/README.md). This guide explains how `sq` discovers,
generates and tests those schemas.

Each file under [`jsonschema/cmd/`](../jsonschema/cmd) describes a successful, uncolored
JSON response from one command or mode. Each top-level command has a directory. Join
command names with single hyphens, as in `driver/driver-ls.schema.json`. A double hyphen
introduces a mode, as in `inspect/inspect--table.schema.json`. The group trees returned
by `sq group`, `sq ls --group` and a group rename with `sq mv` use a local recursive
reference so each schema works offline.

The first collection, `rev1`, ships with v0.57.0. Source option types assume valid
configuration. When a user edits `sq.yml` by hand, `sq` can preserve a value such as
`conn.max-open: null` or `conn.max-open: nonsense` so the user can inspect and repair it.
A command that prints the saved options can then succeed even if its JSON fails validation.
Saving the configuration drops null options and rejects invalid values.

[`error.schema.json`](../jsonschema/error.schema.json) describes structured errors
written to stderr. Run `sq jsonschema error -M` to print it offline. Use
`--error.format=json` to request JSON diagnostics, including argument validation
errors. A failure before flag parsing completes can still produce text. Some commands
report individual failures inline.

## Discovering commands

`sq help --json` returns the public command inventory. Use `sq help --jsonschema` for
its schema. The `--help` flag always requests text help. The keys under `commands`
are space-separated paths such as `driver ls`. The `sq` entry describes implicit SLQ
queries. Use `sq help driver --json` for a command and its descendants, or use
`sq help driver ls --json` for just the leaf. Paths and parent links remain canonical
in a filtered response, even when the caller uses an alias.

The top-level `jsonschema` object is the same in full and filtered help, `sq version -j`
and `sq version --yaml`. It contains the collection revision, catalog URL and a `global`
map of schema names to URLs. Use `sq jsonschema NAME` to retrieve a global schema.

```sh
sq help --json | jq '.commands | keys'
sq help --json | jq '.jsonschema.global'
sq help inspect -j | jq '.commands.inspect.modes'
sq help driver ls -j | jq '.commands["driver ls"].flags'
```

A runnable command can perform an operation without a subcommand. It may still require
arguments or flags. A group such as `driver` only displays help by itself.
`flags` includes inherited flags, declared defaults before user configuration, and static
supported values when provided. Omitted choices do not imply that all values are valid.
`conflicts_with` lists unconditional flag conflicts. For example, `--jsonschema`
conflicts with `--yaml`. A value-dependent rule such as `--format` accepting only
`json` with `--jsonschema` is checked when parsing the command.
If `modes` is absent, the command has no `--jsonschema` preview. The global error
schema has its own command, `sq jsonschema error`. The input schemas for `sq.yml` and YAML color
themes are available through `sq jsonschema config` and `sq jsonschema theme`. All
three have URLs under `jsonschema.global`.

Use `modes.default.jsonschema` for an unnamed output. A command can have both
a default and named modes. For example, `sq ls` lists sources in the active group and
its descendants, while `sq ls --group` returns the group tree starting at the root.
A group argument overrides either starting point.

Arguments can select a mode, too. For example, `.actor` selects the `table` mode
of `inspect`. With no target, `sq inspect` uses the source mode for piped input or
the active source. Flags such as `--overview` apply only to the source mode.

## Previewing JSON output

Place `--jsonschema` after the full command path to print the schema for its JSON
output. For example, use `sq driver ls --jsonschema`. The flag can appear before or
after positional arguments.

```sh
sq inspect @sakila/pg --overview --jsonschema
sq inspect @sakila/pg.actor --jsonschema
sq driver ls --jsonschema
```

The CLI checks the arguments and flag combinations before looking up the schema. It
skips config loading, credential resolution, stdin and source access. The source and
table can be fictitious. A successful lookup says nothing about whether the command
would succeed against a particular database.

This applies to commands that change the configuration, too. These examples leave
the configuration untouched, even if the sources and groups exist.

```sh
sq add ./sakila.db --jsonschema
sq mv @pg prod --jsonschema
sq mv staging prod --jsonschema
sq rm @pg staging --jsonschema
```

For `mv`, the first argument selects the output. Moving or renaming a handle returns
a source. Renaming a group returns the destination group tree. The `add` preview checks
explicit handles and storage flags without probing the location or reading a password.

The same goes for `tbl copy` and `tbl truncate`, which change a database. The preview checks that
each argument names a table, but not that the source or the table exists.

```sh
sq tbl copy @pg.actor --jsonschema
sq tbl truncate @pg.actor .film --jsonschema
```

### Empty results in JSON and YAML

The table describes successful commands with `--json` or `--yaml`. To inspect the
structure without changing data or configuration, use `--jsonschema`.

| Command                                      | Successful empty result                           |
| -------------------------------------------- | ------------------------------------------------- |
| `sq inspect @src`                            | `"tables": []`                                    |
| `sq inspect @src.table`                      | `"columns": []`, also for a table inside a source |
| `sq inspect @src --dbprops`                  | `{}`                                              |
| `sq inspect @src --catalogs` or `--schemata` | `[]`                                              |
| `sq src`                                     | `null` when no source is active                   |
| `sq rm`                                      | `[]` when removing a group with no sources        |

An unsupported operation still fails. On success, `sq rm --json` and `sq rm --yaml`
list removed sources regardless of verbosity. Removing one source yields a one-element
array. Removing the root group from an empty collection yields `[]`. Earlier builds
could produce no output, so scripts that checked for empty stdout should check the
array length instead. Plain text remains silent unless verbose output is enabled.

### Saving a schema

The CLI generates the schema on demand. `--json` is optional. Other output formats
and `--output` are incompatible with `--jsonschema`. By default, the schema uses the
same indentation as the published file. Use `--compact` (`-c`) to print it on one line.

Like other JSON output, schemas use color on supported terminals. Redirecting stdout
produces plain JSON unless `FORCE_COLOR` enables color. Use `-M` or set `NO_COLOR`
to disable color. For example, `sq driver ls --jsonschema -M > ls.schema.json` saves
the published formatting and `sq driver ls --jsonschema -Mc` prints compact JSON.

Schemas are printed before `sq` loads its config, so they use the `default` theme's colors
unless you name a theme with `--theme`. The `theme` and `theme.mode` options in your config
don't apply, and `sq` doesn't ask the terminal for its background: a theme with dark and light
colors uses its light mode only if the `COLORFGBG` envar says the background is light.

## Reading examples

Each schema includes at least one complete example of the JSON it describes. The first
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

The [command registry](../cli/command_registry.go) belongs to one Cobra command tree.
Each command that offers `--jsonschema` registers a function that builds its contracts.
The CLI selects a mode and looks up the contract for that command. Ordinary invocations
skip contract construction. Register static choices with `setFlagSupportedValues` to
share them with shell completion. `addOptionFlag` records the configuration key.
Keep positional arguments and mode selectors with the command metadata. Use
`markCommandGroup` for help-only parents. JSON discovery uses the command tree
before loading configuration and never runs shell completers. Use `setFlagDescription`
for extra detail specific to the command. For publication, `jsonschemer` calls `cli.OutputContracts()`
to collect all the contracts in schema path order without running any commands.

Building `jsonschemer` requires the same CGO toolchain as `sq` because it imports the CLI
and its drivers. The Makefile passes the same SQLite build tags to both programs so Go
can reuse the compiled drivers.

The [shared renderer](../cli/schemagen/render.go) reflects a Go type and applies the
contract's constraints, or calls `Contract.Generate` for a custom schema. Both paths share
the dialect, canonical ID, descriptions, examples and keyword ordering. Go reflection omits comments.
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

To preview structural changes before regenerating files, run `make jsonschemer` and
`dist/jsonschemer diff HEAD --generated`. The [comparison tool](../tools/jsonschemer/README.md#comparing-collections)
shows the fields a script reads. It ignores edits to descriptions and examples. On a PR,
the `jsonschema-diff` job uses the merge base as its baseline.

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
For example, `schemagen.MinItems("columns", 1)` applies to the columns of an index.
A table can have zero columns. Use `Contract.Omit` for fields that a writer suppresses
on a plain struct root, such as `tables` in the overview. The renderer excludes those
fields before collecting definitions.

Register the contract factory next to the command's JSON flag. For example,
`schemas.add(cmd, driverListContracts, nil)` also installs the `--jsonschema` flag.
The registry derives the command path from Cobra. A command with one output shape
uses an empty mode and a nil selector. For multiple modes, share a parser with
ordinary execution that can select a mode using only arguments and flags.
Test valid and invalid inputs and add acceptance cases for each output shape.

For a global schema, register a subcommand of `sq jsonschema` with `global: true`
and a single contract. The command name becomes the schema filename stem. Add its
URL to `buildinfo.JSONSchemaFor` and its writer source to `cli/jsonschema_docs.go`
if needed. The help test compares the advertised names and URLs with the registrations.

Use `Contract.Generate` when a single Go type cannot describe the document. For example,
the [theme file schema](../cli/output/theme/schema.go) constrains style names with
`propertyNames`. It has YAML examples in [the CLI](../cli/cmd_jsonschema_examples.go).
`make jsonschema-test` validates the built-in YAML files and invalid fixtures with both
validators. The loader can still warn about an unknown key and use the rest of a file.

The [configuration schema](../cli/cmd_jsonschema_config.go) covers the current `sq.yml`
layout. The public fragments `#/$defs/Options` and `#/$defs/Source` describe the two
`sq config edit` buffers. Keep these names stable. The YAML store and editor use the
build's revision in a first-line `# $schema:` comment. The store refreshes it on a save,
including a migration. Loading alone never triggers a save for this purpose.
The short comment requires YAML language server 1.22.0 or later.
`config.version` tracks migrations independently of the JSON Schema revision.

Build the option properties from `RegisterDefaultOpts`. Keep the file schema strict about
option names, including the per-driver subsets selected by `filterOptionsForSrc`. Update the
driver conditions when adding a driver with its own options. `TestConfigSchemaSourceOptions`
checks the schema against the option tags for every registered driver. Run `make jsonschema-test`
to check the defaults, driver options and an unrecognized driver. The schema doesn't change
the loader's handling of older files or resolve placeholders in source locations.

The schemas for `config get` and `config ls` each use `anyOf` for ordinary and verbose
output. A preview does not read the saved verbosity setting. A preview with `--src`
can check the syntax and source scope of an option, but only execution knows the
source driver. Ordinary output allows additional keys so readers can accept options
from newer builds. A schema alone cannot tell you whether an option is registered in
your installed version. Use `sq config get OPTION --jsonschema` to check that.
Known option types describe valid configuration. In particular, a
hand-edited value shown for repair can fall outside its declared type.

For an object that can be absent, `Contract.Nullable` permits a top-level JSON null.
With no active source, `sq src --json` and `sq src --yaml` print `null`. Plain text
still prints nothing. A source inside a list is always an object. Source options
derive their known keys from the source-scoped options registry and allow additional
keys. The type of a duration in JSON is a string.

Test the actual writer with `go test -count=1 -run '^TestJSONSchema$' ./cli`.
Use the [Sakila configuration](SAKILA.md) for external databases.

If the value of a required field isn't known, such as a row count that the database doesn't report,
output `null`. Don't use a sentinel such as `-1`, which a script can add up or compare by mistake. In
Go, use a pointer without `omitempty`, and add `schemagen.OrNull` after any other constraint on the
property. An optional field, such as `size`, can be left out instead.

Keep driver-specific properties open. For metadata objects, name the allowed
keys, including optional ones. Verify omissions, explicit zeros and nulls against
serialized output. Test [empty results](#empty-results-in-json-and-yaml) in both writers.
Include nil and empty inputs and check that errors still propagate.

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
