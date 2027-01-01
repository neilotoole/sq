---
title: Inspect source output
linkTitle: Source output
description: The fields of sq inspect output for a source
lead: ""
draft: false
images: []
weight: 1222
toc: true
url: /docs/inspect/source
---

[`sq inspect @source`](/docs/cmd/inspect) reports a source's metadata: what database it is, where
it is, and its tables and views. This page describes each field of that output. The fields of each
table are described in [Inspect table output](/docs/inspect/table).

The examples use the `--yaml` format. The `--json` format has the same fields, with the same names.

A field with no value, such as `user` for a SQLite file, is usually left out of the output, rather
than shown empty. The descriptions below note which fields are always present.

## Example

Here's the Postgres [Sakila](https://github.com/neilotoole/sq/blob/master/docs/SAKILA.md)
database. Most of the tables are cut, marked by `# ...`.

```shell
$ sq inspect @sakila/pg --yaml
```

`sq` produces output similar to this, but without the comments:

<!-- dprint-ignore -->
```yaml
# Source handle.
handle: "@sakila/pg"
# Source location, with the password redacted.
location: postgres://sakila:xxxxx@localhost:5432/sakila
# Base name of the source: the database name, or the file name.
name: sakila
# Fully qualified name: catalog.schema.
name_fq: sakila.public
# Active schema.
schema: public
# Active catalog.
catalog: sakila
# sq driver type.
driver: postgres
# Driver type of the database sq queries. The same as driver for a SQL source.
db_driver: postgres
# The database's product string.
db_product: PostgreSQL 18.7 on aarch64-unknown-linux-musl, compiled by gcc (Alpine 15.2.0) 15.2.0, 64-bit
# The database's version.
db_version: "18.7"
# The database's version, in semver form.
db_semver: v18.7.0
# The database user sq connects as.
user: sakila
# Size on disk, in bytes.
size: 16996031
# Number of tables, not counting views.
table_count: 16
# Number of views.
view_count: 7
# The tables and views. Each has the fields of sq inspect @source.table.
tables:
  - name: actor
    name_fq: sakila.public.actor
    table_type: table
    table_type_db: BASE TABLE
    row_count: 200
    size: 73728
    columns:
      # ...
  # ...
```

