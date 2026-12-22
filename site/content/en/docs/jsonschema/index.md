---
title: JSON Schema
description: Preview JSON output, find examples and validate command results with JSON Schema.
lead: ""
draft: false
images: []
weight: 1047
toc: true
url: /docs/jsonschema
---

Suppose you're writing a script that uses [`sq inspect`](/docs/cmd/inspect#json-output)
to document every table in a database. In the [JSON output](/docs/output#json) for
the first table, you see a list of columns and a comment about the table.
Can your script count on both fields being there for every table?

## What is JSON Schema?

[JSON Schema](https://json-schema.org/overview/what-is-jsonschema) is a standard for
describing the structure of JSON data. A schema is itself a JSON document. It tells
you which fields are required, which are optional and what values each can hold.

Your script reads [table metadata](/docs/inspect/table). The
{{< jsonschema "inspect/inspect--table" >}} for that output shows that you can count on
`columns`, but not on `comment`.

- `columns` is a required array. Your script can loop over it even when it's empty.
- `comment` is an optional string. If the table has no comment, `sq` leaves the field out.

You can also [try a filter](#try-an-example) on the sample output included in each
schema, even without a database connection. Once your script is running, you can
[validate the output](#validate-output) it receives against the same schema.

Browse the [schema catalog](#schema-catalog) or get a schema directly from `sq`.

## Preview a command

On supported commands, replace `--json` with `--jsonschema` to print the schema instead
of the output. **The command itself doesn't run.**

For example, here's how to save the schema for the JSON you'd get by inspecting the
`actor` table from the [tutorial](/docs/tutorial#basics).

```sh
sq inspect @tutorial_db.actor --jsonschema -M > table.schema.json
```

This works offline, even if `@tutorial_db` doesn't exist. A preview checks the arguments and
flags without reading your configuration, resolving credentials or connecting to a source.
You can even preview [`sq rm`](/docs/cmd/rm) without removing anything.
The `-M` flag disables color so you can save the schema as plain JSON.

The arguments and flags determine which schema you get. With `@tutorial_db` alone, the
schema covers the source and its tables and views. Add `--overview` for the summary.

```sh
sq inspect @tutorial_db --jsonschema
sq inspect @tutorial_db --overview --jsonschema
```

## Try an example

Each schema contains a sample response in `examples[0]`. Use
[jq](https://jqlang.github.io/jq/) to check the required fields in the table schema
you saved and try extracting the column names.

```sh
jq '.required' table.schema.json
jq -r '.examples[0].columns[].name' table.schema.json
```

The first command shows that `columns`, `name` and `row_count` are always present.
The second prints the column names from the built-in example.

```text
actor_id
first_name
last_name
last_update
```

Once you've [added the tutorial database](/docs/tutorial#basics), apply the same filter
to the [JSON output](/docs/output#json) directly, dropping the `.examples[0]` prefix.

```sh
sq inspect @tutorial_db.actor --json -M | jq -r '.columns[].name'
```

## Discover supported commands

[`sq help --json`](/docs/cmd/help#machine-readable-help) lists the commands, arguments
and flags available in your installed version of `sq`. Commands with a `modes` entry
support `--jsonschema`. This filter lists their names.

```sh
sq help --json | jq -r '.commands | to_entries[] | select(.value.modes) | .key'
```

For a specific command, each entry under `modes` gives the schema URL and any argument
or flag that selects that output. For instance, look up the schema for a table.

```sh
sq help inspect --json | jq '.commands.inspect.modes'
sq help inspect --json | jq -r '.commands.inspect.modes.table.jsonschema'
```

## Validate output

A validator checks a JSON document against a schema. This example uses the
[Sourcemeta JSON Schema CLI](https://github.com/sourcemeta/jsonschema) to check
the list of installed drivers. You can try it without configuring a source.

```sh
sq driver ls --jsonschema -M > drivers.schema.json
sq driver ls --json -M > drivers.json
jsonschema validate drivers.schema.json drivers.json
```

The validator exits with status zero if the list matches the schema. You can also use
any [validator](https://json-schema.org/tools) that supports
[JSON Schema Draft 2020-12](https://json-schema.org/draft/2020-12).

## Theme files

When you [write a theme](/docs/config/themes#customizing-a-theme), your editor can suggest
element names and flag invalid colors. Use [`sq jsonschema theme`](/docs/cmd/jsonschema-theme)
to save the schema for the YAML file. To inspect the JSON that describes a resolved theme,
ask [`sq config theme show`](/docs/cmd/config-theme-show#json-output) for its output schema.

```sh
sq jsonschema theme -M > theme.schema.json
sq config theme show --jsonschema -M > theme-show.schema.json
```

## Structured errors

A command's schema describes a successful result on stdout. To request JSON errors
on stderr, use `--error.format=json`. Check the exit status and capture the two streams
separately. An error early in flag parsing can still produce plain text.

All commands share one [error schema](/docs/cmd/jsonschema-error). You can print it
or try a filter on an example error.

```sh
sq jsonschema error -M > error.schema.json
jq -r '.examples[0].error' error.schema.json
```

## Revisions and compatibility

Use [`sq version -v`](/docs/cmd/version#json-schema-revision) to find the **JSON Schema
revision** and **JSON Schema catalog** for your installation. In a script, read the
same information as JSON.

```sh
sq version --json | jq '.jsonschema'
```

Several releases can share a revision. The first, `rev1`, shipped with `sq` v0.57.0.
Published revisions are immutable, so you can pin a schema URL in a script. When you
upgrade `sq`, compare the revision and check any changes to the fields your script uses.

The [inspect output changelog](/docs/inspect/changelog) pairs the schema comparison with
examples of changes a schema can't show, such as how drivers quote SQL defaults.

The [revision history](/jsonschema/revisions.json) lists the first release of each
revision and links to the complete archives for offline use.

## Schema catalog

The links below open the schemas for this version of the documentation. If you're
using a different version of `sq`, run the preview commands to get its schemas.

{{< jsonschema-catalog >}}
