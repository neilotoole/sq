---
title: "Drivers"
description: "Drivers"
draft: false
images: []
weight: 1120
url: /docs/drivers
sidebar_skip: true
docs_navigation: true
docs_navigation_own: true
card_list: false
toc: true
---

`sq` has drivers for databases and document formats. Each driver's page covers adding a source,
connection options, and quirks.

## Databases

`sq` connects to these SQL databases. Most are database servers that `sq` reaches over the
network. SQLite and DuckDB are embedded: the database engine is built into `sq`, and the database is
usually a local file.

| Driver                                 | Versions                        |
| -------------------------------------- | ------------------------------- |
| [Postgres](/docs/drivers/postgres)     | `18` - `10`, `9.6`              |
| [MySQL](/docs/drivers/mysql)           | `9.7`, `8.4`, `5.7`, `5.6`      |
| [MariaDB](/docs/drivers/mysql#mariadb) | `12`, `11.8`, `10.11`           |
| [SQL Server](/docs/drivers/sqlserver)  | `2022`, `2019`, `2017`          |
| [ClickHouse](/docs/drivers/clickhouse) | `26.12`, `26.8`, `26.3`, `25.8` |
| [Oracle](/docs/drivers/oracle)         | `26ai` (formerly `23ai`), `21c` |
| [Databricks](/docs/drivers/databricks) | `2026.48` (hosted)              |
| [BigQuery](/docs/drivers/bigquery)     | No version (hosted)             |
| [Cassandra](/docs/drivers/cassandra)   | `5.0`, `4.1`                    |
| [rqlite](/docs/drivers/rqlite)         | `10.11`                         |
| [SQLite](/docs/drivers/sqlite)         | `3.55.0` (embedded)             |
| [DuckDB](/docs/drivers/duckdb)         | `2.0.1` (embedded)              |

The ClickHouse, Databricks, BigQuery and Cassandra drivers are in beta, and the Oracle driver is
experimental.

For a database server, the versions are the ones that CI tests the driver against, using the
[`sakiladb`](https://github.com/sakiladb) images. Other versions may work, but aren't tested. For a
major version, such as Postgres 18, CI tests the newest release in that series when its test image
was built.

Databricks and BigQuery are hosted, so CI tests against a serverless SQL warehouse, and against
BigQuery itself, instead.

For SQLite and DuckDB, the version shown is the engine that ships with the current `sq` release.
[`sq inspect --json`](/docs/inspect) reports it as `db_version`.

## Document formats

Document drivers let you query data files, such as CSV, JSON, or Excel, as if they were database
tables. A document's location can be a local file path or an HTTP URL, or, for Parquet, an
object-store URL such as `s3://`. See [document source](/docs/source#document-source) for how `sq`
ingests and caches documents.

| Driver                           | File types                                  |
| -------------------------------- | ------------------------------------------- |
| [CSV](/docs/drivers/csv)         | CSV, TSV, and other delimited text          |
| [JSON](/docs/drivers/json)       | JSON, JSON Array, JSON Lines                |
| [Excel](/docs/drivers/xlsx)      | `.xlsx`, `.xlsm`, `.xltx`, `.xltm`, `.xlam` |
| [Parquet](/docs/drivers/parquet) | `.parquet`, `.pq`                           |

Document sources are read-only: you can query them, but you can't
[insert](/docs/output#insert) into them.

## Schema and catalog

See [schema and catalog](/docs/concepts#schema--catalog) for the concepts. In the table below:

- _Catalog_ is what the database has at the level above schema.
- _Switch catalog?_ is whether `--src.schema CATALOG.SCHEMA` can select a different catalog from the
  one that the source's [location](/docs/concepts#location) names. For example, the location
  `mysql://sakila:p_ssW0rd@localhost/sakila` names the database `sakila`.

| Driver                                                                            | Default schema                                                                  | Catalog                                                                                                                       | Switch catalog? |
| --------------------------------------------------------------------------------- | ------------------------------------------------------------------------------- | ----------------------------------------------------------------------------------------------------------------------------- | --------------- |
| [Postgres](/docs/drivers/postgres)                                                | `public`                                                                        | Database                                                                                                                      | Yes             |
| [SQL Server](/docs/drivers/sqlserver)                                             | `dbo`                                                                           | Database                                                                                                                      | Yes             |
| [Databricks](/docs/drivers/databricks)                                            | `default`                                                                       | [Unity Catalog](https://docs.databricks.com/aws/en/data-governance/unity-catalog/) catalog                                    | Yes             |
| [BigQuery](/docs/drivers/bigquery)                                                | The dataset named in the location                                               | Google Cloud project                                                                                                          | Yes             |
| [Cassandra](/docs/drivers/cassandra)                                              | The keyspace named in the location                                              | Cluster                                                                                                                       | No              |
| [DuckDB](/docs/drivers/duckdb)                                                    | `main`                                                                          | Database (the file, or `memory`)                                                                                              | No              |
| [Oracle](/docs/drivers/oracle)                                                    | Connected user                                                                  | Pluggable database ([details](/docs/drivers/oracle#schema-and-catalog))                                                       | No              |
| [ClickHouse](/docs/drivers/clickhouse)                                            | The database named in the location, else the user's default (usually `default`) | Same as schema: a database                                                                                                    | N/A             |
| [MySQL](/docs/drivers/mysql)                                                      | The database named in the location                                              | [None](https://dev.mysql.com/doc/connector-odbc/en/connector-odbc-usagenotes-functionality-catalog-schema.html): always `def` | N/A             |
| [SQLite](/docs/drivers/sqlite)                                                    | `main`                                                                          | None: always `default`                                                                                                        | N/A             |
| [rqlite](/docs/drivers/rqlite)                                                    | `main`                                                                          | None: always `default`                                                                                                        | N/A             |
| [CSV](/docs/drivers/csv), [JSON](/docs/drivers/json), [Excel](/docs/drivers/xlsx) | `main`                                                                          | None: always `default`                                                                                                        | N/A             |
| [Parquet](/docs/drivers/parquet)                                                  | `main`                                                                          | None: always `memory`                                                                                                         | N/A             |

The SLQ functions [`schema()`](/docs/query/functions#schema) and [`catalog()`](/docs/query/functions#catalog) return
the schema and catalog of the source the query runs against.

A document source is ingested into an internal SQLite database, or, for Parquet, read by an
internal DuckDB database, so `schema()` and `catalog()` report that database's values, as in the
table above. If a query uses no table, such as `sq 'catalog()'`, `sq` runs it in SQLite for every
document source. A document source has no schemas of its own, so `--src.schema` is rejected for it.
