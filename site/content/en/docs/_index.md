---
title: Overview
linkTitle: Docs
description: What sq is, what it can do and where to start
lead: ""
draft: false
images: []
weight: 1010
toc: true
url: /docs
docs_navigation: true
card_list: false
---

`sq` is the missing tool for wrangling data. It gives you one way to query, join, convert and
compare data, whether it's in a database or in a file such as CSV, JSON or Excel.

You can write queries in a short syntax inspired by [jq](https://jqlang.github.io/jq/), or use SQL.
`sq` works with Postgres, MySQL, SQLite, SQL Server, DuckDB, ClickHouse, Oracle, Databricks,
BigQuery, Cassandra and [more](/docs/drivers).

If you're new to `sq`, [install it](/docs/install), then follow the [tutorial](/docs/tutorial).

## What it looks like

In these examples, names such as `@sakila` are _handles_. A handle is the name you give to a data
[source](/docs/source), such as a database or a file, when you add it to `sq`.

### Query a file

Get two columns and three rows from a CSV file:

```shell
$ sq '.data | .first_name, .last_name | .[0:3]' < actor.csv
first_name  last_name
PENELOPE    GUINESS
NICK        WAHLBERG
ED          CHASE
```

Add a flag to change the [output format](/docs/output), such as `--json`, `--xlsx` or `--markdown`.

### Join a database to a file

The actors are in a database, and the film titles are in a CSV file:

```shell
$ sq '@sakila.actor
  | join(.film_actor, .actor_id)
  | join(@films.data, .film_id)
  | .first_name, .last_name, .title
  | .[0:3]'
first_name  last_name  title
PENELOPE    GUINESS    ACADEMY DINOSAUR
PENELOPE    GUINESS    ANACONDA CONFESSIONS
PENELOPE    GUINESS    ANGELS LIFE
```

### Import a spreadsheet

Copy the `address` sheet of an Excel workbook to a new database table:

```shell
$ sq @excel.address --insert @sakila.offices
2 rows inserted into @sakila.offices
```

### Compare two databases

See how the `category` table differs between two databases:

```shell
$ sq diff @prod.category @staging.category --data
--- @prod.category
+++ @staging.category
@@ -1,6 +1,6 @@
 1  Action       2006-02-15T04:46:27Z
 2  Animation    2006-02-15T04:46:27Z
-3  Children     2006-02-15T04:46:27Z
+3  Kids         2026-12-22T14:57:21Z
 4  Classics     2006-02-15T04:46:27Z
[...]
```

## What you can do

| Task                                                    | Read more                                                                                               |
| ------------------------------------------------------- | ------------------------------------------------------------------------------------------------------- |
| Connect to databases, and add files                     | [Sources](/docs/source), [Drivers](/docs/drivers)                                                       |
| Query and join data                                     | [Query Guide](/docs/query)                                                                              |
| See a database's tables, columns and keys, or a diagram | [Inspect Guide](/docs/inspect)                                                                          |
| Convert data to JSON, CSV, Excel, Markdown and more     | [Output](/docs/output)                                                                                  |
| Write query results to a database table                 | [Insert](/docs/output#insert)                                                                           |
| Compare tables or whole databases                       | [Diff](/docs/diff)                                                                                      |
| Copy, empty or drop tables                              | [`sq tbl copy`](/docs/cmd/tbl-copy), [`truncate`](/docs/cmd/tbl-truncate), [`drop`](/docs/cmd/tbl-drop) |
| Keep passwords in your operating system's keyring       | [Secrets](/docs/secrets)                                                                                |
| Teach an AI coding assistant to use `sq`                | [Agent Skills](/docs/agent-skills)                                                                      |

## Find your way around

- To learn by doing, follow the [tutorial](/docs/tutorial).
- To understand the terms, such as _source_, _handle_ and _driver_, read [concepts](/docs/concepts).
- To solve a specific problem, look in the [cookbook](/docs/cookbook).
- To look up a command, use `sq help`, or see the [command reference](/docs/cmd).
- To change how `sq` behaves, see [config](/docs/config).

## Issues and contributing {#issues}

If you find a bug or want to suggest something, open an issue in the
[issue tracker](https://github.com/neilotoole/sq/issues). For a bug, include a
[log file](/docs/config#logging) if you can.

To contribute a fix or a feature, see the
[contributing guide](https://github.com/neilotoole/sq/blob/master/CONTRIBUTING.md).
