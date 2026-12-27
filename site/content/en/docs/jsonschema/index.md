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

`sq` can print [JSON](/docs/output#json) for other programs to read.
[JSON Schema](https://json-schema.org/overview/what-is-jsonschema) is a widely used standard for
describing that JSON: which fields are always there, which can be missing and what values each
can hold. It has nothing to do with the schemas in your database.

`sq` includes JSON Schemas for many of its commands. You don't need them to query data or read
results in your terminal. They help when you want to:

- **Write a script that reads the JSON.** [Look up the fields](#preview-a-command) a command
  returns and [test a filter](#try-an-example), all without a database.
- **Catch changes when you upgrade.** [Validate the output](#validate-output) that your script
  depends on, and [compare revisions](#revisions-and-compatibility).
- **Edit `sq.yml`.** [Check settings](#configuration-files) for a particular driver.
- **Write a color theme.** [Get suggestions](#theme-files) in your editor as you type.

{{< alert icon="👉" >}}
JSON Schema support in `sq` is new, and doesn't cover every command. In particular, the results of a
query don't have a JSON Schema yet. See the [commands covered so far](#schema-catalog).
{{< /alert >}}

## How a JSON Schema helps

Suppose you're writing a script to list the indexes on each table. You try it on the `actor`
table from the [tutorial](/docs/tutorial#basics), using [`jq`](https://jqlang.github.io/jq/)
to pick out the names. It works.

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
[table metadata](/docs/inspect/table) does: `columns` is required, but `indexes` is optional.
Knowing that, you'd write `.indexes[]?.name`, which skips a missing field.

## Print a command's JSON Schema {#preview-a-command}

On [supported commands](#schema-catalog), replace `--json` with `--jsonschema` to print the JSON
Schema instead of the output.

{{< alert icon="👉" >}}
**The command itself doesn't run.** `sq` only checks its arguments and flags, then prints the
JSON Schema.
{{< /alert >}}

```shell
$ sq inspect @tutorial_db.actor --jsonschema > table.schema.json
```

This works offline, even if you haven't added `@tutorial_db`, because `sq` doesn't read your
configuration or connect to a source.

The `required` list names the fields that are always present. Any other field can be missing.
This is the list for the table itself:

```shell
$ jq -c '.required' table.schema.json
["columns","name","row_count"]
```

Each object inside the output, such as a column or an index, has its own `required` list.
You'll find those under `$defs`. For example, this is the list for an index:

```shell
$ jq -c '."$defs".Index.required' table.schema.json
["columns","name","table","unique"]
```

The arguments and flags determine which JSON Schema you get. These two describe the output
for the whole source and for its overview.

```shell
$ sq inspect @tutorial_db --jsonschema
$ sq inspect @tutorial_db --overview --jsonschema
```

## Try an example

Each JSON Schema includes a sample result in `examples[0]`, so you can work on a filter
before you have a database to run it on.

```shell
$ jq -r '.examples[0].columns[].name' table.schema.json
actor_id
first_name
last_name
last_update
```

When the filter does what you want, drop the `.examples[0]` prefix and use it on real output.

```shell
$ sq inspect @tutorial_db.actor --json | jq -r '.columns[].name'
```

## Validate output

A validator checks JSON output against a JSON Schema. If a script depends on `sq`, save the
JSON Schema it was written for. After you upgrade `sq`, check the new output against that copy.

This example uses the [Sourcemeta JSON Schema CLI](https://github.com/sourcemeta/jsonschema), which
you can install with `brew install sourcemeta/apps/jsonschema` or
`npm install --global @sourcemeta/jsonschema`. It checks the output for the `actor` table
against the JSON Schema that you [saved earlier](#preview-a-command).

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
doesn't always mean that your script is broken. Look at what changed, then save the new JSON Schema.

You can use any [validator](https://json-schema.org/tools) that supports
[JSON Schema Draft 2020-12](https://json-schema.org/draft/2020-12).

## Configuration files

When you edit [`sq.yml`](/docs/config) or use [`sq config edit`](/docs/cmd/config-edit),
your editor can suggest option names and flag invalid settings. For example, it can tell
you that `conn.max-open` expects an integer or that `driver.csv.delim` doesn't apply to
a Postgres source. The first comment in the file tells the editor which schema to use.

See [`sq jsonschema config`](/docs/cmd/jsonschema-config) for the three editing workflows
and how to save the schema locally.

## Theme files

When you [write a color theme](/docs/config/themes#customizing-a-theme), your editor can suggest
element names and flag invalid colors. Themes that you create in
[`sq config theme browse`](/docs/cmd/config-theme-browse) already link to the JSON Schema for
themes. See [editor support](/docs/config/themes#suggestions-in-your-editor) for the YAML
language server version you need.

To work offline, [save a local copy](/docs/cmd/jsonschema-theme#use-the-schema-offline).

## Structured errors

A command's JSON Schema describes a successful result. To get errors as JSON too, use
`--error.format=json`. `sq` prints them to stderr and exits with a non-zero status.

```shell
$ sq inspect @missing --json --error.format=json
{
  "error": "unknown source @missing"
}
```

All commands share one [JSON Schema for errors](/docs/cmd/jsonschema-error), which you can print
with `sq jsonschema error`. A mistake in the flags themselves can still produce a plain text error.

## Revisions and compatibility

When you upgrade `sq`, check whether the JSON Schemas changed. They're published together as a
numbered revision, and this command prints the one that your version uses:

```shell
$ sq version --json | jq -r '.jsonschema.revision'
rev4
```

If the revision is the same as before the upgrade, so are the JSON Schemas. If it's different, check
the fields that your script uses. For `sq inspect`, the
[output changelog](/docs/inspect/changelog) lists what changed and how to update a script. It also
covers changes that a JSON Schema can't show, such as how drivers quote SQL defaults.

A published revision never changes, so you can rely on its URLs in a script. The
[revision history](/jsonschema/revisions.json) shows which release introduced each revision, and
links to an archive of its JSON Schemas for offline use.

## JSON Schema catalog {#schema-catalog}

The links below open the JSON Schemas for the latest version of `sq`. If you're using a different
version, run the commands instead. To list the commands that your version supports, use
[`sq help --json`](/docs/cmd/help#finding-an-output-schema).

{{< jsonschema-catalog >}}
