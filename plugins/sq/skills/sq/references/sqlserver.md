# Microsoft SQL Server (`sqlserver` driver)

[SQL Server](https://www.microsoft.com/sql-server). Driver implements all optional `sq` features.

**Canonical docs:** [SQL Server driver](https://sq.io/docs/drivers/sqlserver/)

## Supported versions

SQL Server 2017, 2019 and 2022 are tested in CI, using the
[sakiladb/sqlserver](https://github.com/sakiladb/sqlserver) images.

## Add a source

Location string should start with **`sqlserver://`**. Use [`sq add`](https://sq.io/docs/cmd/add)
with **`-p`** so the password is prompted rather than embedded in the URL:

```shell
sq add -p 'sqlserver://user@localhost?database=dbname'
```

## SQL scripts

Run a script with `sq sql --src @ms --script schema.sql`. A line with only `GO` ends a batch, as in
`sqlcmd`, and `GO 5` runs it five times. Each batch counts as one statement. If a statement fails,
the server usually still runs the rest of its batch, and then the script stops. For all or nothing,
begin with `BEGIN TRANSACTION`, and put `COMMIT` in a batch of its own at the end. An error shows its
own line, but if the batch has an `EXEC`, it's the line where the batch starts. Commands of `sqlcmd`
fail, such as `:r`, and `QUIT`, `RESET` or `ED` on a line of its own. `$(name)` isn't replaced, and
`PRINT` output isn't shown. The script must be in UTF-8. Put a `GO` after every thousand or so
`INSERT` statements: the server is slow to compile huge batches.

If `sq` is interrupted during a write, it asks the server to stop the statement. It usually can't tell
whether that was in time, and prints `canceled: the write may have been saved`, or for a script, which
statement was interrupted. Check the table before you run the write again. `--insert` uses a transaction, so
`canceled` means that it saved no rows.

## Schema and catalog

SQL Server uses [schema and catalog](https://sq.io/docs/concepts/#schema--catalog) concepts. Use **`--src.schema`** when querying to target a schema (e.g. `INFORMATION_SCHEMA`, `dbo`).

`--src.schema` applies to SLQ, including the **`schema()`** builtin, but not to native SQL: an unqualified name in `sq sql` still refers to the **database user's default schema** (differs from Postgres). The destination of **`--insert`** and the tables of **`sq tbl`** are in the source's schema, if it has one set. Details: [SQL Server driver notes](https://sq.io/docs/drivers/sqlserver/).
