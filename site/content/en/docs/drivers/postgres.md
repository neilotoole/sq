---
title: "Postgres"
description: "Postgres driver"
draft: false
images: []
weight: 4020
toc: true
url: /docs/drivers/postgres
---

The `sq` Postgres driver implements connectivity for
the [Postgres](https://www.postgresql.org) database.
The driver implements all optional driver features.

## Add source

Use [`sq add`](/docs/cmd/add) to add a source. The location argument should start
with `postgres://`. For example:

```shell
sq add 'postgres://sakila:p_ssW0rd@localhost/sakila'
```

### Non-default schema

By default, the Postgres driver connects to the default `public` schema.
To use an alternate schema, add the [`search_path`](https://www.postgresql.org/docs/current/ddl-schemas.html#DDL-SCHEMAS-PATH)
param to the location string when adding the Postgres source.

For example, to use the `customer` schema:

```shell
sq add 'postgres://sakila:p_ssW0rd@localhost/sakila?search_path=customer'
```

Note that the location string should be quoted due to the `?` character.

With `--src.schema CATALOG.`, `sq` ignores the location's `search_path` (even in `options`) and
uses the target database's default search path unless `PGOPTIONS` overrides it.
With `--src.schema CATALOG.SCHEMA`, `sq` puts `SCHEMA` first in the existing search path.

So in native SQL, a table name without a schema can still refer to a table in another schema of the
search path, such as `public`, if `SCHEMA` doesn't have that table. SLQ queries, `--insert` and the
`sq tbl` commands use only `SCHEMA`. `sq tbl` doesn't have the `--src.schema` flag, but it uses the
source's `schema` field.

If the schema doesn't exist, `sq` rejects `--src.schema`. It doesn't check the `schema` field, so
native SQL then uses the rest of the search path.

## UUID

A `UUID` column is reported as kind `uuid`, and its values are read as lowercase text. When `sq`
creates a table with a `uuid` column, e.g. on `--insert` into a new table, it uses `UUID`.

## Inspect field provenance

`sq inspect` populates the fields below from the Postgres system catalogs.

### Source-level fields

| Field             | Source                                                                                         |
| ----------------- | ---------------------------------------------------------------------------------------------- |
| `name`, `catalog` | `current_catalog`                                                                              |
| `schema`          | `current_schema()`                                                                             |
| `user`            | `current_user`                                                                                 |
| `db_product`      | `version()` (full descriptive string, e.g. `PostgreSQL 12.16 on aarch64-unknown-linux-musl …`) |
| `db_version`      | `current_setting('server_version')` (numeric, e.g. `12.16`)                                    |
| `size`            | `pg_database_size(current_catalog)` — total on-disk size of the current database               |

### Per-table fields

| Field       | Source                                                                           |
| ----------- | -------------------------------------------------------------------------------- |
| `row_count` | live `SELECT COUNT(*)`                                                           |
| `size`      | `pg_total_relation_size('tbl')` — table data plus its indexes and TOAST segments |
