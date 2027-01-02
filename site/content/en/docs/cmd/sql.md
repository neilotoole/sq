---
title: "sq sql"
description: "Execute DB-native SQL query or statement"
group: query
draft: false
images: []
menu:
  docs:
    parent: "cmd"
toc: true
url: /docs/cmd/sql
---

Use `sq sql` to run SQL in the database's own dialect: for example, if `sq`'s query language
([SLQ](/docs/concepts#slq)) can't do what you need, or to create a table.

```shell
$ sq sql 'SELECT * FROM actor WHERE actor_id < 5'
```

The SQL can have several statements. They run in order, as in a [SQL script](#sql-scripts), and all
their results are printed. Here, they create a table in a new SQLite database:

```shell
$ sq add --driver sqlite3 --active hello.db
@hello  sqlite3  hello.db

$ sq sql "CREATE TABLE pet (id INT, name TEXT);
INSERT INTO pet VALUES (1, 'Rex'), (2, 'Tom');
SELECT * FROM pet"
id  name
1   Rex
2   Tom
3 statements executed, 2 rows affected
```

If a statement fails, the changes of the statements before it are kept (on Oracle, only if they were
committed). To undo them instead, use a [transaction](#errors-and-transactions).

<span id="active-source--schema"></span>

## Source and schema

`sq sql` uses the [active source](/docs/source#active-source). To use another source, or another
[schema](/docs/concepts#schema--catalog), add [`--src`](/docs/source#source-override) or
[`--src.schema`](/docs/source#override-the-schema):

```shell
$ sq sql --src @sakila/pg --src.schema information_schema \
"SELECT table_name, table_type FROM tables
WHERE table_schema = 'public' ORDER BY table_name LIMIT 4"
table_name  table_type
actor       BASE TABLE
actor_info  VIEW
address     BASE TABLE
category    BASE TABLE
```

On SQL Server, `--src.schema` doesn't change the schema that your SQL uses, so put the schema in the
SQL instead. See [SQL Server](/docs/drivers/sqlserver#native-sql-and-the-default-schema).

## Insert the results into a table

Use [`--insert`](/docs/output#insert) to write the results of a query to a table, in the same source
or another one. `sq` creates the table if it doesn't exist, except on
[Cassandra](/docs/drivers/cassandra#writes). Here, `@hello` is the active source:

```shell
$ sq sql --insert @hello.old_pet 'SELECT * FROM pet WHERE id < 2'
1 row inserted into @hello.old_pet
```

The SQL must be a single query.

## Prevent changes

With `--readonly`, `sq` opens a SQLite or DuckDB source read-only, so SQL can't change it by
mistake. **For other databases, the flag has no effect yet.** We're adding it to more drivers: see
[#2055](https://github.com/neilotoole/sq/issues/2055).

```shell
$ sq sql --readonly 'DELETE FROM pet'
sq: SQL stmt against @hello failed: DELETE FROM pet: attempt to write a readonly database
```

## SQL scripts

Use `--script` to run a SQL script, such as one that creates and fills a database. It can be of any
length, and must be in the source's own SQL dialect. This works with all of `sq`'s
[SQL databases](/docs/drivers), and most of their pages have a section on scripts:

```shell
$ cat people.sql
CREATE TABLE person (name TEXT);
INSERT INTO person VALUES ('Alice'), ('Bob');
SELECT * FROM person;
SELECT count(*) AS n FROM person;

$ sq sql --script people.sql
name
Alice
Bob
n
2
4 statements executed, 2 rows affected
```

A script holds only SQL, or CQL for Cassandra. Commands of the database's own client, such as
`.mode` in `sqlite3` or `\connect` in `psql`, are an error. The exceptions are:

- `DELIMITER` for [MySQL and MariaDB](/docs/drivers/mysql#sql-scripts).
- `GO` for [SQL Server](/docs/drivers/sqlserver#sql-scripts).
- `\restrict` and `\unrestrict` for [Postgres](/docs/drivers/postgres#sql-scripts). `pg_dump` writes
  them, and `sq` skips them.

### Run a script from a file or `stdin`

Use `--script FILE` to run a file, or `--script -` to read the script from `stdin`. For example,
there are several ways to copy the Postgres database `sales` to `@dest`, an empty Postgres database.
You can save a dump of it, and run the file:

```shell
$ pg_dump sales > sales.sql
$ sq sql --src @dest --script sales.sql
```

Or send the file to `stdin`:

```shell
$ cat sales.sql | sq sql --src @dest --script -
```

Or pipe the dump straight to `sq`, without a file:

```shell
$ pg_dump sales | sq sql --src @dest --script -
```

If `@dest` is the [active source](/docs/source#active-source), you don't need `--src`:

```shell
$ sq src @dest
@dest

$ sq sql --script sales.sql
```

If you pipe in a script, don't leave out `--script -`. Without it, `sq sql` needs the SQL as an
argument, and takes the input as [data to query](/docs/query#stdin), such as a CSV file.

### Results

The results are printed in order. If there are any, the summary goes to `stderr`, so it isn't in the
output if you redirect it to a file. If there are none, the summary goes to `stdout`.

What separates the results depends on the [format](/docs/output):

| Format              | Several results                                         |
| ------------------- | ------------------------------------------------------- |
| `--json`            | Each is an array of its own. The summary is JSON too    |
| `--yaml`            | Separated by `---`                                      |
| `--html` or `--xml` | Each is a document of its own                           |
| `--markdown`        | Separated by a blank line                               |
| `--vertical`        | Separated by a blank line, as the rows are              |
| `--xlsx`            | Each is a worksheet: `data`, `data2`, `data3` and so on |

The number of affected rows is the sum of what the database reports for each statement. It includes
rows that the script then rolls back. Most databases don't report the rows that a procedure or a
block changes, so the sum leaves those out. If the sum is zero, but the script has a statement like
that, the number is unknown: the summary leaves it out, or has `"rows_affected": null` in JSON. On
Postgres and SQL Server, that's also so for a `TRUNCATE`.

On SQL Server, `SET NOCOUNT ON` stops the server from reporting the number. `sq` then says that it's
unknown only if a batch starts with the statement that changes rows. If the `SET` or another statement
comes first in the batch, the number is zero.

If you pipe the output to a command that exits early, such as `head`, the script stops when it next
has output to write. Statements without output still run until then.

With `--xlsx`, `sq` writes the file once the script ends. Until then, the results are held in
memory, and every statement runs even if the file can't be written. But if a value is
[too long for a cell](/docs/output#xlsx), the script stops, as it does if a statement fails.

If a statement fails, `stdout` still gets an XLSX file if there are any results. Its last worksheet
can be incomplete. With `--output`, no file is written, unless it's a named pipe or a device. Those
work like `stdout`.

### Errors and transactions

The script stops at the first statement that fails. The error shows where it is:

```shell
$ cat more.sql
INSERT INTO person VALUES ('Carol');
INSERT INTO persons VALUES ('Dan');

$ sq sql --script more.sql
sq: sql: more.sql:2: statement 2 failed (1 completed): no such table: persons
```

On SQL Server, each batch counts as one statement, and the rest of a batch can still run after an
error. See [SQL Server](/docs/drivers/sqlserver#sql-scripts).

`sq` doesn't add a transaction, so here Carol is still inserted. To make the script all or nothing,
put a transaction in it:

```sql
BEGIN;
INSERT INTO person VALUES ('Carol');
INSERT INTO persons VALUES ('Dan');
COMMIT;
```

Now a failure undoes everything since the `BEGIN`. If the transaction is still open when the script
ends, that's an error, and its changes are undone.

How to do this depends on the database:

<div class="wide-table">

| Database                                                                                                                                         | All or nothing                                                                                                                                            |
| ------------------------------------------------------------------------------------------------------------------------------------------------ | --------------------------------------------------------------------------------------------------------------------------------------------------------- |
| SQLite, [DuckDB](/docs/drivers/duckdb#sql-scripts), [Postgres](/docs/drivers/postgres#sql-scripts)                                               | `BEGIN;` and `COMMIT;`                                                                                                                                    |
| [MySQL and MariaDB](/docs/drivers/mysql#sql-scripts)                                                                                             | `BEGIN;` and `COMMIT;`, but some statements, such as `CREATE TABLE`, commit what came before                                                              |
| [SQL Server](/docs/drivers/sqlserver#sql-scripts)                                                                                                | `BEGIN TRANSACTION`, with `COMMIT` in a batch of its own                                                                                                  |
| [Oracle](/docs/drivers/oracle#sql-scripts)                                                                                                       | No `BEGIN`. A script that changes rows needs a final `COMMIT;`, or it fails and they're undone. Statements such as `CREATE TABLE` commit what came before |
| [Databricks](/docs/drivers/databricks#transactions-in-a-script), [BigQuery](/docs/drivers/bigquery#transactions-in-a-script)                     | `BEGIN TRANSACTION;` and `COMMIT;`, with limits on what can be in between                                                                                 |
| [ClickHouse](/docs/drivers/clickhouse#sql-scripts), [Cassandra](/docs/drivers/cassandra#cql-scripts), [rqlite](/docs/drivers/rqlite#sql-scripts) | Not possible: what ran before the failure stays                                                                                                           |

</div>

### Insert many rows

`sq` sends each statement separately, so a script with an `INSERT` for each row can be slow. It's
fastest to put many rows in each `INSERT`. On SQLite, DuckDB, Postgres and MySQL, it also helps to put
the statements between `BEGIN;` and `COMMIT;`, because the database then saves the changes once, and
not after every statement.

### Progress

If a script takes more than two seconds, `sq` shows a progress bar in the terminal:

```text
Execute script     ∙∙∙∙∙∙∙∙∙∙∙∙∙∙∙∙∙∙∙∙     232.8 MB / 279.8 MB 83.2%   2s
```

The percentage is how much of the script has run, and not how much of the time has passed. A short
statement can be slow, such as one that creates an index. If the script comes from a pipe, `sq` can't
know its size, and shows the number of statements instead.

## Reference

{{< readfile file="sql.help.txt" code="true" lang="text" >}}
