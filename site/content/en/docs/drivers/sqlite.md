---
title: "SQLite"
description: "SQLite driver"
draft: false
images: []
weight: 4040
toc: true
url: /docs/drivers/sqlite
---

The `sq` SQLite driver implements connectivity for
the [SQLite](https://www.sqlite.org) database. It makes use of the backing
[`mattn/sqlite3`](https://github.com/mattn/go-sqlite3) library.
The driver implements all optional `sq` driver features.

## Add source

Use [`sq add`](/docs/cmd/add) to add a source. The location is the path of the SQLite
file, either relative or absolute:

```shell
$ sq add ./sales.db
@sales  sqlite3  sales.db
```

`sq` makes a [handle](/docs/concepts#handle) from the file name. To choose your own, use `--handle`.
This one is used in a later example:

```shell
$ sq add ./sakila.db --handle @sakila/sl3
@sakila/sl3  sqlite3  sakila.db
```

`sq` usually can [detect](/docs/source/detect#driver-type) that a file is a SQLite datafile, but in the event
it doesn't, you can explicitly specify the driver type:

```shell
$ sq add --driver=sqlite3 ./sakila.db --handle @sakila/sl3
```

Use the connection string form with prefix `sqlite3://` to specify
connection [parameters](https://github.com/mattn/go-sqlite3#connection-string):

```shell
# Read/write, but don't create the file if it's missing.
$ sq add 'sqlite3://sakila.db?mode=rw'

# Read-only: any write fails.
$ sq add 'sqlite3://sakila.db?mode=ro'

# Treat the file as immutable so SQLite skips locking. Useful for
# inspecting a live database while another process holds it open,
# for example, a Firefox cookies DB while the browser is running.
$ sq add 'sqlite3://cookies.sqlite?immutable=1' --handle @cookies
```

With `mode=ro`, `mode=rw` or `immutable=1`, the file must already exist. Otherwise, `sq add` creates
a missing file.

With `cache=shared`, connections in the same `sq` process share a
[cache](https://www.sqlite.org/sharedcache.html) and lock each other's tables. A command that reads
from a source and inserts into the same table, or into a new table in that source, can fail with
`database table is locked`. A `mode=ro` or `immutable=1` source always uses a private cache.

If another process is writing to the database, an insert waits for it to finish, for up to
`_busy_timeout` milliseconds (`5000` by default). To do that, `sq` begins the insert's transaction
with `BEGIN IMMEDIATE`. If you set `_txlock=deferred`, an insert into an existing table fails at once
with `database is locked` instead.

{{< alert icon="👉" >}}
SQLite doesn't check an `immutable` file for changes. If another process writes to the file
while `sq` is reading it, the results can be wrong. Changes that are still in the database's
write-ahead log aren't visible.
{{< /alert >}}

To make a single [`sq sql`](/docs/cmd/sql) command read-only, use `--readonly` (or `--ro`) instead of
changing the source:

```shell
$ sq sql --src @sakila/sl3 --readonly 'DELETE FROM actor'
sq: SQL stmt against @sakila/sl3 failed: DELETE FROM actor: attempt to write a readonly database
```

`--readonly` overrides `mode=rw` and `mode=rwc` in the location, and ignores `_journal_mode`,
`_auto_vacuum` and `_synchronous`. It also refuses:

- Writes to temporary tables, and to files that the SQL attaches.
- `VACUUM INTO`, which writes a copy of the database.
- SQL that sets the `query_only` or `journal_mode` pragma, or runs `wal_checkpoint`.

With `--insert`, it applies only to the source that's queried. If that's also the destination, the
query can't change it, but the results are still inserted.

If the database is in [WAL mode](https://www.sqlite.org/wal.html), a `--readonly` command can leave
`-wal` and `-shm` files next to it, because a read-only connection can't remove them. Don't delete a
`-wal` file: it can hold committed data. If a program crashed in the middle of a write to a database
that isn't in WAL mode, `--readonly` can't open it, because SQLite has to undo the write first. In both
cases, opening the database once without `--readonly` cleans up.

The full set of supported parameters can be found in the `mattn/sqlite3`
[docs](https://github.com/mattn/go-sqlite3#connection-string).

## Create new SQLite DB

You can use `sq` to create a new, empty, SQLite DB file.

```shell
$ sq add --driver sqlite3 hello.db
@hello  sqlite3  hello.db
```

Then use [`sq sql --script`](/docs/cmd/sql#sql-scripts) to create its tables with a SQL script.

If the file goes missing later, some commands create it again, and others fail:

| Command                                           | If the database file doesn't exist                                                       |
| ------------------------------------------------- | ---------------------------------------------------------------------------------------- |
| [`sq add`](/docs/cmd/add)                         | Creates it.                                                                              |
| [`--insert`](/docs/output#insert) into the source | Creates it.                                                                              |
| [`sq sql`](/docs/cmd/sql)                         | Creates it, except with `--readonly`, `--src.schema`, or `--insert` into another source. |
| An SLQ query, `sq inspect` or `sq ping`           | Fails with `database file does not exist`.                                               |

## Schema

The tables in a SQLite file are in the schema `main`, which is the default. You rarely need to set
another with `--src.schema`, or the source's `schema` field. If you do, SLQ queries, `--insert` and the
`sq tbl` commands use only that schema, and fail if it doesn't exist. `sq tbl` doesn't have the
`--src.schema` flag, but it uses the `schema` field.

Native SQL doesn't change. SQLite
[looks for a table name without a schema](https://www.sqlite.org/lang_naming.html) in `temp`, then in
`main`, and then in any attached databases.

SQLite deletes the tables in its `temp` schema when the connection closes, so `--insert` doesn't create
a table there.

## Extensions

The SQLite driver has several
[extensions](https://github.com/mattn/go-sqlite3#feature--extension-list) baked in.

{{< alert icon="🐥" >}}
`sq`'s SQLite extension support is in early access. There is no special handling
in `sq`'s query language for any of the particular extension features (e.g. full-text
search). This may change over time:
[open an issue](https://github.com/neilotoole/sq/issues/new/choose)
if you have a suggestion, or encounter unexpected or undesirable behavior.

You may find it necessary to use [native sql mode](/docs/cmd/sql) to access some
extension features.
{{< /alert >}}

| Extension        | Details                                                                                                                                                 |
| ---------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `vtable`         | [Virtual Table](https://www.sqlite.org/vtab.html) <br/><small>👉 [`sq inspect`](/docs/inspect) will show the virtual table's type as `virtual`.</small> |
| `fts5`           | [Full Text Search 5](https://www.sqlite.org/fts5.html)                                                                                                  |
| `math_functions` | [Math Functions](https://www.sqlite.org/lang_mathfunc.html)                                                                                             |
| `stat4`          | Additional statistics to assist query planning                                                                                                          |

SQLite's [JSON functions](https://sqlite.org/json1.html) and the `function_list`, `module_list` and
`pragma_list` pragmas are built into SQLite, so they're always available in `sq`.

{{< alert icon="👉" >}}
There is already a [feature request](https://github.com/neilotoole/sq/issues/86) to
add [SpatiaLite](https://www.gaia-gis.it/fossil/libspatialite/index) support.
{{< /alert >}}

### Unreadable tables and views

A virtual table can be read only if `sq` has the module and tokenizer that the table uses. For
example, `sq` can't read a table that uses the SpatiaLite extension, or an FTS4 table that uses the
`icu` tokenizer. It also can't read a virtual table whose data is damaged, or an FTS5 table whose
content table is missing.

A view can't be read if its query fails. For example, it may read a table that was dropped, or a
virtual table that can't be read, or it may call a function that fails on one of the values.
`sq inspect` counts a view's rows, but doesn't read every value, so it can miss an error that only a
query of the view finds.

[`sq inspect`](/docs/inspect) lists such a table or view with the reason, and prints a warning to `stderr`:

```shell
$ sq inspect @docs
SOURCE  DRIVER   NAME     FQ NAME       SIZE   TABLES  VIEWS  LOCATION
@docs   sqlite3  docs.db  docs.db.main  8.0KB  2       0      sqlite3:///home/alice/docs.db

NAME    TYPE     ROWS  COLS
page    table    2     id, title
search  virtual        unknown tokenizer: icu
sq: warning: failed to read @docs.search: unknown tokenizer: icu
```

In JSON and YAML, the table has an [`error`](/docs/inspect/table#table-error) field, and a
[`definition`](/docs/inspect/table#table-definition) field with the statement that declares it. Its
columns aren't listed. For text output, add `--verbose` to see the declaration.

If you inspect the table by name, as in `sq inspect @docs.search`, `sq` prints the same details, but
the command fails. With `--output`, it doesn't write the file. A query on the table also fails.

[`sq diff`](/docs/diff) compares the declarations and errors of such tables. It fails with `--data`,
and with `--counts` by itself, because it can't read or count the rows.

## UUID

SQLite has no UUID type, but `sq` reports a column declared `UUID` or `UUID TEXT` as kind `uuid`.
When `sq` creates a table with a `uuid` column, it declares the column `UUID TEXT COLLATE NOCASE`,
so comparisons ignore case.

### Values that aren't UUIDs

SQLite doesn't enforce the declared type, so a `UUID` column can hold anything:

| Stored value                                      | Returned as                 |
| ------------------------------------------------- | --------------------------- |
| A 16-byte `BLOB`                                  | The UUID, as lowercase text |
| Text in any case, an integer, or any other `BLOB` | The value as stored         |

If you copy the column to a new table in a database with a native UUID type, such as Postgres or
DuckDB, the copy fails on a value that isn't a UUID. To copy the column as text, cast it in a SQL
query:

```shell
$ sq sql --src @legacy 'SELECT id, CAST(u AS TEXT) AS u FROM codes' --insert @dk.codes
2 rows inserted into @dk.codes
```

SQLite may also change such a value when it's stored. In a column that `sq` created, the text `007`
stays `007`. In a column declared plain `UUID`, SQLite converts text that looks like a number, so
`007` becomes the integer `7`.

### Filters and joins

- **UUIDs stored as a BLOB:** a filter on the text that `sq` shows doesn't match, because SQLite
  compares the stored bytes.
- **Upper and lower case:** SQLite uses the collation of the left operand. If `uuid_col` was created
  by `sq` and `text_col` is plain `TEXT`, `uuid_col = text_col` ignores case, but
  `text_col = uuid_col` doesn't.
- **Joins across sources:** `sq` copies each table to a scratch database, where every `uuid` column
  is `COLLATE NOCASE`. So a column that you declared `UUID COLLATE BINARY` can match values in a
  join across sources that it doesn't match in a join within its own database.

## Dates

SQLite doesn't enforce the declared type, so a `DATE`, `DATETIME` or `TIMESTAMP` column can hold any
text. `sq` returns text that it can't read as a date as it's stored:

```shell
$ sq @legacy.visits --jsonl
{"id": 1, "seen": "2024-01-15T12:34:56Z"}
{"id": 2, "seen": "last Tuesday"}
{"id": 3, "seen": ""}
```

If you [`--insert`](/docs/output#insert) the column into another table:

- Empty text becomes `NULL` in a date column, so the insert fails if that column is `NOT NULL`.
- SQLite saves other text as it is. Databases that check dates, such as Postgres and DuckDB, reject
  text that they can't read as a date.
- Postgres and DuckDB read some dates that `sq` doesn't, but ignore a time zone name unless the column
  has a time zone. For example, they save `2024-07-15 12:34:56 EST` as `2024-07-15 12:34:56` in a
  `TIMESTAMP` column.

To insert the column as text, cast it in a SQL query:

```shell
$ sq sql --src @legacy 'SELECT id, CAST(seen AS TEXT) AS seen FROM visits' --insert @dk.visits
3 rows inserted into @dk.visits
```

## Inspect field provenance

`sq inspect` populates the fields below from SQLite pragmas, built-in
functions, and the database file itself.

### Source-level fields

| Field        | Source                                                 |
| ------------ | ------------------------------------------------------ |
| `name`       | DB file basename                                       |
| `schema`     | first row of `pragma_database_list` (typically `main`) |
| `catalog`    | hardcoded `default`: SQLite has no catalog concept     |
| `user`       | not populated: SQLite has no user model                |
| `db_product` | `"SQLite3 v" + db_version`                             |
| `db_version` | `sqlite_version()`                                     |
| `size`       | filesystem size of the DB file (`os.Stat`)             |

### Per-table fields

| Field        | Source                                                                                 |
| ------------ | -------------------------------------------------------------------------------------- |
| `row_count`  | live `SELECT COUNT(*) FROM "tbl"`; `null` if the table has an `error`                  |
| `size`       | not reported: SQLite does not expose per-table storage                                 |
| `error`      | SQLite's error, for a [table or view](#unreadable-tables-and-views) that can't be read |
| `definition` | `sql` from `sqlite_master`, only if the table has an `error`                           |
