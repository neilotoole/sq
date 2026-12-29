---
title: Inspect schemata output
linkTitle: Schemata output
description: The fields of sq inspect --schemata output
lead: ""
draft: false
images: []
weight: 1226
toc: true
url: /docs/inspect/schemata
---

[`sq inspect @source --schemata`](/docs/inspect#schemata) lists the
[schemas](/docs/concepts#schema--catalog) in a source's active catalog. This page describes each
field of that output.

The examples use the `--yaml` format. The `--json` format has the same fields, with the same names.

## Example

Here are the schemas in the Postgres [Sakila](https://github.com/neilotoole/sq/blob/master/docs/SAKILA.md)
database:

```shell
$ sq inspect @sakila/pg --schemata --yaml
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

Full output: [`schemata-sakila_pg.yaml`](https://github.com/neilotoole/sq/blob/master/site/examples/inspect/schemata-sakila_pg.yaml)

The output is a list, with one entry per schema.

## Schema

### `schema` {#schema-schema}

jq: `.[].schema` · string
{.field-meta}

The schema's name, such as `public`. Always present.

### `catalog` {#schema-catalog}

jq: `.[].catalog` · string
{.field-meta}

The [catalog](/docs/concepts#schema--catalog) the schema is in, which on most databases is the
database itself. Always present.

Databases differ in what they call a catalog and a schema:

- **MySQL**: a database is a schema, and the catalog is always `def`.
- **ClickHouse**: each database is both a schema and a catalog, so the two names are the same.
- **Oracle**: the catalog is the database name, such as `SAKILA`, for every schema.
- **BigQuery**: a dataset is a schema, and the catalog is the project.
- **Cassandra**: a keyspace is a schema, and the catalog is the name of the cluster.

### `owner` {#schema-owner}

jq: `.[].owner` · string
{.field-meta}

The user or role that owns the schema, such as `sakila` or `dbo`. Not present when the database
doesn't report owners, as on MySQL, ClickHouse, Oracle and SQLite.

```shell {output=yaml}
$ sq inspect @sakila/my --schemata --yaml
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

Full output: [`schemata-sakila_my.yaml`](https://github.com/neilotoole/sq/blob/master/site/examples/inspect/schemata-sakila_my.yaml)

### `active` {#schema-active}

jq: `.[].active` · boolean
{.field-meta}

`true` on the source's active schema: the one `sq` reads tables from, and the
[`schema`](/docs/inspect/source#source-schema) field of
[`sq inspect @source`](/docs/inspect/source). Not present on the other schemas. Use
[`--src.schema`](/docs/source#override-the-schema) to make a different schema active.

## Other catalogs

`--schemata` lists the schemas in the active catalog. To list the schemas in a different catalog,
supply `CATALOG.` to [`--src.schema`](/docs/source#override-the-schema). See
[Schemata](/docs/inspect#schemata).
