---
title: "SQL Server"
description: "SQL Server"
draft: false
images: []
weight: 4030
toc: true
url: /docs/drivers/sqlserver
aliases:
  - /docs/driver/sql-server
  - /docs/drivers/sql-server
---

The `sq` SQL Server driver implements connectivity for
Microsoft [SQL Server](https://www.microsoft.com/en-us/sql-server).
The driver implements all optional driver features.

## Add source

Use [`sq add`](/docs/cmd/add) to add a source. The location argument should
start with `sqlserver://`. For example:

```shell
$ sq add 'sqlserver://sakila:p_ssW0rd@localhost?database=sakila' --handle @sakila/ms
```

`--handle` is optional. Without it, `sq` [makes a handle](/docs/cmd/add) from the database name, such
as `@sakila`.

## SQL scripts

Use [`sq sql --script`](/docs/cmd/sql#sql-scripts) to run a SQL script, such as one that SQL Server
Management Studio (SSMS) generates:

```shell
$ sq sql --src @sakila/ms --script schema.sql
```

As in `sqlcmd` and SSMS, a line with only `GO` ends a batch, and the server gets each batch as a
whole. `GO 5` runs the batch five times. A script without `GO` is one batch. If a batch has several
queries, all their results are printed:

```shell
$ cat people.sql
CREATE TABLE person (id INT CONSTRAINT person_pk PRIMARY KEY, name VARCHAR(50));
GO
CREATE PROCEDURE report AS
  SELECT * FROM person;
  SELECT count(*) AS n FROM person;
GO
INSERT INTO person VALUES (1, 'Alice'), (2, 'Bob');
EXEC report;
GO

$ sq sql --src @sakila/ms --script people.sql
id  name
1   Alice
2   Bob
n
2
3 statements executed, 2 rows affected
```

The summary and the errors count each batch as one statement. If it's known, an error in a batch
shows the line where it is:

```shell
$ cat more.sql
INSERT INTO person VALUES (3, 'Carol');
INSERT INTO person VALUES (1, 'Alice');
INSERT INTO person VALUES (4, 'Dan');
GO
EXEC report;

$ sq sql --src @sakila/ms --script more.sql
sq: sql: more.sql:2: statement 1 failed (0 completed): ERROR 2627: mssql: Violation of PRIMARY KEY constraint 'person_pk'. Cannot insert duplicate key in object 'dbo.person'. The duplicate key value is (1). (2627)
```

- Usually, a statement that fails doesn't end its batch: the server goes on with the next one, as
  it does here with the `INSERT` of Dan. The script stops after that batch, as with `sqlcmd -b`.
- To make a script all or nothing, begin it with `BEGIN TRANSACTION`, and end it with `COMMIT` in a
  batch of its own, after a `GO`. Within one batch, the server can go on after an error and still
  get to the `COMMIT`.
- `USE`, `SET` and temporary tables last for the rest of the script. Variables last only until the
  next `GO`.
- The output of `PRINT`, and other messages that aren't errors, are only in the
  [log](/docs/config#logging), at level `DEBUG`.
- After `SET NOCOUNT ON`, the server doesn't say how many rows were changed, so they aren't
  counted. The rows of an `OUTPUT` clause are counted only if that statement is the first in its
  batch.
- If a batch has an `EXEC`, or calls a procedure without it, an error in it shows the line where the
  batch starts. The server has a line number for the error, but doesn't say whether that's a line of
  the batch or of other SQL that the batch ran, such as the string in `EXEC('SELECT 1/0')`. The line
  can still be wrong if a trigger runs SQL in a string.
- If the connection is lost while a batch runs, that batch counts as failed, but the server may have
  completed it. This includes a `COMMIT`.
- If you stop `sq` with `Ctrl-C`, it asks the server to stop the batch that's running, and the rest of
  the script doesn't run. The changes of the statements before it are kept, unless they're in a
  transaction. See [Interrupted writes](#interrupted-writes).
- After `SET NOEXEC ON`, the server doesn't run the batches that follow, but `sq` counts them as
  executed. If the `COMMIT` of a transaction is one of them, the script fails with "transaction not
  committed". The same goes for `PARSEONLY`, `FMTONLY` and the `SHOWPLAN` settings.
- Other commands of `sqlcmd`, such as `:r` and `:setvar`, are an error. So is a line with only
  `QUIT`, `RESET` or `ED`, which `sqlcmd` takes for a command even without the colon. If it's a name,
  quote it, as in `[reset]`. `sq` doesn't replace variables such as `$(name)`.
- Double quotes are for names, and not for strings, as in SSMS.
- The script must be in UTF-8. SSMS can save a script in another encoding, such as UTF-16, which is
  an error.
- The server compiles a whole batch before it runs any of it. With tens of thousands of `INSERT`
  statements, this takes minutes. Put a `GO` after every thousand or so.

## Interrupted writes

If you stop a write with `Ctrl-C`, `sq` asks SQL Server to stop the statement, and waits for up to 8
seconds for that to happen. It can take that long if the server has to undo many changes. Press
`Ctrl-C` again to exit without waiting.

```shell
$ sq sql --src @sakila/ms 'INSERT INTO account SELECT * FROM big_table'
^CWaiting for SQL Server to cancel the statement
sq: canceled: the write may have been saved
```

Usually, SQL Server confirms that it got the request. But that doesn't tell `sq` whether the statement
was stopped, or had just finished. So check the table if you see this message. Usually, a statement
that was still running has changed nothing: the server undoes what it did.

What `sq` prints depends on what you stop:

- **A write:** usually `canceled: the write may have been saved`, as above. This includes a transaction
  that's all in one argument to `sq sql`. If `sq` knows that nothing was saved, because the server didn't
  get the statement, it prints only `canceled`. If the write finished before `sq` could stop it, the
  output can be the same as if you hadn't.
- **[`--insert`](/docs/output#insert):** `canceled`. It uses a transaction, so no rows are saved. There
  are two cases in which `sq` says that the write may have been saved. If you stop it while the server
  commits that transaction, `sq` waits for the outcome, but the server may not answer in time. And if
  you stop it while a trigger runs, the trigger can have rolled back the transaction itself. What it
  writes after that is saved, although the rows aren't.
- **A [script](#sql-scripts):** the statement that was interrupted, as in `script.sql:4: statement 2
  interrupted (1 completed)`. The changes of statement 2 may have been saved. If a transaction is still
  open at that point, the server undoes everything since that began.
- **A query:** `canceled`. `sq` can't tell if a function, or an `OPENQUERY`, writes something, and treats
  it as a query.

## Notes

### Active schema & catalog

SQL Server supports the concepts of [schema and catalog](/docs/concepts/#schema--catalog).

When executing a `sq` query, you can use `--src.schema` to specify the active schema
(or catalog.schema).

```shell
$ sq src
@sakila/ms

$ sq --src.schema=INFORMATION_SCHEMA '.TABLES'
TABLE_CATALOG  TABLE_SCHEMA          TABLE_NAME              TABLE_TYPE
sakila         dbo                   rental                  BASE TABLE
sakila         dbo                   customer_list           VIEW
sakila         dbo                   film_list               VIEW
# output truncated ^^
```

When `--src.schema` is provided, `sq` explicitly renders the schema name in the generated SQL query.
So, the query above would be rendered to:

```sql
SELECT * FROM "INFORMATION_SCHEMA"."TABLES"
```

When `--src.schema` is not provided, `sq` doesn't explicitly render a schema
name in the SQL query. The following two queries return the same results,
but are rendered differently:

```sql
-- $ sq '.actor'
SELECT * FROM "actor"

-- $ sq --src.schema=dbo '.actor'
SELECT * FROM "dbo"."actor"
```

When inspecting a single table, `sq inspect` looks in the selected schema. Without an override,
SQL Server resolves the name in the user's default schema first, then in `dbo`. This determines
which table `sq` describes when two schemas contain a table with the same name.

#### Native SQL and the default schema

For databases such as [Postgres](/docs/drivers/postgres), `sq` implements `--src.schema` by setting
the connection's default schema, as well as adding the schema name to the SQL. On SQL Server, the
default schema is a property of the DB user, and [can't be set per connection](https://stackoverflow.com/questions/48506918/is-it-possible-to-change-the-default-schema).

The [SLQ](/docs/concepts#slq) builtin `schema()` returns the schema you set, but SQL Server itself
still uses the user's default schema:

```shell
$ sq -H --src.schema=INFORMATION_SCHEMA 'schema()'
INFORMATION_SCHEMA

$ sq sql -H --src.schema=INFORMATION_SCHEMA 'SELECT SCHEMA_NAME()'
dbo
```

So in native SQL, a table name without a schema refers to the user's default schema, and then to
`dbo`, whatever `--src.schema` says. In native SQL, include the schema, as in `sales.actor`.

`--insert` and the `sq tbl` commands add the schema you set to their statements, so they change the
table in that schema. This applies to `--src.schema`, which `sq tbl` doesn't have, and to the
source's `schema` field.

### UUID

A `UNIQUEIDENTIFIER` column is reported as kind `uuid`, and its values are read as canonical
lowercase text. When `sq` creates a table with a `uuid` column, it uses `UNIQUEIDENTIFIER`.

SQL Server orders `UNIQUEIDENTIFIER` values by their trailing bytes first, not by their text. So
sorting by a `UNIQUEIDENTIFIER` column does not give creation order for time-ordered UUIDs such as
v7, even though the text of those UUIDs sorts in creation order.

### Inspect field provenance

`sq inspect` populates the fields below from SQL Server system catalog
views and the `sp_spaceused` system procedure.

#### Source-level fields

| Field             | Source                                                                                                                                                                                   |
| ----------------- | ---------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `name`, `catalog` | `DB_NAME()`                                                                                                                                                                              |
| `schema`          | Schema override or `SCHEMA_NAME()` (default schema for the connected user)                                                                                                               |
| `user`            | not populated                                                                                                                                                                            |
| `db_product`      | `@@VERSION` (full descriptive string)                                                                                                                                                    |
| `db_version`      | `SERVERPROPERTY('ProductVersion')` (numeric, e.g. `15.0.4123.1`)                                                                                                                         |
| `size`            | `SUM(CAST(size AS BIGINT)) * 8192` over `sys.master_files WHERE database_id = DB_ID()`: total bytes of the data and log files (`size` is in 8 KB pages), excluding memory-optimized data |

#### Per-table fields

| Field                | Source                                                                                                                                                                 |
| -------------------- | ---------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `row_count` (tables) | `sp_spaceused 'tbl'`                                                                                                                                                   |
| `row_count` (views)  | live `SELECT COUNT_BIG(*)`, or `sp_spaceused` for an indexed view; `null` if the count fails, such as when the login can't read the view, or an object it uses is gone |
| `size`               | `sp_spaceused 'tbl'` (reserved / data / index breakdown)                                                                                                               |
