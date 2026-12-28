# Postgres (`postgres` driver)

[Postgres](https://www.postgresql.org/) over a network connection. Driver implements all optional `sq` features.

**Canonical docs:** [Postgres driver](https://sq.io/docs/drivers/postgres/)

## Supported versions

Postgres 9.6 and 10 through 18 are tested in CI, using the
[sakiladb/postgres](https://github.com/sakiladb/postgres) images.

## Add a source

Location string should start with **`postgres://`**. Use [`sq add`](https://sq.io/docs/cmd/add)
with **`-p`** so the password is prompted rather than embedded in the URL:

```shell
sq add -p 'postgres://user@localhost/dbname'
```

Quote the URL when it contains `?` or special characters. Without a prompt, pipe the password
to `-p` (`-p <<< "$PGPASSWORD"`) or use a placeholder such as
`'postgres://user:${env:PGPASSWORD}@localhost/dbname'`.

## Non-default schema

Default schema is `public`. To use another schema, add **`search_path`** to the URL:

```shell
sq add -p 'postgres://user@localhost/dbname?search_path=customer'
```

**`--src.schema`** puts a schema first in the search path, so in native SQL an unqualified name can
still refer to a table in `public`. SLQ, **`--insert`** and **`sq tbl`** use only the schema that is
set (`sq tbl` uses the source's `schema` field).

See [Postgres search_path](https://www.postgresql.org/docs/current/ddl-schemas.html#DDL-SCHEMAS-PATH).

## SQL scripts

Run a script with `sq sql --src @pg --script schema.sql`. It can be a plain-text `pg_dump` file,
including the data of `COPY ... FROM STDIN`. Remove `psql` commands such as `\connect` first.
`COPY ... TO STDOUT` is an error: use a query.
