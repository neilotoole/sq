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

### Query a file

Get two columns and three rows from a CSV file, without any setup:

```shell
$ sq '.data | .first_name, .last_name | .[0:3]' < actor.csv
first_name  last_name
PENELOPE    GUINESS
NICK        WAHLBERG
ED          CHASE
```

Add a flag to change the [output format](/docs/output), such as `--json`, `--xlsx` or `--markdown`.

### Add a source

A [source](/docs/source) is a database or file that `sq` knows by name. Adding one saves its
location, and doesn't copy or change your data:

```shell
$ sq add ./sakila.db --handle @sakila_db
@sakila_db  sqlite3  sakila.db

$ sq add ./film.csv
@film  csv  film.csv
```

`@sakila_db` and `@film` are _handles_, the names you use for these sources in other commands. If
you don't choose a handle, `sq` makes one from the file name, as it did for `@film`. If you have a
lot of sources, you can organize them into [groups](/docs/source#groups).

The first source you add becomes the active source, which `sq` uses if you don't name one.

### Query with SQL

If you prefer SQL, use [`sq sql`](/docs/cmd/sql). This counts the films with each rating in the
active source, `@sakila_db`:

```shell
$ sq sql 'SELECT rating, COUNT(*) AS films FROM film GROUP BY rating ORDER BY films DESC'
rating  films
PG-13   223
NC-17   210
R       195
PG      194
G       178
```

### Join a database to a file

The actors are in the database, and the film titles are in the CSV file:

```shell
$ sq '@sakila_db.actor
  | join(.film_actor, .actor_id)
  | join(@film.data, .film_id)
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
$ sq @excel.address --insert @sakila_db.offices
603 rows inserted into @sakila_db.offices
```

### Compare two databases

See how the `category` table differs between two databases:

```shell {output=diff}
$ sq diff @prod.category @staging.category --data
--- @prod.category
+++ @staging.category
@@ -1,6 +1,6 @@
 1  Action       2006-02-15T04:46:27Z
 2  Animation    2006-02-15T04:46:27Z
-3  Children     2006-02-15T04:46:27Z
+3  Kids         2026-12-27T16:47:18Z
 4  Classics     2006-02-15T04:46:27Z
 5  Comedy       2006-02-15T04:46:27Z
 6  Documentary  2006-02-15T04:46:27Z
```

## What you can do

| Task                                                    | Read more                                                                                               |
| ------------------------------------------------------- | ------------------------------------------------------------------------------------------------------- |
| Connect to databases, and add files                     | [Sources](/docs/source), [Drivers](/docs/drivers)                                                       |
| Query and join data                                     | [Query Guide](/docs/query)                                                                              |
| See a database's tables, columns and keys, or a diagram | [Inspect Guide](/docs/inspect)                                                                          |
| Browse sources, tables and rows in the terminal (beta)  | [`sq explore`](/docs/cmd/explore)                                                                       |
| Convert data to JSON, CSV, Excel, Markdown and more     | [Output](/docs/output)                                                                                  |
| Write query results to a database table                 | [Insert](/docs/output#insert)                                                                           |
| Compare tables or whole databases                       | [Diff](/docs/diff)                                                                                      |
| Copy, empty or drop tables                              | [`sq tbl copy`](/docs/cmd/tbl-copy), [`truncate`](/docs/cmd/tbl-truncate), [`drop`](/docs/cmd/tbl-drop) |
| Keep passwords in your operating system's keyring       | [Secrets](/docs/secrets)                                                                                |
| Change the colors of the output                         | [Themes](/docs/config/themes)                                                                           |
| Validate `sq`'s JSON output in your own tools           | [JSON Schema](/docs/jsonschema)                                                                         |
| Handle errors in a script                               | [Errors](/docs/errors)                                                                                  |
| Teach an AI coding assistant to use `sq`                | [Agent Skills](/docs/agent-skills)                                                                      |

## Find your way around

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
