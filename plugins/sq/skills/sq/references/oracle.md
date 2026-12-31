# Oracle (`oracle` driver)

[Oracle Database](https://www.oracle.com/database/) over Oracle Net. Pure-Go
[go-ora](https://github.com/sijms/go-ora): no Oracle Instant Client, OCI, or CGo.

**Canonical docs:** [Oracle driver](https://sq.io/docs/drivers/oracle/)

## Experimental

The Oracle driver is **experimental**; behavior may change. Prefer reporting issues via
[sq issues](https://github.com/neilotoole/sq/issues/new/choose).

## Supported versions

- **26ai** (formerly 23ai, version 23.26) and **21c**: tested in CI, using the
  [sakiladb/oracle](https://github.com/sakiladb/oracle) images (tags `23` and `21`).
- **19c**: not tested (no free edition, so no public CI image). 21c is the closest tested
  version: like 19c, it lacks 26ai features such as `VECTOR` and SQL `BOOLEAN`. 21c does have the
  native `JSON` type, which 19c lacks.

## Add a source

Location string should start with **`oracle://`**. Use [`sq add`](https://sq.io/docs/cmd/add)
with **`-p`** so the password is prompted rather than embedded in the URL:

```shell
sq add -p 'oracle://user@host:1521/service_name'
```

Sakila test image (its well-known test password is fine inline):

```shell
sq add 'oracle://sakila:p_ssW0rd@localhost:1521/SAKILA' --handle @sakila_ora
```

Quote the URL when it contains `?`, `&`, spaces, or shell-special characters. Query
parameters (SSL, wallet, timeouts) pass through to `go-ora`, e.g.
`?SSL=true` or `?CONNECTION%20TIMEOUT=30`.

`TNSNAMES.ora` aliases and Kerberos are not handled by `sq` directly; use an Oracle URL
for `sq add`.

## Schema and catalog

- **Schema** in `sq` is the connected Oracle user, or the schema that `--src.schema` or the source's
  `schema` field names. It's the session's `CURRENT_SCHEMA`, so native SQL and `schema()` follow it.
- **Catalog** is the database/PDB name (`DB_NAME`); the URL **service name** routes the
  connection but is not the catalog itself.
- Unquoted identifiers are stored **uppercase** in Oracle; cross-source inserts to
  case-sensitive destinations (Postgres, ClickHouse) map column names case-insensitively.

## Compilation errors

If `sq sql 'CREATE PROCEDURE ...'` fails with `has compilation errors`, Oracle has still created the
object. Use `CREATE OR REPLACE` to fix it.

## SQL scripts

Run a script with `sq sql --src @or --script schema.sql`. A statement ends at a semicolon, or, if it
has PL/SQL, at a line with only `/`. Oracle starts a transaction at the first change, so a script
that changes rows needs a final `COMMIT;`. Without one, the script fails with
`transaction not committed`, and those changes are undone. That applies to `EXPLAIN PLAN`,
`SELECT ... FOR UPDATE`, `LOCK TABLE`, `SET TRANSACTION`, `SET CONSTRAINTS` and queries over a
database link too. DDL commits what came before it.

SQL\*Plus commands (`SET`, `PROMPT`, `REM`, `@file`, `EXEC`, `SHOW ERRORS`) are an error, and so is
a `/` after a statement that has already ended. Remove them first. `&name` isn't replaced. If a
procedure, package or trigger has compilation errors, the script fails after its last statement.
`DBMS_OUTPUT` isn't shown. A query that starts with `((`, or with a space after the first `(`, fails
with `ORA-00900`: start it with `SELECT` or `(SELECT`.

## Behavior notes (summary)

- Bind placeholders render as `:1`, `:2`, and so on.
- Empty strings are treated as `NULL` in Oracle.
- Booleans are stored as `NUMBER(1,0)`.
- `DATE` and `TIMESTAMP` have no time zone, and are read as UTC with the clock time unchanged. If
  the values are in another zone, add `?SERVER%20LOCATION=America/New_York` (an IANA name, not an
  offset) to the location. It affects reads only.
- `sq tbl` column-kind alteration is not implemented for Oracle yet.
- `sq inspect` doesn't list synonyms. Queries can use them, and `--insert` can write through one in the
  current schema, but not through a public synonym: it creates a table of that name instead.
- A query that returns a column of an object type, `VARRAY` or nested table is an error. Select its
  attributes, or use `TABLE()`.

Local dev: `docker run -d -p 1521:1521 sakiladb/oracle:latest` (startup can take several
minutes).
