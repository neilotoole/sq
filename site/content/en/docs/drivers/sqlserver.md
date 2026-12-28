---
title: "SQL Server"
description: "SQL Server"
draft: false
images: []
weight: 4030
toc: true
url: /docs/drivers/sqlserver
aliases:
  - /docs/driver/sql-server
  - /docs/drivers/sql-server
---

The `sq` SQL Server driver implements connectivity for
Microsoft [SQL Server](https://www.microsoft.com/en-us/sql-server).
The driver implements all optional driver features.

## Add source

Use [`sq add`](/docs/cmd/add) to add a source. The location argument should
start with `sqlserver://`. For example:

```shell
sq add 'sqlserver://sakila:p_ssW0rd@localhost?database=sakila' --handle @sakila/ms
```

`--handle` is optional. Without it, `sq` [makes a handle](/docs/cmd/add) from the database name, such
as `@sakila`.

## Notes

### Active schema & catalog

SQL Server supports the concepts of [schema and catalog](/docs/concepts/#schema--catalog).

When executing a `sq` query, you can use `--src.schema` to specify the active schema
(or catalog.schema).

```shell
$ sq src
@sakila/ms

$ sq --src.schema=INFORMATION_SCHEMA '.TABLES'
TABLE_CATALOG  TABLE_SCHEMA          TABLE_NAME              TABLE_TYPE
sakila         dbo                   rental                  BASE TABLE
sakila         dbo                   customer_list           VIEW
sakila         dbo                   film_list               VIEW
# output truncated ^^
```

When `--src.schema` is provided, `sq` explicitly renders the schema name in the generated SQL query.
So, the query above would be rendered to:

```sql
SELECT * FROM "INFORMATION_SCHEMA"."TABLES"
```

When `--src.schema` is not provided, `sq` doesn't explicitly render a schema
name in the SQL query. The following two queries return the same results,
but are rendered differently:

```sql
-- $ sq '.actor'
SELECT * FROM "actor"

-- $ sq --src.schema=dbo '.actor'
SELECT * FROM "dbo"."actor"
```

When inspecting a single table, `sq inspect` looks in the selected schema. Without an override,
SQL Server resolves the name in the user's default schema first, then in `dbo`. This determines
which table `sq` describes when two schemas contain a table with the same name.

#### Native SQL and the default schema

For databases such as [Postgres](/docs/drivers/postgres), `sq` implements `--src.schema` by setting
the connection's default schema, as well as adding the schema name to the SQL. On SQL Server, the
default schema is a property of the DB user, and [can't be set per connection](https://stackoverflow.com/questions/48506918/is-it-possible-to-change-the-default-schema).

The [SLQ](/docs/concepts#slq) builtin `schema()` returns the schema you set, but SQL Server itself
still uses the user's default schema:

```shell
$ sq -H --src.schema=INFORMATION_SCHEMA 'schema()'
INFORMATION_SCHEMA

$ sq sql -H --src.schema=INFORMATION_SCHEMA 'SELECT SCHEMA_NAME()'
dbo
```

So in native SQL, a table name without a schema refers to the user's default schema, and then to
`dbo`, whatever `--src.schema` says. In native SQL, include the schema, as in `sales.actor`.

`--insert` and the `sq tbl` commands add the schema you set to their statements, so they change the
table in that schema. This applies to `--src.schema`, which `sq tbl` doesn't have, and to the
source's `schema` field.

### UUID

A `UNIQUEIDENTIFIER` column is reported as kind `uuid`, and its values are read as canonical
lowercase text. When `sq` creates a table with a `uuid` column, it uses `UNIQUEIDENTIFIER`.

SQL Server orders `UNIQUEIDENTIFIER` values by their trailing bytes first, not by their text. So
sorting by a `UNIQUEIDENTIFIER` column does not give creation order for time-ordered UUIDs such as
v7, even though the text of those UUIDs sorts in creation order.

### Inspect field provenance

`sq inspect` populates the fields below from SQL Server system catalog
views and the `sp_spaceused` system procedure.

#### Source-level fields

| Field             | Source                                                                                                                                                                                   |
| ----------------- | ---------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `name`, `catalog` | `DB_NAME()`                                                                                                                                                                              |
| `schema`          | Schema override or `SCHEMA_NAME()` (default schema for the connected user)                                                                                                               |
| `user`            | not populated                                                                                                                                                                            |
| `db_product`      | `@@VERSION` (full descriptive string)                                                                                                                                                    |
| `db_version`      | `SERVERPROPERTY('ProductVersion')` (numeric, e.g. `15.0.4123.1`)                                                                                                                         |
| `size`            | `SUM(CAST(size AS BIGINT)) * 8192` over `sys.master_files WHERE database_id = DB_ID()`: total bytes of the data and log files (`size` is in 8 KB pages), excluding memory-optimized data |

#### Per-table fields

| Field                | Source                                                                                                                                                               |
| -------------------- | -------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `row_count` (tables) | `sp_spaceused 'tbl'`                                                                                                                                                 |
| `row_count` (views)  | live `SELECT COUNT_BIG(*)`, or `sp_spaceused` for an indexed view; `-1` if the count fails, such as when the login can't read the view, or an object it uses is gone |
| `size`               | `sp_spaceused 'tbl'` (reserved / data / index breakdown)                                                                                                             |