Full output: [`source-sakila_pg.yaml`](https://github.com/neilotoole/sq/blob/master/site/examples/inspect/source-sakila_pg.yaml)

## Source

### `handle` {#source-handle}

jq: `.handle` · string
{.field-meta}

The source's [handle](/docs/concepts#handle), such as `@sakila/pg`. Always present.

### `location` {#source-location}

jq: `.location` · string
{.field-meta}

The source's [location](/docs/concepts#location): a connection string for a database, or a path or
URL for a file. Always present.

`sq` [redacts](/docs/secrets#redaction) the password, and other values that could be secret, as
`xxxxx`. Use `--reveal` to show them:

```shell {output=yaml}
$ sq inspect @sakila/pg --yaml --overview --reveal
handle: "@sakila/pg"
location: postgres://sakila:p_ssW0rd@localhost:5432/sakila
# ...
```

Full output: [`source-sakila_pg-overview-reveal.yaml`](https://github.com/neilotoole/sq/blob/master/site/examples/inspect/source-sakila_pg-overview-reveal.yaml)

If the location has a [placeholder](/docs/secrets#placeholders) in it, such as `${keyring:...}`, you
see the placeholder. Use `--expand` to see its value, and add `--reveal` if that's a password.
See [Expanding placeholders](/docs/secrets#expanding-placeholders).

### `name` {#source-name}

jq: `.name` · string
{.field-meta}

The source's base name: the database name, such as `sakila`, or for a file source, the file name,
such as `actor.csv`. Always present.

### `name_fq` {#source-name_fq}

jq: `.name_fq` · string
{.field-meta}

The source's fully qualified name. For a SQL source, it's the active catalog and schema:
`sakila.public` on Postgres, or `sakila.dbo` on SQL Server. Always present.

### `schema` {#source-schema}

jq: `.schema` · string
{.field-meta}

The active [schema](/docs/concepts#schema--catalog), such as `public` on Postgres. It's the schema
`sq` reads tables from. Use [`--src.schema`](/docs/source#override-the-schema) to inspect a
different one.

### `catalog` {#source-catalog}

jq: `.catalog` · string
{.field-meta}

The active [catalog](/docs/concepts#schema--catalog), which on most databases is the database
itself.

Databases differ in what they call a catalog and a schema. On MySQL, a database is a schema, and
the catalog is always `def`:

```shell {output=yaml}
$ sq inspect @sakila/my --yaml --overview
handle: "@sakila/my"
location: mysql://sakila:xxxxx@localhost:3306/sakila
name: sakila
name_fq: def.sakila
schema: sakila
catalog: def
# ...
```

Full output: [`source-sakila_my-overview.yaml`](https://github.com/neilotoole/sq/blob/master/site/examples/inspect/source-sakila_my-overview.yaml)

On Oracle, the catalog is the database name, such as `SAKILA`.

### `driver` {#source-driver}

jq: `.driver` · string
{.field-meta}

The source's [driver type](/docs/concepts#driver-type), such as `postgres` or `csv`. Always
present.

### `db_driver` {#source-db_driver}

jq: `.db_driver` · string
{.field-meta}

The driver type of the database that `sq` queries for this source. For a SQL source, it's the same
as [`driver`](#source-driver). For a [document source](/docs/concepts#document-source), such as
CSV or Excel, it's the database `sq` ingests the data into. For
[Parquet](/docs/drivers/parquet), it's `duckdb`, which reads the file directly. Always present.

```shell {output=yaml}
$ sq inspect @actor --yaml
handle: "@actor"
# ...
name: actor.csv
name_fq: actor.csv
schema: main
catalog: default
driver: csv
db_driver: sqlite3
db_product: SQLite3 v3.55.0
db_version: 3.55.0
db_semver: v3.55.0
size: 7641
table_count: 1
view_count: 0
tables:
  - name: data
  # ...
```

Full output: [`source-actor.yaml`](https://github.com/neilotoole/sq/blob/master/site/examples/inspect/source-actor.yaml)

For a document source, `schema`, `catalog`, and the `db_` fields describe that database, not the
file.

### `db_product` {#source-db_product}

jq: `.db_product` · string
{.field-meta}

The database's product string, as the database reports it, such as
`PostgreSQL 18.7 on aarch64-unknown-linux-musl, ...`. Always present.

### `db_version` {#source-db_version}

jq: `.db_version` · string
{.field-meta}

The server's version, such as `18.7`. Always present, but empty on a source without an available
server version, such as [BigQuery](/docs/drivers/bigquery#inspect).

### `db_semver` {#source-db_semver}

jq: `.db_semver` · string
{.field-meta}

The database's version in [semver](https://semver.org) form, such as `v18.7.0`, for comparing
versions. Not present when `sq` can't derive a semver from [`db_version`](#source-db_version).

### `db_dialect` {#source-db_dialect}

jq: `.db_dialect` · object
{.field-meta}

Present when the SQL dialect belongs to a different product from the server. On rqlite,
`.db_dialect.name` is `SQLite`, and `.db_dialect.version` and `.db_dialect.semver` describe the
SQLite version used to run SQL. The flat `db_product`, `db_version`, and `db_semver` fields
describe rqlite itself.

```shell {output=yaml}
$ sq inspect @sakila/rq --overview --yaml
# ...
db_product: rqlite v10.11.1
db_version: v10.11.1
db_semver: v10.11.1
db_dialect:
  name: SQLite
  version: 3.55.0
  semver: v3.55.0
```

Full output: [`source-sakila_rq-overview.yaml`](https://github.com/neilotoole/sq/blob/master/site/examples/inspect/source-sakila_rq-overview.yaml)

### `user` {#source-user}

jq: `.user` · string
{.field-meta}

The database user that `sq` connects as, as the database reports it: `sakila` on Postgres, or
`sakila@%` on MySQL. Not present for a database that has no users, such as SQLite.

### `size` {#source-size}

jq: `.size` · integer
{.field-meta}

The source's size on disk, in bytes. Not present when the driver doesn't report it.

### `table_count` {#source-table_count}

jq: `.table_count` · integer
{.field-meta}

The number of tables in the source, including virtual tables, and not counting views. Always
present, except with [`--overview`](#overview).

### `view_count` {#source-view_count}

jq: `.view_count` · integer
{.field-meta}

The number of views in the source, including materialized views. Always present, except with
[`--overview`](#overview).

### `tables` {#source-tables}

jq: `.tables` · array of objects
{.field-meta}

The source's tables and views. Each entry has the same fields as the output of
`sq inspect @source.table`: see [Inspect table output](/docs/inspect/table). Always present,
except with [`--overview`](#overview).

### `db_properties` {#source-db_properties}

jq: `.db_properties` · object
{.field-meta}

Properties of the database, as name-value pairs. Present in verbose JSON and YAML when the driver
returns properties. It's the same map that [`--dbprops`](/docs/inspect/dbprops) prints.

Use `--overview -v` to see the database version and settings together without per-table details.

```shell {output=yaml}
$ sq inspect @sakila/pg --overview -v --yaml
# ...
db_version: "18.7"
# ...
db_properties:
  DateStyle: ISO, MDY
  IntervalStyle: postgres
  TimeZone: UTC
  allow_alter_system: true
  # ...
```

Full output: [`source-sakila_pg-overview-verbose.yaml`](https://github.com/neilotoole/sq/blob/master/site/examples/inspect/source-sakila_pg-overview-verbose.yaml)

## Overview

Sometimes you want a quick snapshot of a source, such as which database and version it is, which
user you're connected as, and how big it is, without the detail of every table. That's what
`--overview` (`-O`) is for.

Most of the work of `sq inspect` is reading each table's metadata. With `--overview`, `sq` skips
that, so the output omits the top-level `tables`, `table_count` and `view_count` fields.
On a database with many tables, `--overview` returns much faster. To include
[`db_properties`](#source-db_properties), use `--overview -v` with `--yaml` or `--json`.
On SQLite and rqlite, the `table_list` pragma can still list tables and views under
`db_properties.table_list`.

```shell {output=yaml}
$ sq inspect @sakila/pg --yaml --overview
handle: "@sakila/pg"
location: postgres://sakila:xxxxx@localhost:5432/sakila
name: sakila
name_fq: sakila.public
schema: public
catalog: sakila
driver: postgres
db_driver: postgres
db_product: PostgreSQL 18.7 on aarch64-unknown-linux-musl, compiled by gcc (Alpine 15.2.0) 15.2.0, 64-bit
db_version: "18.7"
db_semver: v18.7.0
user: sakila
size: 16996031
```

Full output: [`source-sakila_pg-overview.yaml`](https://github.com/neilotoole/sq/blob/master/site/examples/inspect/source-sakila_pg-overview.yaml)
