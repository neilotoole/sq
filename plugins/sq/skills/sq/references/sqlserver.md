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

## Schema and catalog

SQL Server uses [schema and catalog](https://sq.io/docs/concepts/#schema--catalog) concepts. Use **`--src.schema`** when querying to target a schema (e.g. `INFORMATION_SCHEMA`, `dbo`).

`--src.schema` applies to SLQ, including the **`schema()`** builtin, but not to native SQL: an unqualified name in `sq sql` still refers to the **database user's default schema** (differs from Postgres). The destination of **`--insert`** and the tables of **`sq tbl`** are in the source's schema, if it has one set. Details: [SQL Server driver notes](https://sq.io/docs/drivers/sqlserver/).
