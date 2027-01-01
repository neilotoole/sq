---
title: Inspect catalogs output
linkTitle: Catalogs output
description: The fields of sq inspect --catalogs output
lead: ""
draft: false
images: []
weight: 1225
toc: true
url: /docs/inspect/catalogs
---

[`sq inspect @source --catalogs`](/docs/inspect#catalogs) lists the
[catalogs](/docs/concepts#schema--catalog) in a source. This page describes each field of that
output.

The examples use the `--yaml` format. The `--json` format has the same fields, with the same names.

## Example

Here are the catalogs in the Postgres
[Sakila](https://github.com/neilotoole/sq/blob/master/docs/SAKILA.md) sample database:

```shell
$ sq inspect @sakila/pg --catalogs --yaml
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

Full output: [`catalogs-sakila_pg.yaml`](https://github.com/neilotoole/sq/blob/master/site/examples/inspect/catalogs-sakila_pg.yaml)

The output is a list, with one entry per catalog, sorted by name.

## Catalog

### `catalog` {#catalog-catalog}

jq: `.[].catalog` · string
{.field-meta}

The catalog's name, such as `sakila`. Always present. On MySQL, the only catalog is `def`. On
Oracle, the only catalog is the database name, such as `SAKILA`. On BigQuery, a catalog is a
project, and only the current one is listed. SQLite, rqlite and
[document sources](/docs/concepts#document-source) have no catalogs, so `sq` lists only `default`,
or `memory` for [Parquet](/docs/drivers/parquet).

### `active` {#catalog-active}

jq: `.[].active` · boolean
{.field-meta}

`true` on the catalog the source is connected to, which is the
[`catalog`](/docs/inspect/source#source-catalog) field of
[`sq inspect @source`](/docs/inspect/source). Not present on the other catalogs.

To list the schemas in a catalog, see [Inspect schemata output](/docs/inspect/schemata).
