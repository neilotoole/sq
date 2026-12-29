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

See the [driver comparison](/docs/drivers#databases) for the Oracle versions tested in CI.
CI tests 26ai against Oracle AI Database 26ai Free, and 21c against Oracle Database 21c Express
Edition.

19c is not tested. It's the most widely deployed Oracle release, but it has no free edition, so
there's no public image of it for CI to test against.

The closest version tested is 21c. Like 19c, it lacks 26ai features such as the `VECTOR` type and
SQL `BOOLEAN`. One known difference is that 21c has the native `JSON` type, which 19c doesn't.

## Add source

Use [`sq add`](/docs/cmd/add) to add an Oracle source.

```shell
$ sq add 'oracle://user:password@host:1521/service_name'
```

For the [Sakila Oracle test image](https://hub.docker.com/repository/docker/sakiladb/oracle/general):

```shell
$ sq add 'oracle://sakila:p_ssW0rd@localhost:1521/SAKILA' --handle @sakila/ora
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
$ sq add 'oracle://user:password@host:1521/service_name?SSL=true'
$ sq add 'oracle://user:password@host:1521/service_name?CONNECTION%20TIMEOUT=30'
```

Quote the location string when it contains `?`, `&`, spaces, or shell-special
characters.

`TNSNAMES.ora` aliases and Kerberos are not handled by `sq` directly. Use an
Oracle URL location for `sq add`.

## Compilation errors

If a procedure, function, package, trigger or type has compilation errors, Oracle still creates it.
`sq sql` then reports the first error:

```shell
$ sq sql --src @sakila/ora 'CREATE PROCEDURE p AS BEGIN nope; END;'
sq: procedure P has compilation errors: line 1: PLS-00201: identifier 'NOPE' must be declared
```

## SQL scripts

Use [`sq sql --script`](/docs/cmd/sql#sql-scripts) to run a SQL script. As in SQL\*Plus, a statement
ends at a semicolon, and one that has PL/SQL ends at a line with only a `/`:

```shell
$ cat people.sql
CREATE TABLE person (id NUMBER, name VARCHAR2(20));

CREATE TRIGGER person_bi BEFORE INSERT ON person FOR EACH ROW
BEGIN
  :new.name := UPPER(:new.name);
END;
/

INSERT INTO person VALUES (1, 'Alice');
INSERT INTO person VALUES (2, 'Bob');
COMMIT;
SELECT * FROM person ORDER BY id;

$ sq sql --src @sakila/ora --script people.sql
ID  NAME
1   ALICE
2   BOB
6 statements executed, 2 rows affected
```

In Oracle, a transaction starts with the first change, without a `BEGIN`. It ends at a `COMMIT` or
`ROLLBACK`, and Oracle also commits it at each DDL statement, such as `CREATE TABLE`. Unlike
SQL\*Plus, `sq` doesn't commit at the end of the script. If the script's last changes aren't
committed, that's an error, and they're undone:

```shell
$ cat more.sql
INSERT INTO person VALUES (3, 'Carol');

$ sq sql --src @sakila/ora --script more.sql
sq: sql: more.sql: transaction not committed
```

Some statements that don't change any rows start a transaction too, so a script with one of them
also needs a `COMMIT` or `ROLLBACK` after it:

- `EXPLAIN PLAN`, `SELECT ... FOR UPDATE` and `LOCK TABLE`.
- `SET TRANSACTION`, `SET CONSTRAINTS` and `SAVEPOINT`.
- A query over a database link.
- Any query, after `ALTER SESSION SET ISOLATION_LEVEL = SERIALIZABLE`.

If a script fails or is canceled, `sq` rolls back what it hasn't committed. If the server doesn't
respond within 10 seconds, `sq` closes the connection, and then the server rolls back.

These are different from SQL\*Plus:

- SQL\*Plus commands, such as `SET`, `PROMPT`, `REM`, `@file` and `EXEC`, are an error.
- So is a `/` after a statement that has already ended. SQL\*Plus would run that statement again.
- `&name` isn't replaced. In a string, `&` has no special meaning.
- A blank line doesn't end a statement. Neither does a semicolon or `/` in a string or a comment.
- The last statement doesn't need a semicolon or `/`.
- If a procedure, function, package, trigger or type that the script creates has compilation errors,
  the rest of the script still runs, and then `sq` reports the first error. `sq` can miss that error
  if PL/SQL in the script changes `CURRENT_SCHEMA`, as with `EXECUTE IMMEDIATE`, because it then
  looks for the object in the wrong schema. An `ALTER SESSION` statement in the script is fine.
- The output of `DBMS_OUTPUT` isn't shown.
- In a string with a Windows line ending, the carriage return is kept. SQL\*Plus drops it.
- A query that starts with two parentheses, or with a space after the first, fails with `ORA-00900`,
  as `((SELECT 1 FROM dual))` does. The client library, `go-ora`, doesn't recognize it as a query.

The rows that a PL/SQL block changes aren't in the count of affected rows, because Oracle doesn't
report them.

## Notes

### Object types

`sq` can't read a column of an object type, `VARRAY` or nested table, because `go-ora` can't. A query
that returns one is an error. Select its attributes, or use `TABLE()`.

### Schema and catalog

Oracle doesn't map cleanly onto the [catalog and schema](/docs/concepts#schema--catalog) hierarchy.
In a multitenant Oracle database (optional from 12c, the only kind from 21c), the database server
runs a _container database_ (CDB), which holds one or more _pluggable databases_ (PDBs). Each PDB
has its own users, schemas and tables. In `sq`:

- **Catalog**: the PDB that the source connects to. `catalog()` returns its name. `sq inspect
  --catalogs` lists it as the only catalog, and `sq inspect --schemata` reports it as the catalog of
  each schema. In a non-CDB database (supported up to 19c), the catalog is the database itself.
- **Schema**: the objects owned by an Oracle user, named after that user. `schema()` returns the
  session's current schema, which defaults to the connected user. `sq` can list schemas, but can't
  create or drop them, because Oracle does that with `CREATE USER` and `DROP USER`.

To use another schema, set the source's `schema` field, or use `--src.schema` for one command. `sq`
makes it the session's current schema, with `ALTER SESSION SET CURRENT_SCHEMA`. So native SQL,
`schema()` and `--insert` use it too. The `sq tbl` commands don't have a `--src.schema` flag, but
they use the `schema` field. The user's privileges don't change. If the schema doesn't exist, `sq`
can't open the source.

To work with another PDB, add a source whose URL names that PDB's service. Oracle SQL can't qualify
a table name with a catalog, and an ordinary user can't switch PDB within a session.

The service name only tells the listener which PDB to connect to, so it can differ from the catalog
name. Each PDB has a default service with the PDB's name, but a DBA can add services with other
names.

Unquoted Oracle identifiers are stored uppercase. `sq` follows that convention
when rendering quoted identifiers, so table and column names created through
`sq` are typically visible in uppercase in Oracle metadata.

Cross-source operations such as `--insert=@dest.tbl` from an Oracle source
to a case-sensitive destination (Postgres, ClickHouse) translate column
names case-insensitively against the destination table's actual columns
before quoting them, so Oracle's UPPERCASE column names match the
destination's stored case (typically lowercase) transparently.

### Metadata visibility

`sq inspect` describes the session's current schema. The connected user must have access to the
objects in that schema. A `catalog` field in the source configuration has no effect on Oracle
table names.

`sq inspect` and `sq diff` list tables and views using `ALL_TABLES`, `ALL_MVIEWS`, and
`ALL_VIEWS`, filtered by owner. A materialized view counts as one view, even though its
container table also appears in `ALL_TABLES`. When inspecting a single table or view,
`sq` looks up its type in `ALL_OBJECTS` for the same owner.

`sq inspect` doesn't list or describe **synonyms**. Queries can use them, and `--insert` can write to
a table through a synonym that's in the current schema. A public synonym isn't in that schema, so
`--insert` creates a table of that name there instead.

`--dbprops` and verbose JSON or YAML report the initialization parameters in `V$PARAMETER`.
Without access to that view, the map contains `db_name` and `current_schema` from `SYS_CONTEXT`
and `version` when it can be read from `V$INSTANCE` or `V$VERSION`.

### Inspect field provenance

`sq inspect` populates the fields below from the Oracle data dictionary.
These fields are available to ordinary users.

#### Source-level fields

| Field            | Source                                                                                              |
| ---------------- | --------------------------------------------------------------------------------------------------- |
| `name`, `schema` | Schema override or `SYS_CONTEXT('USERENV', 'CURRENT_SCHEMA')`                                       |
| `catalog`        | `SYS_CONTEXT('USERENV', 'DB_NAME')` (PDB name in a multitenant database)                            |
| `user`           | `SYS_CONTEXT('USERENV', 'SESSION_USER')`                                                            |
| `db_product`     | `BANNER` from `V$VERSION`                                                                           |
| `db_version`     | `VERSION_FULL` from `PRODUCT_COMPONENT_VERSION`, falling back to `V$INSTANCE.VERSION` or the banner |
| `size`           | `SUM(bytes)` over `USER_SEGMENTS`, omitted when the selected owner differs from the connected user  |

#### Per-table fields

| Field                                    | Source                                                                                                               |
| ---------------------------------------- | -------------------------------------------------------------------------------------------------------------------- |
| `row_count` (tables, materialized views) | `ALL_TABLES.NUM_ROWS` for the table or materialized view container, with a live `COUNT(*)` if statistics are missing |
| `row_count` (views)                      | Live `COUNT(*)` on the view                                                                                          |
| `size` (tables, materialized views)      | `SUM(bytes)` from `USER_SEGMENTS` for the matching segment, available only for the connected user's objects          |
| `size` (views)                           | Omitted because views have no underlying segment                                                                     |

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
- `VECTOR` columns use the form in `ALL_TAB_COLS.VECTOR_INFO`, which includes the storage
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

`default_value` is the SQL expression from `ALL_TAB_COLS.DATA_DEFAULT`. `sq` trims trailing
whitespace and keeps the line ending that terminates a trailing SQL line comment. It includes
explicit `DEFAULT NULL` when Oracle records it. For `DEFAULT ON NULL`, it reports the expression
alone. Reconstructing the `ON NULL` clause is tracked in [#745](https://github.com/neilotoole/sq/issues/745).

Identity columns have `identity: true`, and virtual columns report their expression in
`generated_expr`.

### SQL rendering

Oracle SQL rendering differs from several other SQL drivers:

- Bind placeholders use Oracle's numbered form: `:1`, `:2`, `:3`, and so on.
- `rownum()` renders as `row_number() OVER (ORDER BY ...)`, using the query's own `ORDER BY`. `sq`
  doesn't use Oracle's `ROWNUM`, because Oracle assigns it _before_ it sorts the rows, which would
  give the wrong row numbers.
- `catalog()` renders as `SYS_CONTEXT('USERENV', 'DB_NAME')`, which yields
  the PDB name in multitenant deployments and the database name in non-CDB
  deployments. `schema()` renders as `SYS_CONTEXT('USERENV', 'CURRENT_SCHEMA')`.
- `avg()` is wrapped in `CAST(... AS BINARY_DOUBLE)`, and `sum()` in `CAST(... AS NUMBER(38, 6))`,
  so that they return a `float` and a `decimal`, as on other databases. The cost is that a sum is
  rounded to 6 decimal places, and fails if it has more than 32 digits before the decimal point. For
  an exact sum, use native SQL.
- Row ranges render using `OFFSET ... FETCH NEXT ... ROWS ONLY`, syntax that
  Oracle added in 12c. When a row range has no explicit sort, `sq` adds an
  Oracle-compatible `ORDER BY` expression before the row range.
- Scalar selections that need a table source use `FROM DUAL` where required.
- The `AS` keyword is stripped from table-alias positions in `FROM`/`JOIN`
  clauses (e.g. `FROM "tbl" AS "alias"` becomes `FROM "tbl" "alias"`).
  Oracle accepts `FROM tbl alias` but rejects `FROM tbl AS alias`. Column
  aliases (e.g. `SELECT col AS alias`) are unaffected.

### Column aliases before 23ai

Before Oracle 23ai, `group_by` and `having` can't refer to an alias defined in the
same `SELECT`. For example, with `count:n`, use `_count(*)` in the filter.

```shell
$ sq '.payment | .customer_id, count:n | group_by(.customer_id) | having(_count(*) > 40)'
```

For a computed group key such as `.amount + .staff_id:k`, put the calculation in a
subquery. The range `.[0:]` keeps all rows and makes `k` an input column for the
outer query. This uses the query's one allowed row range.

```shell
$ sq '.payment | .amount + .staff_id:k | .[0:] | .k, count:n | group_by(.k)'
```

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

### Dates and time zones

Oracle's `DATE` and `TIMESTAMP` types have no time zone. `sq` reads their values as UTC, whatever
time zone the Oracle server is in, so the clock time that you see is the one in the table.
`TIMESTAMP WITH TIME ZONE` and `TIMESTAMP WITH LOCAL TIME ZONE` values represent an instant, and
`sq` preserves it.

If a source's `DATE` and `TIMESTAMP` values are in another time zone, name that zone with the
`SERVER LOCATION` parameter. Use an [IANA time zone](https://www.iana.org/time-zones) name. `sq`
returns an error for anything else, such as a misspelled name or an offset like `-05:00`:

```shell
$ sq add 'oracle://user:password@host:1521/service_name?SERVER%20LOCATION=America/New_York'
```

Two things to know before you set `SERVER LOCATION`:

- It applies only when reading. When writing to a `DATE` or `TIMESTAMP` column, `sq` stores the
  value's clock time as is, without converting it to that zone.
- The zone's daylight saving rules apply. A clock time that the zone skips, such as
  `2024-03-10 02:30:00` in `America/New_York`, is read as a different clock time.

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
$ docker run -d -p 1521:1521 sakiladb/oracle:latest
```

The image uses Oracle Database Free with the Sakila sample schema. Startup can
take several minutes. Once the database accepts connections, [add it as a source](#add-source), and
check it with `sq ping @sakila/ora`.

### Requirements

No Oracle Instant Client is required. The driver speaks Oracle Net in pure Go.

## Related

- [Sakila test databases](https://github.com/neilotoole/sq/blob/master/docs/SAKILA.md)
