---
title: "Drivers"
description: "Drivers"
draft: false
images: []
weight: 4000
url: /docs/drivers
---

`sq` supports the following database and document-format drivers:
[MySQL](/docs/drivers/mysql),
[PostgreSQL](/docs/drivers/postgres),
[SQL Server](/docs/drivers/sqlserver),
[ClickHouse](/docs/drivers/clickhouse),
[Oracle](/docs/drivers/oracle),
[Databricks](/docs/drivers/databricks),
[SQLite](/docs/drivers/sqlite),
[rqlite](/docs/drivers/rqlite),
[DuckDB](/docs/drivers/duckdb),
[CSV](/docs/drivers/csv),
[JSON](/docs/drivers/json),
and [Excel](/docs/drivers/xlsx).

This page compares the database drivers. Each driver's own page covers its details.

## Supported versions

| Driver                                 | Database        | Versions tested in CI           |
| -------------------------------------- | --------------- | ------------------------------- |
| [Postgres](/docs/drivers/postgres)     | PostgreSQL      | `18` - `10`, `9.6`              |
| [MySQL](/docs/drivers/mysql)           | MySQL           | `9.7`, `8.4`, `5.7`, `5.6`      |
| [MySQL](/docs/drivers/mysql)           | MariaDB         | `12`, `11.8`, `10.11`           |
| [SQL Server](/docs/drivers/sqlserver)  | SQL Server      | `2022`, `2019`, `2017`          |
| [ClickHouse](/docs/drivers/clickhouse) | ClickHouse      | `26.11`, `26.8`, `26.3`, `25.8` |
| [Oracle](/docs/drivers/oracle)         | Oracle Database | `26ai` (formerly `23ai`), `21c` |
| [rqlite](/docs/drivers/rqlite)         | rqlite          | `10`                            |
| [SQLite](/docs/drivers/sqlite)         | SQLite          | Embedded                        |
| [DuckDB](/docs/drivers/duckdb)         | DuckDB          | Embedded                        |

CI runs each driver's test suite against these versions, using the
[`sakiladb`](https://github.com/sakiladb) images. Other versions may work, but aren't tested. A
version given as a major release only, such as PostgreSQL 18, is tested at the newest release in
that series when its test image was built.

SQLite and DuckDB are embedded: the engine is built into `sq`, so its version is the one that ships
with your `sq` release. [`sq inspect --json`](/docs/inspect) reports it as `db_version`.

## Schema and catalog

See [schema and catalog](/docs/concepts#schema--catalog) for the concepts. In the table below,
_Catalog_ is what the database has at the level above schema, and _Switch catalog?_ is whether
`--src.schema CATALOG.SCHEMA` can select a different catalog from the one the source's location
names.

| Driver                                 | Default schema       | Catalog                                                                                                                       | Switch catalog? |
| -------------------------------------- | -------------------- | ----------------------------------------------------------------------------------------------------------------------------- | --------------- |
| [Postgres](/docs/drivers/postgres)     | `public`             | Database                                                                                                                      | Yes             |
| [SQL Server](/docs/drivers/sqlserver)  | `dbo`                | Database                                                                                                                      | Yes             |
| [Databricks](/docs/drivers/databricks) | `default`            | [Unity Catalog](https://docs.databricks.com/aws/en/data-governance/unity-catalog/) catalog                                    | Yes             |
| [DuckDB](/docs/drivers/duckdb)         | `main`               | Database (the file, or `memory`)                                                                                              | No              |
| [Oracle](/docs/drivers/oracle)         | Connected user       | Pluggable database ([details](/docs/drivers/oracle#schema-and-catalog))                                                       | No              |
| [ClickHouse](/docs/drivers/clickhouse) | Connection-dependent | Same as schema: a database                                                                                                    | N/A             |
| [MySQL](/docs/drivers/mysql)           | Connection-dependent | [None](https://dev.mysql.com/doc/connector-odbc/en/connector-odbc-usagenotes-functionality-catalog-schema.html): always `def` | N/A             |
| [SQLite](/docs/drivers/sqlite)         | `main`               | None: always `default`                                                                                                        | N/A             |
| [rqlite](/docs/drivers/rqlite)         | `main`               | None: always `default`                                                                                                        | N/A             |

The SLQ functions [`schema()`](/docs/query#schema) and [`catalog()`](/docs/query#catalog) return
the schema and catalog of the source the query runs against.
