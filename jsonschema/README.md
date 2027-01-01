# JSON Schemas for `sq`

This directory contains [JSON Schemas](https://json-schema.org/overview/what-is-jsonschema)
for [`sq`](https://sq.io/) command output, structured errors and color theme files. Use them to see which fields a
command returns, write a script that reads those fields, or check the output your script
receives after an upgrade.

A JSON Schema is a JSON document that describes the shape of other JSON documents.
It can specify which fields are required, what types their values have, and which values
are allowed. A **validator** reads the schema and reports where a document breaks those rules.

For example, when you run `sq inspect @sales.orders --json`, `sq` describes the `orders`
table in the `@sales` database. The [table schema](cmd/inspect/inspect--table.schema.json)
describes the JSON that `sq` prints. It tells you that `columns` is always an array,
even when empty, and that `comment` may be absent.

## Match the schemas to your version of `sq`

Run `sq version --verbose` and compare **JSON Schema revision** with the contents of
[`REVISION`](REVISION). For scripts, `sq version --json` provides the same information
in `jsonschema.revision` and the catalog URL in `jsonschema.catalog`.

Several releases of `sq` can share a JSON Schema revision. Published revisions such as
`rev1` are immutable, so you can safely pin a revision in a script.

## Get a schema offline

Add `--jsonschema` to the command you intend to run. You can use a fictitious source
or table. The preview checks the arguments and flags without opening the database,
reading credentials or changing your configuration.

```sh
sq inspect @sales.orders --jsonschema -M > orders.schema.json
sq driver ls --jsonschema -M | jq '.examples[0]'
```

Use `-M` to disable color. With the default indentation, the first command writes
the same bytes as [the table schema](cmd/inspect/inspect--table.schema.json) for your
installed revision. Each schema contains all the definitions it needs.

For releases that include `sq-jsonschema.tar`, download it and `checksums.txt` from
the [matching release](https://github.com/neilotoole/sq/releases). Check the archive's
SHA-256 digest against `checksums.txt` before extracting it. The archive expands into
`sq-jsonschema/`.

## Choose a schema

Use `sq help --json` to discover commands and flags. To see which arguments or flags
select a particular schema, run `sq help inspect -jM | jq '.commands.inspect.modes'`.
[`schemacatalog.json`](schemacatalog.json) lists every schema and its URL.

The table shows ordinary commands. **`add`, `mv` and `rm` change your configuration, and
`tbl copy` and `tbl truncate` change your database.** Append `--jsonschema` to preview their
output safely. Here `@sales` is a source handle and `orders` is a table or view.

| Command                                | Schema file                                                                              |
| -------------------------------------- | ---------------------------------------------------------------------------------------- |
| `sq add ./sakila.db --json`            | [`cmd/add/add.schema.json`](cmd/add/add.schema.json)                                     |
| `sq cache location --json`             | [`cmd/cache/cache-location.schema.json`](cmd/cache/cache-location.schema.json)           |
| `sq cache stat --json`                 | [`cmd/cache/cache-stat.schema.json`](cmd/cache/cache-stat.schema.json)                   |
| `sq config get conn.max-open --json`   | [`cmd/config/config-get.schema.json`](cmd/config/config-get.schema.json)                 |
| `sq config location --json`            | [`cmd/config/config-location.schema.json`](cmd/config/config-location.schema.json)       |
| `sq config ls --json`                  | [`cmd/config/config-ls.schema.json`](cmd/config/config-ls.schema.json)                   |
| `sq config theme ls --json`            | [`cmd/config/config-theme-ls.schema.json`](cmd/config/config-theme-ls.schema.json)       |
| `sq config theme show --json`          | [`cmd/config/config-theme-show.schema.json`](cmd/config/config-theme-show.schema.json)   |
| `sq driver ls --json`                  | [`cmd/driver/driver-ls.schema.json`](cmd/driver/driver-ls.schema.json)                   |
| `sq group --json`                      | [`cmd/group/group.schema.json`](cmd/group/group.schema.json)                             |
| `sq help --json`                       | [`cmd/help/help.schema.json`](cmd/help/help.schema.json)                                 |
| `sq inspect @sales --catalogs --json`  | [`cmd/inspect/inspect--catalogs.schema.json`](cmd/inspect/inspect--catalogs.schema.json) |
| `sq inspect @sales --dbprops --json`   | [`cmd/inspect/inspect--dbprops.schema.json`](cmd/inspect/inspect--dbprops.schema.json)   |
| `sq inspect @sales --overview --json`  | [`cmd/inspect/inspect--overview.schema.json`](cmd/inspect/inspect--overview.schema.json) |
| `sq inspect @sales --schemata --json`  | [`cmd/inspect/inspect--schemata.schema.json`](cmd/inspect/inspect--schemata.schema.json) |
| `sq inspect @sales --json`             | [`cmd/inspect/inspect--source.schema.json`](cmd/inspect/inspect--source.schema.json)     |
| `sq inspect @sales.orders --json`      | [`cmd/inspect/inspect--table.schema.json`](cmd/inspect/inspect--table.schema.json)       |
| `sq ls --group --json`                 | [`cmd/ls/ls--group.schema.json`](cmd/ls/ls--group.schema.json)                           |
| `sq ls --json`                         | [`cmd/ls/ls.schema.json`](cmd/ls/ls.schema.json)                                         |
| `sq mv staging sakila --json`          | [`cmd/mv/mv--group.schema.json`](cmd/mv/mv--group.schema.json)                           |
| `sq mv @pg @sakila/pg --json`          | [`cmd/mv/mv--source.schema.json`](cmd/mv/mv--source.schema.json)                         |
| `sq rm @sakila/pg --json`              | [`cmd/rm/rm.schema.json`](cmd/rm/rm.schema.json)                                         |
| `sq src --json`                        | [`cmd/src/src.schema.json`](cmd/src/src.schema.json)                                     |
| `sq tbl copy @sales.orders --json`     | [`cmd/tbl/tbl-copy.schema.json`](cmd/tbl/tbl-copy.schema.json)                           |
| `sq tbl truncate @sales.orders --json` | [`cmd/tbl/tbl-truncate.schema.json`](cmd/tbl/tbl-truncate.schema.json)                   |
| `sq version --json`                    | [`cmd/version/version.schema.json`](cmd/version/version.schema.json)                     |

With no active source, `sq src --json` returns `null`. Scripts can check for an active
source with `jq -e '. != null'`. A successful `sq rm --json` returns an array even for
a single source.

The schemas for `sq config ls` and `sq config get` cover ordinary and verbose output.
Use `--verbose=false` or `--verbose` in scripts to override the saved verbosity setting.
An empty ordinary list is `{}`. An unset option retains its key with a null value.
Both schemas allow new option names. Use `sq config get OPTION --jsonschema` to check
whether your installed version recognizes a particular option.
If you edit `sq.yml` by hand and enter a value of the wrong type, ordinary output
shows the value as written and may fail schema validation.

## Edit configuration

`sq jsonschema config -M` prints [`config.schema.json`](config.schema.json) for `sq.yml`.
Look up its URL in `jsonschema.global.config` in `sq version --json` or `sq help --json`.
`sq config edit` uses `#/$defs/Options` for base options and `#/$defs/Source` for one source.
The editor schema checks for unregistered keys and options that don't apply to a source.
See [editor setup](https://sq.io/docs/cmd/jsonschema-config) for examples and offline use.

## Edit a theme

Use `sq jsonschema theme -M` to print [`theme.schema.json`](theme.schema.json) for a YAML
theme file. Its URL is available as `jsonschema.global.theme` in `sq help --json` and
`sq version --json`. See the [theme guide](../docs/THEMES.md#writing-a-theme) for editor
setup and a sample theme.

## Handle JSON errors

Use `sq jsonschema error -M` to print [`error.schema.json`](error.schema.json).
This schema describes a JSON error on stderr from any command. You can find its URL
in `jsonschema.global.error` in both `sq help --json` and `sq version --json`.

```sh
sq jsonschema error -M | jq '.examples[] | select(.parse_error)'
```

Request JSON diagnostics with `--error.format=json`. Check the command's exit status
and capture stderr separately from stdout. Some failures, such as invalid flags, can
produce text before `sq` selects an error format.

## Read a schema

Open the [table schema](cmd/inspect/inspect--table.schema.json) to see what your script can
expect from `sq inspect @sales.orders --json`.

- `properties` describes each field. The `required` list tells you which fields must
  be present. For a table, those are `name`, `row_count` and `columns`.
- Under `properties`, find `columns`. Its `items` rule applies to every element of the
  array. The reference `"$ref": "#/$defs/Column"` points to the `Column` definition
  under `$defs` in the same file.
- Inside `Column`, `name` is a required string. To extract the column names from
  the output, use `jq -r '.columns[].name'`.

Each schema includes a sample response in `examples[0]`. You can try the filter
on that response without connecting to a database. These commands read the same
example from the downloaded file and from `sq`.

```sh
jq -r '.examples[0].columns[].name' cmd/inspect/inspect--table.schema.json
sq inspect @sales.orders --jsonschema -M | jq -r '.examples[0].columns[].name'
```

For more on these keywords, see the
[JSON Schema tutorial](https://json-schema.org/learn/getting-started-step-by-step).

## Validate command output

Use a [validator](https://json-schema.org/tools) that supports
[JSON Schema Draft 2020-12](https://json-schema.org/draft/2020-12).
This example uses the [Sourcemeta JSON Schema CLI](https://github.com/sourcemeta/jsonschema)
and requires no configured data source. Run it in Bash from the directory containing
this README.

```bash
set -o pipefail
sq driver ls --json -M | jsonschema validate cmd/driver/driver-ls.schema.json -
```

`-M` disables terminal colors. The final `-` tells the validator to read standard input.
With `pipefail`, either a failed `sq` command or a validation error makes the pipeline fail.

If validation fails, check the command's exit status, the schema revision and the
output mode. Validate successful output on stdout against the command schema.
If the command fails, check stderr separately before applying the error schema.
