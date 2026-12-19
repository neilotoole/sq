# JSON Schemas for `sq` output

This directory contains [JSON Schemas](https://json-schema.org/overview/what-is-jsonschema)
for [`sq`](https://sq.io/) command output and structured errors. Use them to see which fields a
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

To get a matching copy, download `sq-jsonschema.tar` and `checksums.txt` from the
[`sq` release](https://github.com/neilotoole/sq/releases) you installed. Compare the
archive's SHA-256 digest with its entry in `checksums.txt` before extracting it.
The archive expands into `sq-jsonschema/`.

## Choose a schema

Use `sq help --json` to discover commands, flags and output modes in your installed
binary. To see one command's schemas, try `sq help inspect -j | jq '.commands.inspect.modes'`.
To obtain a schema without accessing a database, append `--jsonschema` to the command.

[`schemacatalog.json`](schemacatalog.json) lists every schema and its URL.
Command schemas live under `cmd/`. For a local copy, follow the part of the URL
starting with `cmd/` from this directory. Here are a few examples.

| Command                               | Schema file                                                          |
| ------------------------------------- | -------------------------------------------------------------------- |
| `sq help --json`                      | [`cmd/help/help.schema.json`](cmd/help/help.schema.json)             |
| `sq version --json`                   | [`cmd/version/version.schema.json`](cmd/version/version.schema.json) |
| `sq src --json`                       | [`cmd/src/src.schema.json`](cmd/src/src.schema.json)                 |
| `sq ls --json`                        | [`cmd/ls/ls.schema.json`](cmd/ls/ls.schema.json)                     |
| `sq ls --group --json`                | [`cmd/ls/ls--group.schema.json`](cmd/ls/ls--group.schema.json)       |
| `sq add ./sakila.db --json`           | [`cmd/add/add.schema.json`](cmd/add/add.schema.json)                 |
| `sq mv @pg prod --json`               | [`cmd/mv/mv--source.schema.json`](cmd/mv/mv--source.schema.json)     |
| `sq mv staging prod --json`           | [`cmd/mv/mv--group.schema.json`](cmd/mv/mv--group.schema.json)       |
| `sq rm @pg --json`                    | [`cmd/rm/rm.schema.json`](cmd/rm/rm.schema.json)                     |
| `sq driver ls --json`                 | [`cmd/driver/driver-ls.schema.json`][drivers]                        |
| `sq inspect @sales --json`            | [`cmd/inspect/inspect--source.schema.json`][source]                  |
| `sq inspect @sales.orders --json`     | [`cmd/inspect/inspect--table.schema.json`][table]                    |
| `sq inspect @sales --overview --json` | [`cmd/inspect/inspect--overview.schema.json`][overview]              |

The `add`, `mv` and `rm` commands above modify your configuration. To see a schema
without making changes, use `--jsonschema`, for example `sq rm @pg --jsonschema`.
A successful `sq rm --json` returns an array even for a single source.

Here `@sales` stands for a source handle and `orders` for a table or view. The catalog
also lists the other `inspect` modes. Each schema includes all the definitions it
references, so you can validate offline with just the file you need.

With no active source, `sq src --json` returns `null`. Scripts can check for that
value with `jq -e '. != null'`.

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
output mode. These schemas cover successful JSON output. Keep diagnostics on standard
error separate from the JSON you validate.

[drivers]: cmd/driver/driver-ls.schema.json
[source]: cmd/inspect/inspect--source.schema.json
[table]: cmd/inspect/inspect--table.schema.json
[overview]: cmd/inspect/inspect--overview.schema.json
