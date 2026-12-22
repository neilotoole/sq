---
title: Overview
description: Introduction to sq
lead: ""
draft: false
images: []
weight: 1010
toc: true
url: /docs/overview
---

`sq` is the missing tool for wrangling data. A swiss-army knife for data.

`sq` gives you a [jq](https://jqlang.github.io/jq/)-style syntax to query, join, migrate and export
data from databases and files. For trickier work, you can fall back to actual SQL. It works with
Postgres, SQLite, SQL Server, MySQL, ClickHouse, Oracle, Databricks, Excel, CSV and more.

In essence, `sq` treats every data source as if it were a SQL database. It also has handy commands
such as `inspect`, `ping` and `tbl copy`.

## Key Concepts

- `sq` is the command-line utility itself.
- A _source_ is a specific data source such as a database instance, or Excel or CSV file etc.
  Each source has a:
  - `driver`: such as [`postgres`](/docs/drivers/postgres),
    [`sqlserver`](/docs/drivers/sqlserver),
    [`oracle`](/docs/drivers/oracle), [`clickhouse`](/docs/drivers/clickhouse),
    [`databricks`](/docs/drivers/databricks),
    [`csv`](/docs/drivers/csv), or [`xlsx`](/docs/drivers/xlsx).
  - `location`: URI or filepath of the source, such as `postgres://sakila:****@localhost/sakila`
    or `/Users/neilotoole/sq/xl_demo.xlsx`.
  - `handle`: this is how `sq` refers to that particular _source_, e.g. `@sakila_pg`,
    `@prod/customer` or `@xl_demo`. The handle must begin with `@`.
- [Active Source](/docs/concepts/#active-source) is the default source upon which `sq` acts
  if no other source is specified.
- [`sq inspect`](/docs/cmd/inspect) returns _metadata_ about your source, such as table names
  or number of rows.

Read more in [Concepts](/docs/concepts).

## Quick start

1. [Install](/docs/install) `sq`.
1. (Optional) If you use an AI coding assistant, add the [Agent skill](/docs/agent-skills)
   so it can look up query syntax on sq.io and flags with `sq help COMMAND flags`.
1. [Add](/docs/cmd/add/) a data source. We'll download and use a sample SQLite database file.

   ```shell
   # Download the sample db
   $ wget https://sq.io/testdata/sakila.db

   # Add the source
   $ sq add ./sakila.db --handle @demo
   @demo  sqlite3  sakila.db
   ```

1. Inspect the source:

   ```shell
   $ sq inspect @demo
   SOURCE  DRIVER   NAME       FQ NAME         SIZE   TABLES  VIEWS  LOCATION
   @demo   sqlite3  sakila.db  sakila.db.main  5.9MB  16      7      sqlite3:///Users/neilotoole/work/sq/sq/sakila.db

   NAME                    TYPE   ROWS   COLS
   actor                   table  200    actor_id, first_name, last_name, last_update
   address                 table  603    address_id, address, address2, district, city_id, postal_code, phone, last_update
   category                table  16     category_id, name, last_update
   [...]
   ```

1. Run a query, getting the first three rows of the `actor` table:

   ```shell
   $ sq '@demo.actor | .[0:3]'
   actor_id  first_name  last_name  last_update
   1         PENELOPE    GUINESS    2006-02-15T04:34:33Z
   2         NICK        WAHLBERG   2006-02-15T04:34:33Z
   3         ED          CHASE      2006-02-15T04:34:33Z
   ```

1. Run the query again, but output in a different format:

   ```shell
   $ sq '@demo.actor | .[0:3]' --jsonl
   {"actor_id": 1, "first_name": "PENELOPE", "last_name": "GUINESS", "last_update": "2006-02-15T04:34:33Z"}
   {"actor_id": 2, "first_name": "NICK", "last_name": "WAHLBERG", "last_update": "2006-02-15T04:34:33Z"}
   {"actor_id": 3, "first_name": "ED", "last_name": "CHASE", "last_update": "2006-02-15T04:34:33Z"}
   ```

Next, read the [tutorial](/docs/tutorial).

## Commands

Use [`sq help`](/docs/cmd/help) to find a command or see a few examples.
The [command reference](/docs/cmd/) covers each command in detail.

{{< readfile file="cmd/sq-overview.help.txt" code="true" lang="text" >}}

## Issues

File any bug reports or other issues in the
[sq issue tracker](https://github.com/neilotoole/sq/issues).
When filing a bug report, submit a [log file](/docs/config#logging).

To contribute a fix or a feature, see the
[contributing guide](https://github.com/neilotoole/sq/blob/master/CONTRIBUTING.md).

## Config

`sq` is highly configurable. See the [config](/docs/config) section.

### Logging

By default, `sq` logging is disabled. See the [logging](/docs/config#logging) section
to learn how to enable logging.
