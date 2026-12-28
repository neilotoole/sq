---
title: JSON Schema
description: Find out which fields sq's JSON output contains, test filters without a database and check results in scripts.
lead: ""
draft: false
images: []
weight: 1240
toc: true
url: /docs/jsonschema
---

Many `sq` commands can print [JSON](/docs/output#json) for a script or another program to read. But
to write that script, you need to know what the JSON looks like. Which fields does it have? Which
ones can be missing? Can a value be null?

You could run the command and look at the output, but one result doesn't show you everything that's
possible. Helpfully, `sq` can also print a description of the output, called a
[JSON Schema](https://json-schema.org/overview/what-is-jsonschema). On
[supported commands](#schema-catalog), just replace `--json` with `--jsonschema`:

```shell
# Print the output
$ sq inspect @tutorial_db.actor --json

# Print the JSON Schema that describes it
$ sq inspect @tutorial_db.actor --jsonschema
```

JSON Schema is a widely used standard, so editors and other tools can read it too. (It has nothing
to do with the schemas in your database.)

Use a JSON Schema to:

- **Write a script.** [Look up the fields](#preview-a-command) that a command returns, and
  [test your script's filters](#try-an-example), without a database.
- **Upgrade `sq` safely.** [Check that the output](#validate-output) still matches what your script
  expects.
- **Edit `sq.yml` or a color theme.** [Your editor](#editor-support) can suggest names and flag
  mistakes as you type.

## How a JSON Schema helps

Suppose you're writing a script to list the indexes on each table. You try it on the `actor` table
from the [tutorial](/docs/tutorial#basics), using [`jq`](https://jqlang.github.io/jq/) to pick out
the names. It works.

```shell
$ sq inspect @tutorial_db.actor --json | jq -r '.indexes[].name'
idx_actor_last_name
```

Then the script gets to `customer_list`, and fails.

```shell
$ sq inspect @tutorial_db.customer_list --json | jq -r '.indexes[].name'
jq: error (at <stdin>:106): Cannot iterate over null (null)
```

`customer_list` is a view with no indexes, so `sq` leaves `indexes` out. The output for `actor`
couldn't tell you that. The {{< jsonschema "inspect/inspect--table" >}} for
[table metadata](/docs/inspect/table) does. Here's a shortened part of it:

```json
{
  "required": ["columns", "name", "row_count"],
  "properties": {
    "columns": {
      "description": "columns lists the columns in order.",
      "type": "array"
    },
    "indexes": {
      "description": "indexes lists the physical indexes on this table.",
      "type": "array"
    }
  }
}
```

`columns` is in the `required` list, so it's always there. `indexes` isn't, so it can be missing.
Knowing that, you'd write `.indexes[]?.name`, which skips a missing field.

The `type` says what kind of value a field holds, and whether it can be null. If a field has a
`$ref` instead, its description is in another part of the JSON Schema, under `$defs`.

## Print a command's JSON Schema {#preview-a-command}

Save the JSON Schema for table metadata to a file, to use in the examples below. It's the same for
every table, so it doesn't matter which one you name:

```shell
$ sq inspect @tutorial_db.actor --jsonschema > table.schema.json
```

With `--jsonschema`, the command itself doesn't run. `sq` checks the arguments and flags, but
doesn't read your configuration or connect to a source. So it works offline, even if you haven't
added `@tutorial_db`.

{{< alert icon="👉" >}}
JSON Schema support in `sq` is new. It needs `sq` v0.57.0 or later, and doesn't cover every command.
In particular, the results of a query don't have a JSON Schema yet. See the
[commands covered so far](#schema-catalog).
{{< /alert >}}

To see which fields of the table are always there, look at its `required` list:

```shell {output=json}
$ jq -c '.required' table.schema.json
["columns","name","row_count"]
```

Objects inside the output, such as a column or an index, have their own descriptions under `$defs`.
For example, this is the `required` list for an index:

```shell {output=json}
$ jq -c '."$defs".Index.required' table.schema.json
["columns","name","table","unique"]
```

If an object has no `required` list, any of its fields can be missing.

A command can have more than one JSON Schema, because its arguments and flags can change the output.
For example, `sq inspect` leaves out the tables if you add `--overview`:

```shell {output=json}
$ sq inspect @tutorial_db --jsonschema | jq '.properties | has("tables")'
true

$ sq inspect @tutorial_db --overview --jsonschema | jq '.properties | has("tables")'
false
```

## Test a filter on sample output {#try-an-example}

Each JSON Schema has a sample of the command's output built in, as `examples[0]`. You can use it to
work on a filter before you have a database to run the command on:

```shell
$ jq -r '.examples[0] | .columns[].name' table.schema.json
actor_id
first_name
last_name
last_update
```

When the filter does what you want, remove `.examples[0] |` from it and use it on real output:

```shell
$ sq inspect @tutorial_db.actor --json | jq -r '.columns[].name'
```

## Validate output

A validator checks JSON output against a JSON Schema. If a script depends on `sq`, save the JSON
Schema it was written for. After you upgrade `sq`, check the new output against that copy.

You can use any [validator](https://json-schema.org/tools) that supports
[JSON Schema Draft 2020-12](https://json-schema.org/draft/2020-12). This example uses the
[Sourcemeta JSON Schema CLI](https://github.com/sourcemeta/jsonschema), which you can install with
`brew install sourcemeta/apps/jsonschema` or `npm install --global @sourcemeta/jsonschema`. It
checks the output for the `actor` table against the JSON Schema that you
[saved earlier](#preview-a-command):

```shell
$ sq inspect @tutorial_db.actor --json > actor.json
$ jsonschema validate table.schema.json actor.json
```

If the output matches, the validator exits with status zero. If not, it exits with a different
status and says what's wrong. For example, this is the start of what it prints if you check the
output of `sq` v0.59.0 against the JSON Schema from v0.57.0:

```text
fail: actor.json
error: Schema validation failure
  The object value was not expected to define the property "type_params"
    at instance location "/columns/1/type_params" (line 24, column 7)
```

Here, the newer `sq` added a field, `type_params`, which most scripts can ignore. So a failure
doesn't always mean that your script is broken. Nor does a pass prove that it works: the output for
`customer_list` passes too, but it breaks the [script above](#how-a-json-schema-helps).

So look at what changed, and run your script on the new output. When it works, save the new JSON
Schema.

## Revisions and compatibility

When you upgrade `sq`, check whether the JSON Schemas changed. They're published together as a
numbered revision, and this command prints the one that your version uses:

```shell
$ sq version --json | jq -r '.jsonschema.revision'
rev4
```

If the revision is the same as before the upgrade, so are the JSON Schemas. If it's different, check
the fields that your script uses. For `sq inspect`, the [output changelog](/docs/inspect/changelog)
lists what changed and how to update a script. It also covers changes that a JSON Schema can't show,
such as how drivers quote SQL defaults.

A published revision never changes, so you can rely on its URLs in a script. The
[revision history](/jsonschema/revisions.json) shows which release introduced each revision, and
links to an archive of its JSON Schemas for offline use.

## Structured errors

A command's JSON Schema describes a successful result. To get errors as JSON too, use
`--error.format=json`. `sq` prints them to stderr and exits with a non-zero status.

```shell {output=json}
$ sq inspect @missing --json --error.format=json
{
  "error": "unknown source @missing"
}
```

All commands share one [JSON Schema for errors](/docs/cmd/jsonschema-error), which you can print
with `sq jsonschema error`. A mistake in the flags themselves can still produce a plain text error.

## Editor support

<span id="configuration-files"></span><span id="theme-files"></span>An editor that supports JSON
Schema can suggest names and flag mistakes as you type. This works for two kinds of YAML file:

- **Configuration:** when you edit [`sq.yml`](/docs/config), or use
  [`sq config edit`](/docs/cmd/config-edit), your editor can check the options. For example, it can
  tell you that `conn.max-open` must be an integer, or that `driver.csv.delim` doesn't apply to a
  Postgres source. See [`sq jsonschema config`](/docs/cmd/jsonschema-config).
- **Color themes:** when you [write a theme](/docs/config/themes#customizing-a-theme), your editor
  can suggest element names and flag invalid colors. See
  [`sq jsonschema theme`](/docs/cmd/jsonschema-theme).

A comment at the top of the file tells the editor where to find the JSON Schema. `sq` adds the
comment when it saves `sq.yml`, and to themes that you create in
[`sq config theme browse`](/docs/cmd/config-theme-browse). For the editor versions that you need,
see [Suggestions in your editor](/docs/config/themes#suggestions-in-your-editor). To work offline,
you can save a local copy of the JSON Schema for
[`sq.yml`](/docs/cmd/jsonschema-config#use-the-schema-offline) or for
[themes](/docs/cmd/jsonschema-theme#use-the-schema-offline).

## Supported commands {#schema-catalog}

{{< jsonschema-catalog
"sq inspect @src" "sq inspect @src.table" "sq ls" "sq src"
"sq driver ls" "sq config ls" "sq version" >}}
