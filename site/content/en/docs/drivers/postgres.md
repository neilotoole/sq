---
title: "Postgres"
description: "Postgres driver"
draft: false
images: []
weight: 4020
toc: true
url: /docs/drivers/postgres
---

The `sq` Postgres driver implements connectivity for
the [Postgres](https://www.postgresql.org) database.
The driver implements all optional driver features.

## Add source

Use [`sq add`](/docs/cmd/add) to add a source. The location argument should start
with `postgres://`. For example:

```shell
$ sq add 'postgres://sakila:p_ssW0rd@localhost/sakila' --handle @sakila/pg
```

`--handle` is optional. Without it, `sq` [makes a handle](/docs/cmd/add) from the database name, such
as `@sakila`.

### Non-default schema

By default, the Postgres driver connects to the default `public` schema.
To use an alternate schema, add the [`search_path`](https://www.postgresql.org/docs/current/ddl-schemas.html#DDL-SCHEMAS-PATH)
param to the location string when adding the Postgres source.

For example, to use the `customer` schema:

```shell
$ sq add 'postgres://sakila:p_ssW0rd@localhost/sakila?search_path=customer'
```

Note that the location string should be quoted due to the `?` character.

With `--src.schema CATALOG.`, `sq` ignores the location's `search_path` (even in `options`) and
uses the target database's default search path unless `PGOPTIONS` overrides it.
With `--src.schema CATALOG.SCHEMA`, `sq` puts `SCHEMA` first in the existing search path.

So in native SQL, a table name without a schema can still refer to a table in another schema of the
search path, such as `public`, if `SCHEMA` doesn't have that table. SLQ queries, `--insert` and the
`sq tbl` commands use only `SCHEMA`. `sq tbl` doesn't have the `--src.schema` flag, but it uses the
source's `schema` field.

If the schema doesn't exist, `sq` rejects `--src.schema`. It doesn't check the `schema` field, so
native SQL then uses the rest of the search path.

## SQL scripts

Use [`sq sql --script`](/docs/cmd/sql#sql-scripts) to run a SQL script, such as a plain-text dump
from [`pg_dump`](https://www.postgresql.org/docs/current/app-pgdump.html):

```shell
$ sq sql --src @sakila/pg --script sakila.sql
```

The script can have the data for a `COPY ... FROM STDIN` statement, as those dumps do. The data
starts on the line after the statement, and ends with a line that's only `\.`:

```shell
$ cat people.sql
CREATE TABLE person (id INT, name TEXT);
COPY person (id, name) FROM STDIN WITH (FORMAT csv);
1,Alice
2,Bob
\.
SELECT * FROM person;

$ sq sql --src @sakila/pg --script people.sql
id  name
1   Alice
2   Bob
3 statements executed, 2 rows affected
```

For many rows, `COPY` is much faster than an `INSERT` for each row, because `sq` sends each
statement separately.

For the same reason, the statements of a script, or of an argument to `sq sql`, aren't in one
transaction. `psql -c` does put them in one. If all of them must succeed or none, start with `BEGIN;`
and end with `COMMIT;`.

- If you stop `sq` with `Ctrl-C`, it [cancels](#interrupted-writes) the statement that's running. The
  rest of the script doesn't run. The changes of the statements before it are kept, unless they're in
  a transaction.
- `COPY ... TO STDOUT` is an error. Use a query instead.
- [`psql` commands](https://www.postgresql.org/docs/current/app-psql.html#APP-PSQL-META-COMMANDS),
  such as `\connect` and `\copy`, are an error. The exceptions are `\restrict` and `\unrestrict`,
  which recent versions of `pg_dump` write. `sq` skips those.
- The setting `standard_conforming_strings` must be `on`, which is the default. `sq` doesn't check
  this. If it's `off`, `sq` can find the wrong end of a string with a backslash in it.

## Interrupted writes

If you stop a write with `Ctrl-C`, `sq` asks Postgres to cancel the statement, and waits for up to 8
seconds to find out whether it was saved. Usually, Postgres answers at once. Press `Ctrl-C` again to
exit without waiting.

```shell
$ sq sql --src @sakila/pg 'INSERT INTO account SELECT * FROM big_table'
^Csq: canceled
```

- **Saved:** the output is the same as if you hadn't stopped it. That can happen if the statement was
  about to finish.
- **Not saved:** `sq` prints `canceled`.
- **Not known:** `sq` prints `canceled: the write may have been saved`. For example, the server doesn't
  answer, or a connection proxy doesn't support canceling a statement.

The same applies to `--insert`, which uses a transaction. If you stop it while Postgres commits the
transaction, for example while it runs deferred triggers, `sq` asks Postgres to cancel the commit.
If Postgres was only waiting for a synchronous replica, it stops waiting, and `sq` reports the rows as
inserted. They're saved on the server, but may not be on the replica yet.

`sq` always says that the write may have been saved if you stop one of these:

- `CALL` or `DO`, because the code that it runs can commit some of its changes.
- `VACUUM`, `ANALYZE`, `CLUSTER` or `REINDEX`, which can commit after each table.
- `DROP DATABASE`, `ALTER DATABASE`, or a statement with `CONCURRENTLY`, such as `CREATE INDEX
  CONCURRENTLY`. These can be left partly done. For example, the index can exist, but be invalid.
- A statement such as `INSERT ... RETURNING`, after it has started to return rows.

`sq` treats a `SELECT` as a read, even if it calls a function that writes. So if you stop one, `sq`
prints `canceled`, even if the server didn't answer.

## UUID

A `UUID` column is reported as kind `uuid`, and its values are read as lowercase text. When `sq`
creates a table with a `uuid` column, e.g. on `--insert` into a new table, it uses `UUID`.

## Dates and time zones

A `TIMESTAMP` column has no time zone, and `sq` reads its values as UTC. So when you
[`--insert`](/docs/output#insert) a time with a UTC offset into one, `sq` converts the time to UTC.
This includes a new table, where `sq` uses `TIMESTAMP` for a `datetime` column:

```shell
$ cat visits.csv
id,seen
1,2024-07-15T22:34:56-04:00

$ sq add visits.csv --handle @visits_csv
@visits_csv  csv  visits.csv

$ sq @visits_csv.data --insert @sakila/pg.visits
1 row inserted into @sakila/pg.visits

$ sq @sakila/pg.visits --jsonl
{"id": 1, "seen": "2024-07-16T02:34:56Z"}
```

A `DATE` column isn't converted: it would get `2024-07-15` here. From a `TIMESTAMPTZ` column in
Postgres, it gets the date in your computer's time zone, which is how `sq` shows the time.

## Materialized views

`sq` treats a [materialized view](https://www.postgresql.org/docs/current/rules-materializedviews.html)
as a view, and lists it only if you have permission to read it.

If a materialized view was created or refreshed `WITH NO DATA`, it isn't filled, and Postgres can't
read it until you run `REFRESH MATERIALIZED VIEW`. Until then, `sq inspect` shows its columns, but its
[`row_count`](/docs/inspect/table#table-row_count) is `null`, which means unknown. The same goes for a
view that reads it.

[`sq diff --data`](/docs/diff#--data) can't compare a source that has one: it stops with an error.
With [`--counts`](/docs/diff#compare-row-counts) by itself, `sq diff` prints the other differences, and then an
error for the unknown count.

## Foreign tables

`sq` treats a [foreign table](https://www.postgresql.org/docs/current/ddl-foreign-data.html) as a
table. To count its rows, `sq inspect` has to read them from the other server or file, which can be
slow. If the server isn't available, or the file is missing, `sq inspect` stops with an error. If it's a
Postgres server that's available, but its table is gone, the row count is
[unknown](#unknown-row-counts).

[`sq diff`](/docs/diff) also counts the rows by default. To compare only the structure of the tables,
use `--schema`. That doesn't read the foreign table's data, so it works even if the server isn't
available.

## Unknown row counts

To count the rows of a view, `sq inspect` has to run its query. The
[`row_count`](/docs/inspect/table#table-row_count) of a table or view is `null`, which means unknown, if:

- Postgres isn't ready to read it. Examples are a [materialized view](#materialized-views) that isn't
  filled, and a view that calls `currval()` for a sequence that the session hasn't used.
- Postgres can't find another table that it needs for the count. For example, a view can call a function
  that reads a table that was dropped, or that isn't on the source's `search_path`.

To see the reason, turn on [logging](/docs/config#logging). Other errors, such as a permission error,
make `sq inspect` fail.

## Inspect field provenance

`sq inspect` populates the fields below from the Postgres system catalogs.

### Source-level fields

| Field             | Source                                                                                         |
| ----------------- | ---------------------------------------------------------------------------------------------- |
| `name`, `catalog` | `current_catalog`                                                                              |
| `schema`          | `current_schema()`                                                                             |
| `user`            | `current_user`                                                                                 |
| `db_product`      | `version()` (full descriptive string, e.g. `PostgreSQL 12.16 on aarch64-unknown-linux-musl …`) |
| `db_version`      | `current_setting('server_version')` (numeric, e.g. `12.16`)                                    |
| `size`            | `pg_database_size(current_catalog)` — total on-disk size of the current database               |

### Per-table fields

| Field       | Source                                                                           |
| ----------- | -------------------------------------------------------------------------------- |
| `row_count` | live `SELECT COUNT(*)`, or `null` if it's [unknown](#unknown-row-counts)         |
| `size`      | `pg_total_relation_size('tbl')` — table data plus its indexes and TOAST segments |
