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
JSON Schema support in `sq` is new. See the [commands covered so far](#schema-catalog), and
expect the list to grow.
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

## Preview a command

On supported commands, replace `--json` with `--jsonschema` to print the JSON Schema
instead of the output.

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

```shell
$ jq -c '.required' table.schema.json
["columns","name","row_count"]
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

This example checks the list of drivers with the
[Sourcemeta JSON Schema CLI](https://github.com/sourcemeta/jsonschema). It doesn't need a source.

```shell
# Save the JSON Schema once
$ sq driver ls --jsonschema > drivers.schema.json

# Check the output, for example in a CI job
$ sq driver ls --json > drivers.json
$ jsonschema validate drivers.schema.json drivers.json
```

The validator exits with status zero if the output matches. A failure can also mean that a
newer `sq` added a field, so check what changed before you edit your script.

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

## Discover supported commands

The [catalog](#schema-catalog) below lists every JSON Schema. To list the supported commands in
your installed version, read [`sq help --json`](/docs/cmd/help#machine-readable-help). Commands with
a `modes` entry support `--jsonschema`.

```shell
$ sq help --json | jq -r '.commands | to_entries[] | select(.value.modes) | .key'
```

Each entry under `modes` gives the JSON Schema's URL and any argument or flag that selects
that output.

```shell
$ sq help inspect --json | jq '.commands.inspect.modes'
```

## Revisions and compatibility

The JSON Schemas are published together as a numbered revision. The first, `rev1`, shipped with
`sq` v0.57.0. A published revision never changes, so you can rely on its URLs in a script.
Several releases can share a revision. A patch release can introduce a new revision, too.

To find the revision for your installation, use
[`sq version -v`](/docs/cmd/version#json-schema-revision), or read it as JSON.

```shell
$ sq version --json | jq '.jsonschema'
```

If the revision changes when you upgrade `sq`, check the fields that your script uses. For
`sq inspect`, the [output changelog](/docs/inspect/changelog) lists what changed and how to
update a script. It also covers changes that a JSON Schema can't show, such as how drivers
quote SQL defaults.

The [revision history](/jsonschema/revisions.json) lists the first release of each
revision and links to the complete archives for offline use.

## JSON Schema catalog {#schema-catalog}

The links below open the JSON Schemas for this version of the documentation. If you're
using a different version of `sq`, run the preview commands instead.

{{< jsonschema-catalog >}}
