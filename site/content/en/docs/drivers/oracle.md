---
title: "Oracle"
description: "Oracle driver"
draft: false
images: []
weight: 4037
toc: true
url: /docs/drivers/oracle
---

The `sq` Oracle driver implements connectivity for
[Oracle Database](https://www.oracle.com/database/).

{{< alert icon="🧪" >}}
The Oracle driver is experimental. Behavior may change as test coverage and
edge-case support improve. See [supported versions](#supported-versions).
{{< /alert >}}

The driver uses the pure-Go [go-ora](https://github.com/sijms/go-ora) driver
and does not require
[Oracle Instant Client](https://www.oracle.com/database/technologies/instant-client.html),
[OCI](https://en.wikipedia.org/wiki/Oracle_Call_Interface), or [CGo](https://pkg.go.dev/cmd/cgo).

## Supported versions

See the [driver comparison](/docs/drivers#supported-versions) for the Oracle versions tested in CI.
CI tests 26ai against Oracle AI Database 26ai Free, and 21c against Oracle Database 21c Express
Edition.

19c is not tested. It's the most widely deployed Oracle release, but it has no free edition, so
there's no public image of it for sq's CI to test against. 21c is the closest version tested in CI.
Like 19c, it lacks 26ai features such as the `VECTOR` type and SQL `BOOLEAN`. One known difference:
21c introduced the native `JSON` type, which 19c does not have.

## Add source

Use [`sq add`](/docs/cmd/add) to add an Oracle source.

```shell
sq add 'oracle://user:password@host:1521/service_name'
```

For the [Sakila Oracle test image](https://hub.docker.com/repository/docker/sakiladb/oracle/general):

```shell
sq add 'oracle://sakila:p_ssW0rd@localhost:1521/SAKILA' --handle @sakila_ora
```

## Connection string format

Use URL-style locations:

```text
oracle://username:password@hostname:1521/service_name
oracle://username:password@hostname/service_name
```

Query parameters are passed through to `go-ora`. Useful examples include SSL,
wallet, trace, and timeout settings:

```shell
sq add 'oracle://user:password@host:1521/service_name?SSL=true'
sq add 'oracle://user:password@host:1521/service_name?CONNECTION%20TIMEOUT=30'
```

Quote the location string when it contains `?`, `&`, spaces, or shell-special
characters.

`TNSNAMES.ora` aliases and Kerberos are not handled by `sq` directly. Use an
Oracle URL location for `sq add`.

## Notes

### Schema and catalog

Oracle doesn't map cleanly onto the [catalog and schema](/docs/concepts#schema--catalog) hierarchy.
In a multitenant Oracle database (optional from 12c, the only kind from 21c), the database server
runs a _container database_ (CDB), which holds one or more _pluggable databases_ (PDBs). Each PDB
has its own users, schemas and tables. In `sq`:

- **Catalog**: the PDB that the source connects to. `catalog()` returns its name,
  `SYS_CONTEXT('USERENV', 'DB_NAME')`. `sq inspect --catalogs` lists it as the only catalog, and
  `sq inspect --schemata` reports it as the catalog of each schema. The CDB is part of the database
  server, which `sq` doesn't concern itself with. In a non-CDB database (supported up to
  19c), the catalog is the database itself.
- **Schema**: the objects owned by an Oracle user, named after that user. In `sq`, `schema()`
  returns the session's current schema, which defaults to the connected user. `sq` can list schemas
  from `ALL_USERS`, but can't create or drop them: in Oracle, a schema is created with `CREATE USER`
  and dropped with `DROP USER`.

Oracle SQL can't qualify a table name with a catalog, and an ordinary user can't switch PDB within a
session. To work with another PDB, add a source whose URL names that PDB's service. The service name
only tells the listener which PDB to connect to; it isn't itself the catalog. Each PDB has a default
service with the PDB's name, but a DBA can add services with other names.

Unquoted Oracle identifiers are stored uppercase. `sq` follows that convention
when rendering quoted identifiers, so table and column names created through
`sq` are typically visible in uppercase in Oracle metadata.

Cross-source operations such as `--insert=@dest.tbl` from an Oracle source
to a case-sensitive destination (Postgres, ClickHouse) translate column
names case-insensitively against the destination table's actual columns
before quoting them, so Oracle's UPPERCASE column names match the
destination's stored case (typically lowercase) transparently.

### Metadata visibility

`sq inspect` loads **base tables**, **views**, and **materialized views** from
`USER_*` dictionary views for the connected schema. View rows use
`TableType` `view`; materialized views use `TableType` `table` with
`DBTableType` `MATERIALIZED VIEW` (so they contribute to `TableCount`).

`ListTableNames(schema=...)` reads `ALL_TABLES`, `ALL_MVIEWS`, and `ALL_VIEWS`
filtered by owner. `TableExists` checks `USER_OBJECTS` for `TABLE`, `VIEW`, or
`MATERIALIZED VIEW`.

**Synonyms** (resolving through `ALL_SYNONYMS` to base objects, including DB
links) are not implemented yet.

`DBProperties` always returns `db_name` and `current_schema` from
`SYS_CONTEXT`. The `version` field prefers `v$instance` and falls back to
`v$version` when `v$instance` is not readable.

### Inspect field provenance

`sq inspect` populates the fields below from the Oracle data dictionary.
Every column listed is readable by an ordinary user — no DBA privileges
required.

#### Source-level fields

| Field            | Source                                                                                                                                                                                        |
| ---------------- | --------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `name`, `schema` | `SYS_CONTEXT('USERENV', 'CURRENT_SCHEMA')`                                                                                                                                                    |
| `catalog`        | `SYS_CONTEXT('USERENV', 'DB_NAME')` (PDB name in multitenant; database name otherwise)                                                                                                        |
| `user`           | `SYS_CONTEXT('USERENV', 'SESSION_USER')`                                                                                                                                                      |
| `db_product`     | `BANNER` from `V$VERSION` (the full descriptive string, e.g. `Oracle Database 23ai Free Release …`)                                                                                           |
| `db_version`     | `VERSION_FULL` from `PRODUCT_COMPONENT_VERSION` (e.g. `23.26.1.0.0`); falls back to `V$INSTANCE.VERSION` (DBA-only) and finally to the banner                                                 |
| `size`           | `SUM(bytes)` over `USER_SEGMENTS` — bytes occupied by segments owned by the connected user. The PDB- or database-wide equivalents (`DBA_DATA_FILES`) require DBA privileges and are not used. |

#### Per-table fields

| Field                                    | Source                                                                                                                                                                         |
| ---------------------------------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------ |
| `row_count` (tables, materialized views) | `NUM_ROWS` from `USER_TABLES` / `USER_MVIEWS`, with a live `SELECT COUNT(*)` fallback when the dictionary value is NULL (it stays NULL until `DBMS_STATS` / `ANALYZE` has run) |
| `row_count` (views)                      | always live `SELECT COUNT(*)` — `USER_VIEWS` carries no row count                                                                                                              |
| `size` (tables, materialized views)      | `SUM(bytes)` from `USER_SEGMENTS` for the matching segment name                                                                                                                |
| `size` (views)                           | not reported — views have no underlying segment                                                                                                                                |

#### Per-column fields

A column's `base_type` is its bare type name, such as `VARCHAR2`, `NUMBER` or `TIMESTAMP`.
`column_type` includes the parameters and modifiers Oracle stores. The supported parameters
also appear as fields in `type_params`.

- `CHAR` and `VARCHAR2` report `length`. For character semantics, `column_type` includes
  `CHAR` and `length_unit` is `char`. For byte semantics, Oracle's DDL export uses a bare length
  such as `VARCHAR2(45)`. Replaying a bare length uses the new session's `NLS_LENGTH_SEMANTICS`.
  `NCHAR` and `NVARCHAR2` always count characters and take no qualifier.
- `NUMBER(5)` reports `NUMBER(5,0)` with `precision: 5` and `scale: 0`. `INTEGER` is stored as
  `NUMBER(*,0)` and reports `precision_max: true` and `scale: 0`. An unconstrained `NUMBER` has
  no parameters. `FLOAT` reports its precision in bits as `binary_precision`.
- `TIMESTAMP` reports `datetime_precision`. For `WITH TIME ZONE`, `time_zone.clause` is
  `with_time_zone`. For `WITH LOCAL TIME ZONE`, it is `with_local_time_zone`.
- Types whose `DATA_LENGTH` is only a storage size, such as `DATE` and the LOB types, are
  reported without a length.
- `VECTOR` columns use the form in `USER_TAB_COLS.VECTOR_INFO`, which includes the storage
  format.

| Declared type                  | `base_type`              | `column_type`                  | `sq` kind  |
| ------------------------------ | ------------------------ | ------------------------------ | ---------- |
| `VARCHAR2(45)`                 | `VARCHAR2`               | `VARCHAR2(45)`                 | `text`     |
| `VARCHAR2(45 BYTE)`            | `VARCHAR2`               | `VARCHAR2(45)`                 | `text`     |
| `VARCHAR2(10 CHAR)`            | `VARCHAR2`               | `VARCHAR2(10 CHAR)`            | `text`     |
| `NVARCHAR2(20)`                | `NVARCHAR2`              | `NVARCHAR2(20)`                | `text`     |
| `NUMBER`                       | `NUMBER`                 | `NUMBER`                       | `decimal`  |
| `NUMBER(5)`                    | `NUMBER`                 | `NUMBER(5,0)`                  | `int`      |
| `NUMBER(10,2)`                 | `NUMBER`                 | `NUMBER(10,2)`                 | `decimal`  |
| `INTEGER`                      | `NUMBER`                 | `NUMBER(*,0)`                  | `decimal`  |
| `FLOAT`                        | `FLOAT`                  | `FLOAT(126)`                   | `float`    |
| `DATE`                         | `DATE`                   | `DATE`                         | `datetime` |
| `TIMESTAMP(6) WITH TIME ZONE`  | `TIMESTAMP`              | `TIMESTAMP(6) WITH TIME ZONE`  | `datetime` |
| `INTERVAL DAY(2) TO SECOND(6)` | `INTERVAL DAY TO SECOND` | `INTERVAL DAY(2) TO SECOND(6)` | `text`     |
| `BLOB`                         | `BLOB`                   | `BLOB`                         | `bytes`    |
| `RAW(16)`                      | `RAW`                    | `RAW(16)`                      | `bytes`    |
| `VECTOR(3, FLOAT32)`           | `VECTOR`                 | `VECTOR(3,FLOAT32,DENSE)`      | `unknown`  |

The `VARCHAR2(45)` row assumes the default `NLS_LENGTH_SEMANTICS` of `BYTE`. On a database whose
default is `CHAR`, the same declaration is reported as `VARCHAR2(45 CHAR)`.

`default_value` is the SQL expression from `USER_TAB_COLS.DATA_DEFAULT`. sq trims trailing
whitespace and keeps the line ending that terminates a trailing SQL line comment. It includes
explicit `DEFAULT NULL` when Oracle records it. For `DEFAULT ON NULL`, it reports the expression
alone. Reconstructing the `ON NULL` clause is tracked in [#745](https://github.com/neilotoole/sq/issues/745).
Identity columns have `identity: true`, and virtual columns report their expression in
`generated_expr`.

### SQL rendering

Oracle SQL rendering differs from several other SQL drivers:

- Bind placeholders use Oracle's numbered form: `:1`, `:2`, `:3`, and so on.
- `rownum()` renders as the portable `row_number() OVER (ORDER BY ...)`
  window function, threading the query's `ORDER BY` through the window
  definition. Oracle's `ROWNUM` pseudo-column is intentionally not used
  because it is assigned at fetch time, _before_ `ORDER BY` is applied,
  which silently produces wrong row numbers when the query also sorts.
- `catalog()` renders as `SYS_CONTEXT('USERENV', 'DB_NAME')`, which yields
  the PDB name in multitenant deployments and the database name in non-CDB
  deployments. `schema()` renders as `SYS_CONTEXT('USERENV', 'CURRENT_SCHEMA')`.
- `avg()` and `sum()` are wrapped in `CAST(... AS BINARY_DOUBLE)`. Oracle
  returns these aggregates as `NUMBER(38, 255)` regardless of operand type,
  which `sq` would otherwise classify as `int`; the cast pins the result
  to a float so fractional values scan cleanly. Tradeoff: integer-valued
  sums lose precision past ~15-17 significant digits — use raw SQL for
  lossless big-integer aggregation.
- Row ranges render using `OFFSET ... FETCH NEXT ... ROWS ONLY`, syntax that
  Oracle added in 12c. When a row range has no explicit sort, `sq` adds an
  Oracle-compatible `ORDER BY` expression before the row range.
- Scalar selections that need a table source use `FROM DUAL` where required.
- The `AS` keyword is stripped from table-alias positions in `FROM`/`JOIN`
  clauses (e.g. `FROM "tbl" AS "alias"` becomes `FROM "tbl" "alias"`).
  Oracle accepts `FROM tbl alias` but rejects `FROM tbl AS alias`. Column
  aliases (e.g. `SELECT col AS alias`) are unaffected.

### Type mapping

Common Oracle types map to `sq` kinds as follows:

| Oracle type                                                        | `sq` kind  |
| ------------------------------------------------------------------ | ---------- |
| `VARCHAR2`, `NVARCHAR2`, `CHAR`, `NCHAR`, `CLOB`, `NCLOB`, `ROWID` | `text`     |
| `NUMBER(p,0)` where `p` is 1-19                                    | `int`      |
| Other `NUMBER` values                                              | `decimal`  |
| `BINARY_FLOAT`, `BINARY_DOUBLE`, `FLOAT`                           | `float`    |
| `DATE`, `TIMESTAMP`, `TIMESTAMP WITH TIME ZONE`                    | `datetime` |
| `BLOB`, `RAW`, `LONG RAW`                                          | `bytes`    |
| Interval types                                                     | `text`     |

When `sq` creates Oracle tables, it uses Oracle-native equivalents such as
`NUMBER(19,0)` for `int`, `NUMBER(1,0)` for `bool`, `TIMESTAMP` for
`datetime`, `BLOB` for `bytes`, and `VARCHAR2(36)` for `uuid`.

### Database-specific quirks

- **Transactions**: Same defaults as other SQL drivers via `database/sql`; DDL
  commits open transactions.
- **TRUNCATE** (`sq tbl` truncate): Oracle ignores identity sequence reset in
  the sense of other databases; the driver's `reset` flag maps to
  `DROP STORAGE` vs `REUSE STORAGE` on `TRUNCATE TABLE`.
- **Empty strings**: Oracle treats empty string as `NULL`.
- **`CREATE TABLE`**: Defaults avoid unsupported constructs (for example,
  `EMPTY_BLOB()` cannot be used as a literal default); Oracle rejects defaults
  some drivers accept elsewhere.
- **Boolean values**: Oracle has no database-wide boolean column type in the
  same sense as other SQL engines, so `sq` stores boolean columns as
  `NUMBER(1,0)`.
- **DATE and TIME round-tripping**: Oracle `DATE` includes time-of-day, and
  Oracle has no standalone time-only column type. A `date` or `time` column
  created by `sq` can inspect back as `datetime`.
- **Column type changes**: `sq tbl` column-kind alteration is not implemented
  for Oracle yet.

## Local Sakila database

For local development and integration tests, use
[`sakiladb/oracle`](https://github.com/sakiladb/oracle):

```shell
docker run -d -p 1521:1521 sakiladb/oracle:latest
sq add 'oracle://sakila:p_ssW0rd@localhost:1521/SAKILA' --handle @sakila_ora
```

The image uses Oracle Database Free with the Sakila sample schema. Startup can
take several minutes; wait until the database is accepting connections before
running `sq ping @sakila_ora` or integration tests.

### Requirements

No Oracle Instant Client is required. The driver speaks Oracle Net in pure Go.

## Related

- [Sakila test databases](https://github.com/neilotoole/sq/blob/master/docs/SAKILA.md)
