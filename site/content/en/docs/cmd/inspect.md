---
title: "sq inspect"
description: "Inspect data source schema and stats"
group: query
draft: false
images: []
menu:
  docs:
    parent: "cmd"
toc: true
url: /docs/cmd/inspect
---

`sq inspect` shows metadata for a data source, table or view. With no argument, it
inspects piped input if present, otherwise the active source. See the
[inspect guide](/docs/inspect) for examples and details about each field.

## JSON output

Add `--json` to a command below to get the data, or `--jsonschema` to get its
[JSON Schema](/docs/jsonschema). The target and flags select one of six
output structures. If you parse the results in a script, check the
[inspect output changelog](/docs/inspect/changelog) before upgrading.

| Command                        | JSON result                                            | JSON Schema                                    |
| ------------------------------ | ------------------------------------------------------ | ---------------------------------------------- |
| `sq inspect @sales`            | [Source](/docs/inspect/source) with tables and views   | {{< jsonschema "inspect/inspect--source" >}}   |
| `sq inspect @sales.orders`     | [Table or view](/docs/inspect/table) with columns      | {{< jsonschema "inspect/inspect--table" >}}    |
| `sq inspect @sales --overview` | Source details without the table list                  | {{< jsonschema "inspect/inspect--overview" >}} |
| `sq inspect @sales --dbprops`  | Object of [database properties](/docs/inspect/dbprops) | {{< jsonschema "inspect/inspect--dbprops" >}}  |
| `sq inspect @sales --catalogs` | Array of [catalogs](/docs/inspect/catalogs)            | {{< jsonschema "inspect/inspect--catalogs" >}} |
| `sq inspect @sales --schemata` | Array of [database schemas](/docs/inspect/schemata)    | {{< jsonschema "inspect/inspect--schemata" >}} |

To see the database version and settings together without per-table details, run
`sq inspect @sales --overview -v --json`. In JSON and YAML, `-v` (`--verbose`) adds
[`db_properties`](/docs/inspect/source#source-db_properties) to the source or overview
when the driver provides properties. Both JSON Schemas mark this field as optional.
On SQLite and rqlite, the properties can include a list of tables and views in
`db_properties.table_list`.

The JSON Schema preview works offline, even if `@sales` doesn't exist. It skips reading `stdin`,
resolving credentials and connecting to the source. For example, save the JSON Schema for
table metadata without color and use [jq](https://jqlang.github.io/jq/) to list the required
fields.

```shell
$ sq inspect @sales.orders --jsonschema -M > table.schema.json
$ jq '.required' table.schema.json
```

## Verbose output

In the default text output, `--verbose` (`-v`) adds the details of each column:

```shell
$ sq inspect @sakila/pg.actor -v
NAME   TYPE   ROWS  COLS  NAME         TYPE                         PK  AUTO  FK  INDEXES              UNIQUE
actor  table  200   4     actor_id     integer                      pk
                          first_name   character varying(45)
                          last_name    character varying(45)                      idx_actor_last_name
                          last_update  timestamp without time zone
```

## Reference

{{< readfile file="inspect.help.txt" code="true" lang="text" >}}
