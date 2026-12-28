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

When `sq`'s jq-like query language ([SLQ](/docs/concepts#slq)) isn't expressive enough,
you can use `sq sql` to execute DB-native SQL queries or statements.

```shell
$ sq sql 'SELECT * FROM actor WHERE actor_id < 5'
```

The SQL can have several statements. They run in order, as in a [SQL script](#sql-scripts), and all
their results are printed:

```shell
$ sq sql "CREATE TABLE person (id INT, name TEXT);
INSERT INTO person VALUES (1, 'Alice'), (2, 'Bob');
SELECT * FROM person"
id  name
1   Alice
2   Bob
3 statements executed, 2 rows affected
```

If a statement fails, the changes of the statements before it are kept, on Postgres too. To undo
them, put the statements between `BEGIN` and `COMMIT`, if the database has transactions. See
[errors and transactions](#errors-and-transactions).

With `--insert`, the SQL must be a single query.

## Active source & schema

The `sql` command works similarly to the root [`sq`](/docs/cmd/sq) command.
You can override the [active source](/docs/source#active-source) for the query using [`--src`](/docs/source#source-override),
and override the active [catalog/schema](/docs/concepts#schema--catalog) using [`--src.schema`](/docs/source#override-the-schema).

Here's an example tying these together:

```shell
$ sq sql --src @sakila/pg12 --src.schema sakila.information_schema \
'select table_catalog, table_schema, table_name, table_type from tables'
table_catalog  table_schema          table_name                             table_type
sakila         pg_catalog            pg_statistic                           BASE TABLE
sakila         pg_catalog            pg_type                                BASE TABLE
sakila         public                actor                                  BASE TABLE
sakila         pg_catalog            pg_foreign_server                      BASE TABLE
sakila         pg_catalog            pg_authid                              BASE TABLE
sakila         pg_catalog            pg_shadow                              VIEW
sakila         pg_catalog            pg_statistic_ext_data                  BASE TABLE
[...]
```

## SQL scripts

Use `--script` to run a SQL script, such as one that creates and fills a database. It can be of any
length. The script must be in the source's own SQL dialect, which for Cassandra is CQL. All of
`sq`'s [SQL databases](/docs/drivers) support this. Some have notes of their own:
[rqlite](/docs/drivers/rqlite#sql-scripts), [Postgres](/docs/drivers/postgres#sql-scripts),
[SQL Server](/docs/drivers/sqlserver#sql-scripts),
[MySQL and MariaDB](/docs/drivers/mysql#sql-scripts),
[ClickHouse](/docs/drivers/clickhouse#sql-scripts), [Oracle](/docs/drivers/oracle#sql-scripts),
[Databricks](/docs/drivers/databricks#sql-scripts),
[Cassandra](/docs/drivers/cassandra#cql-scripts) and
[BigQuery](/docs/drivers/bigquery#sql-scripts).

```shell
$ sq add --driver sqlite3 hello.db
@hello  sqlite3  hello.db

$ sq sql --script schema.sql
79 statements executed, 0 rows affected
```

With `--script -`, `sq` reads the script from `stdin`:

```shell
$ sq sql --src @hello --script - < schema.sql
```

Without `--script -`, input on `stdin` is a [data source](/docs/query#stdin), and not SQL. If `sq`
runs where `stdin` is an empty pipe, as in some job runners, add `</dev/null`.

### Results

If a script has queries, their results are printed in order, and the summary goes to `stderr`. The
number of affected rows is the total that the statements report, including any rows that the script
then rolls back. Rows that a procedure, an `EXECUTE` statement or the `WITH` clause of a query
changes aren't counted, except on SQL Server and BigQuery, where the rows of a procedure or an
`EXECUTE` are. On SQL Server, each batch counts as one statement.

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

With `--json`, each result is an array of its own, and `jq` reads one after the other. With `--html`
and `--xml`, each result is a document of its own. An `--xlsx` file can hold only one result.

If you pipe the output to a command that exits early, such as `head`, the script stops when it next
has output to write. Statements without output still run until then.

### Progress

If a script takes more than two seconds, `sq` shows a progress bar in the terminal, with how much of
the script has run:

```text
Execute script     ∙∙∙∙∙∙∙∙∙∙∙∙∙∙∙∙∙∙∙∙     232.8 MB / 279.8 MB 83.2%   2s
```

The percentage is of the script's size, and not of the time it takes. A short statement can be slow,
such as one that creates an index. If the script comes from a pipe, `sq` can't know its size, and
shows the number of statements instead.

### Errors and transactions

The script stops at the first statement that fails. The error shows where it is:

```shell
$ cat more.sql
INSERT INTO person VALUES ('Carol');
INSERT INTO persons VALUES ('Dan');

$ sq sql --script more.sql
sq: sql: more.sql:2: statement 2 failed (1 completed): no such table: persons
```

`sq` runs the script's statements as written, and adds no transactions, so here Carol is still
inserted. To make it all or nothing, begin the script with `BEGIN;` and end it with `COMMIT;`. Then
a failure undoes everything. A script that begins a transaction but never commits it is an error,
and its changes are undone. MySQL and MariaDB
[commit at some statements](/docs/drivers/mysql#sql-scripts), such as `CREATE TABLE`, even within a
transaction. ClickHouse has no transactions by default, and Cassandra has only batches, so there, what
ran before a failure stays. That's so for rqlite too: it runs each statement in its own transaction,
and `BEGIN` or `COMMIT` in a script is [an error](/docs/drivers/rqlite#sql-scripts). On SQL Server,
begin with `BEGIN TRANSACTION`, and put `COMMIT` in
[a batch of its own](/docs/drivers/sqlserver#sql-scripts). Databricks needs `BEGIN TRANSACTION` too,
and [limits what a transaction can do](/docs/drivers/databricks#transactions-in-a-script), as
[BigQuery does](/docs/drivers/bigquery#transactions-in-a-script).

In Oracle, a transaction starts with the first change, without a `BEGIN`, so a script that changes
rows [needs a final `COMMIT;`](/docs/drivers/oracle#sql-scripts). Oracle also commits at each DDL
statement, such as `CREATE TABLE`.

If the database reports an error, it has usually undone all of the statement's changes. There are
exceptions, such as `INSERT OR FAIL` in SQLite, a procedure in MySQL, and a `BEGIN ... END` block in
Databricks or BigQuery.

A statement with a `RETURNING` clause both changes data and returns rows. If `sq` can't write those
rows, such as when the disk is full, or you stop it with `Ctrl-C` before it has, the changes can
still be kept. If you need the rows, put the statement between `BEGIN;` and `COMMIT;`, so that its
changes are then undone.

A script holds SQL only. Commands of the database's own shell, such as `.mode` in `sqlite3` and
`duckdb`, `\connect` in `psql`, `source` in `mysql`, `:r` in `sqlcmd`, or `PROMPT` in SQL\*Plus, are
an error. The exceptions are `DELIMITER` in a script for MySQL or MariaDB, and `GO` in one for SQL
Server.

## Reference

{{< readfile file="sql.help.txt" code="true" lang="text" >}}
