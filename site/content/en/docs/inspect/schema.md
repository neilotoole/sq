---
title: Schema
description: The fields of sq inspect --schemata and --catalogs output
lead: ""
draft: false
images: []
weight: 1040
toc: true
url: /docs/inspect/schema
---

[`sq inspect @source --schemata`](/docs/inspect#schemata) lists the
[schemas](/docs/concepts#schema--catalog) in a source's active catalog. This page describes each
field of that output, and of the [`--catalogs`](#catalogs) output.

The examples use the `--yaml` format. The `--json` format has the same fields, with the same names.

## Example

Here are the schemas in the Postgres [Sakila](https://github.com/neilotoole/sq/blob/master/docs/SAKILA.md)
database:

```shell
$ sq inspect @sakila_pg --schemata --yaml
```

`sq` produces output similar to this, but without the comments:

<!-- dprint-ignore -->
```yaml
# Schema name.
- schema: information_schema
  # Catalog the schema is in.
  catalog: sakila
  # Schema owner.
  owner: sakila
- schema: pg_catalog
  catalog: sakila
  owner: sakila
- schema: public
  catalog: sakila
  owner: sakila
  # Present on the active schema only.
  active: true
```

The output is a list, with one entry per schema.

## Schema

#### `schema` {#schema-schema}

The schema's name, such as `public`. Always present.

#### `catalog` {#schema-catalog}

The [catalog](/docs/concepts#schema--catalog) the schema is in, which on most databases is the
database itself. Always present.

Databases differ in what they call a catalog and a schema. On MySQL, a database is a schema, and
the catalog is always `def`. On ClickHouse, each database is both a schema and a catalog, so the
two names are the same. On Oracle, the catalog is the database name, such as `SAKILA`, for every
schema.

#### `owner` {#schema-owner}

The user or role that owns the schema, such as `sakila` or `dbo`. Not present when the database
doesn't report owners, as on MySQL, ClickHouse, Oracle and SQLite.

```shell
$ sq inspect @sakila_my --schemata --yaml
```

```yaml
- schema: information_schema
  catalog: def
- schema: mysql
  catalog: def
- schema: performance_schema
  catalog: def
- schema: sakila
  catalog: def
  active: true
- schema: sys
  catalog: def
```

#### `active` {#schema-active}

`true` on the source's active schema: the one `sq` reads tables from, and the
[`schema`](/docs/inspect/source#source-schema) field of
[`sq inspect @source`](/docs/inspect/source). Not present on the other schemas. Use
[`--src.schema`](/docs/source#source-override) to make a different schema active.

## Other catalogs

`--schemata` lists the schemas in the active catalog. To list the schemas in a different catalog,
supply `CATALOG.` to [`--src.schema`](/docs/source#source-override). See
[Schemata](/docs/inspect#schemata).

## Catalogs

[`sq inspect @source --catalogs`](/docs/inspect#catalogs) lists the
[catalogs](/docs/concepts#schema--catalog) in a source:

```shell
$ sq inspect @sakila_pg --catalogs --yaml
```

`sq` produces output similar to this, but without the comments:

<!-- dprint-ignore -->
```yaml
# Catalog name.
- catalog: postgres
- catalog: sakila
  # Present on the active catalog only.
  active: true
```

The output is a list, with one entry per catalog, sorted by name. Sources that don't support
catalogs, such as SQLite, return an error.

#### `catalog` {#catalog-catalog}

The catalog's name, such as `sakila`. Always present. On MySQL, the only catalog is `def`. On
Oracle, the only catalog is the database name, such as `SAKILA`.

#### `active` {#catalog-active}

`true` on the catalog the source is connected to, which is the
[`catalog`](/docs/inspect/source#source-catalog) field of
[`sq inspect @source`](/docs/inspect/source). Not present on the other catalogs.
