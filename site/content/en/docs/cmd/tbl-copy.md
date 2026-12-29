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

## Reference

{{< readfile file="tbl-copy.help.txt" code="true" lang="text" >}}
