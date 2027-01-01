---
title: "sq tbl truncate"
description: "Truncate one or more tables"
group: tables
draft: false
images: []
menu:
  docs:
    parent: "cmd"
toc: true
url: /docs/cmd/tbl-truncate
---

`sq tbl truncate` truncates one or more tables. It applies only to SQL sources, other than
[Cassandra](/docs/drivers/cassandra#writes). The [tutorial](/docs/tutorial#insert--modify) shows it
in use.

## JSON output

Use `--json` (`-j`) for the result as JSON. It's an array with an item for each table, even if
there's only one:

```json
$ sq tbl truncate @demo.actor_copy @demo.film_copy --json
[
  {
    "target": "@demo",
    "table": "actor_copy",
    "rows_affected": 200
  },
  {
    "target": "@demo",
    "table": "film_copy",
    "rows_affected": 1000
  }
]
```

`target` is the source's handle. `rows_affected` is `null` if the database can't report a count.

If a table can't be truncated, `sq` stops there and exits with an error. The output still lists the
tables that it truncated before that one. If there are none, it prints no JSON. The table that
failed isn't listed, but it may already be empty: on SQL Server and rqlite, `sq` deletes the rows
first, and then resets the table's ID counter, which can fail.

To print the {{< jsonschema "tbl/tbl-truncate" >}} without truncating anything, run
`sq tbl truncate @demo.actor --jsonschema`.

## Reference

{{< readfile file="tbl-truncate.help.txt" code="true" lang="text" >}}
