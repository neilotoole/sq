---
title: Inspect database properties output
linkTitle: DB props output
description: The fields of sq inspect --dbprops output
lead: ""
draft: false
images: []
weight: 1224
toc: true
url: /docs/inspect/dbprops
---

[`sq inspect @source --dbprops`](/docs/inspect#database-properties) prints the properties of a
source's database, such as its settings. This page describes that output.

To see the database version alongside these settings, run
`sq inspect @source --overview -v --yaml` or use `--json` in place of `--yaml`. The
[overview](/docs/inspect/source#overview) skips detailed metadata for each table and view.

The examples use the `--yaml` format. The `--json` format has the same keys and values.

## Examples

The properties come from the database, so the output looks different for each driver. Here are
excerpts from three of the [Sakila](https://github.com/neilotoole/sq/blob/master/docs/SAKILA.md)
databases.

### Postgres

Postgres reports its server settings:

```shell {output=yaml}
$ sq inspect @sakila/pg --dbprops --yaml
DateStyle: ISO, MDY
IntervalStyle: postgres
TimeZone: UTC
allow_alter_system: true
allow_in_place_tablespaces: false
allow_system_table_mods: false
# ...
```

Full output: [`dbprops-sakila_pg.yaml`](https://github.com/neilotoole/sq/blob/master/site/examples/inspect/dbprops-sakila_pg.yaml)

### SQLite

SQLite reports its pragmas. `compile_options` and `module_list` are lists, even when they have
one value. `module_list` leaves out SQLite's built-in modules for pragma and JSON functions, such as
`pragma_table_list` and `json_each`, because SQLite only lists the ones that a connection has used.
rqlite reads its pragmas through its query API. The `table_list` pragma lists tables and views, even
in `--overview -v` output.

On SQLite and rqlite, a table or view named after a pragma function, such as
`pragma_table_list`, can hide that function. In that case, reading database properties fails.
You can still use `--overview` without `-v` for source metadata.

```shell {output=yaml}
$ sq inspect @sakila/sl3 --dbprops --yaml
analysis_limit: 0
application_id: 0
auto_vacuum: 0
automatic_index: 1
# ...
collation_list:
- name: RTRIM
  seq: 0
- name: NOCASE
  seq: 1
- name: BINARY
  seq: 2
# ...
compile_options:
- ATOMIC_INTRINSICS=1
- COMPILER=clang-17.0.0
- DEFAULT_AUTOVACUUM
# ...
```

Full output: [`dbprops-sakila_sl3.yaml`](https://github.com/neilotoole/sq/blob/master/site/examples/inspect/dbprops-sakila_sl3.yaml)

### SQL Server

SQL Server reports its configuration options and its server properties together, so names in
both styles appear:

```shell {output=yaml}
$ sq inspect @sakila/ms --dbprops --yaml
ADR Cleaner Thread Count: 1
ADR Preallocation Factor: 4
ADR cleaner retry timeout (min): 15
# ...
Collation: SQL_Latin1_General_CP1_CI_AS
# ...
Edition: Developer Edition (64-bit)
# ...
ProductVersion: 16.0.4325.4
# ...
```

Full output: [`dbprops-sakila_ms.yaml`](https://github.com/neilotoole/sq/blob/master/site/examples/inspect/dbprops-sakila_ms.yaml)

## Output structure

The output is a single map of property names to values, not a list. There are no fixed fields:
which properties appear, and what they're called, depends on the driver. Values are strings,
numbers, booleans, lists, maps or null.

In verbose JSON or YAML, the same map appears as
[`db_properties`](/docs/inspect/source#source-db_properties) in the source and overview output.
When the driver has no properties, `--dbprops` prints `{}` and verbose source output omits the field.

ClickHouse and DuckDB mask a URL with `xxxxx` when `sq` recognizes credentials in it. Examples
include ClickHouse's `format_avro_schema_registry_url` and DuckDB's `custom_extension_repository`.

DuckDB also masks recognized nonempty credentials. These include `password`, names ending
in `_password`, `_secret` or `_token`, and the settings `s3_secret_access_key` and
`azure_storage_connection_string`. DuckDB always masks nonempty `http_proxy` and `azure_http_proxy`
URLs because they can contain passwords.
