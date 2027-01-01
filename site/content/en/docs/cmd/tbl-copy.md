---
title: "sq tbl copy"
description: "Make a copy of a table"
group: tables
draft: false
images: []
menu:
  docs:
    parent: "cmd"
toc: true
url: /docs/cmd/tbl-copy
---

`sq tbl copy` copies a table within the same database, including its data by default. It uses the
database's own table copy functionality, so it can't copy a table from one database to another. It
doesn't support [Cassandra](/docs/drivers/cassandra#writes). The
[tutorial](/docs/tutorial#insert--modify) shows it in use.

## JSON output

Use `--json` (`-j`) for the result as JSON:

```shell {output=json}
$ sq tbl copy @demo.actor @demo.actor_copy --json
{
  "target": "@demo",
  "from_table": "actor",
  "to_table": "actor_copy",
  "data_copied": true,
  "rows_affected": 200
}
```

`target` is the handle of the source that has both tables. With `--data=false`, `data_copied` is
`false` and `rows_affected` is `null`. `rows_affected` is also `null` if the database can't report
a count.

To print the {{< jsonschema "tbl/tbl-copy" >}} without copying anything, run
`sq tbl copy @demo.actor --jsonschema`.

## Reference

{{< readfile file="tbl-copy.help.txt" code="true" lang="text" >}}
