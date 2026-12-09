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

Use [`sq add`](/docs/cmd/add) to add a source. The location argument is simply the
filepath to the SQLite DB file. For example:

```shell
# Relative path
$ sq add ./sakila.db

# Absolute path
$ sq add /Users/neilotoole/sakila.db
```

`sq` usually can [detect](/docs/detect#driver-type) that a file is a SQLite datafile, but in the event
it doesn't, you can explicitly specify the driver type:

```shell
$ sq add --driver=sqlite3 ./sakila.db
```

Use the connection string form with prefix `sqlite3://` to specify
connection [parameters](https://github.com/mattn/go-sqlite3#connection-string):

```shell
# Read/write with a shared cache.
$ sq add 'sqlite3://sakila.db?cache=shared&mode=rw'

# Read-only — any write fails at the SQLite layer.
$ sq add 'sqlite3://sakila.db?mode=ro'

# Treat the file as immutable so SQLite skips locking. Useful for
# inspecting a live database while another process holds it open —
# for example, a Firefox cookies DB while the browser is running.
$ sq add 'sqlite3://cookies.sqlite?immutable=1' --handle @cookies
```

The full set of supported parameters can be found in the `mattn/sqlite3`
[docs](https://github.com/mattn/go-sqlite3#connection-string).

## Create new SQLite DB

You can use `sq` to create a new, empty, SQLite DB file.

```shell
$ sq add --driver sqlite3 hello.db
@hello  sqlite3  hello.db
```

`sq add` creates the file. So do [`--insert`](/docs/output#insert) into a source whose file
doesn't exist, and [`sq sql`](/docs/cmd/sql), which opens its source read-write, except with
`--readonly`, or with `--insert` into another source. A command that opens the source read-only,
such as an SLQ query, `sq inspect`, `sq ping`, `sq sql --readonly` or `sq sql --insert` from it
into another source, doesn't create a missing file. It fails with `database file does not exist`.
[`--src.schema`](/docs/source#source-override) checks the schema read-only, so with that flag,
even a command that writes fails on a missing file.

## Extensions

The SQLite driver has several
[extensions](https://github.com/mattn/go-sqlite3#feature--extension-list) baked in.

{{< alert icon="🐥" >}}
`sq`'s SQLite extension support is in early access. There is no special handling
in `sq`'s query language for any of the particular extension features (e.g. JSON). This may
change over time: [open an issue](https://github.com/neilotoole/sq/issues/new/choose)
if you have a suggestion, or encounter unexpected or undesirable behavior.

You may find it necessary to use [native sql mode](/docs/cmd/sql) to access some
extension features.
{{< /alert >}}

| Extension        | Details                                                                                                                                                 |
| ---------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `vtable`         | [Virtual Table](https://www.sqlite.org/vtab.html) <br/><small>👉 [`sq inspect`](/docs/inspect) will show the virtual table's type as `virtual`.</small> |
| `fts5`           | [Full Text Search 5](https://www.sqlite.org/fts5.html)                                                                                                  |
| `json`           | [JSON](https://sqlite.org/json1.html)                                                                                                                   |
| `math_functions` | [Math Functions](https://www.sqlite.org/lang_mathfunc.html)                                                                                             |
| `introspect`     | Additional `PRAGMA` statements: `function_list`, `module_list`, `pragma_list`                                                                           |
| `stat4`          | Additional statistics to assist query planning                                                                                                          |

{{< alert icon="👉" >}}
There is already a [feature request](https://github.com/neilotoole/sq/issues/86) to
add [SpatiaLite](https://www.gaia-gis.it/fossil/libspatialite/index) support.
{{< /alert >}}

## UUID

SQLite has no UUID type, but a column declared `UUID` or `UUID TEXT` is reported as kind `uuid`.
When `sq` creates a table with a `uuid` column, e.g. on `--insert` into a new table, it declares
the column `UUID TEXT COLLATE NOCASE`, so comparisons within the column ignore case.

On read, a 16-byte `BLOB` in a `UUID` column is converted to canonical lowercase text. Any other
value, such as text of any case, another blob, or an integer, is returned as stored. A filter that
compares a `BLOB` UUID with the text that `sq` displays for it doesn't match, because SQLite
compares the stored `BLOB`.

When a `UUID TEXT COLLATE NOCASE` column is compared with a plain `TEXT` column, SQLite uses the
collation of the left operand. So `uuid_col = text_col` ignores case, but `text_col = uuid_col`
does not. A join across two sources copies each table to a scratch SQLite database, where a
`uuid` column is declared `COLLATE NOCASE` whatever its collation in the source. So a column
declared `UUID COLLATE BINARY` compares case-sensitively in a join within its own database, but
ignores case as the left operand of a join across two sources.

A column declared `UUID` is read as kind `uuid` whatever it holds, because SQLite doesn't enforce
the declared type. Copied with `--insert` to a new table in a database with a native UUID type,
such as Postgres or DuckDB, the copy fails on a value that isn't a UUID. To copy the column as
text, cast it in a native SQL query:

```shell
$ sq sql --src @legacy 'SELECT id, CAST(u AS TEXT) AS u FROM codes' --insert @dk.codes
2 rows inserted into @dk.codes
```

A `uuid` column that `sq` creates has TEXT affinity, so SQLite stores text values unchanged: a
non-UUID value `007` is stored as the text `007`. A column declared plain `UUID`, as in a database
that `sq` didn't create, has NUMERIC affinity, so SQLite converts a value that looks like a number
before storing it: `007` is stored as the integer `7`.

## Inspect field provenance

`sq inspect` populates the fields below from SQLite pragmas, built-in
functions, and the database file itself.

### Source-level fields

| Field        | Source                                                 |
| ------------ | ------------------------------------------------------ |
| `name`       | DB file basename                                       |
| `schema`     | first row of `pragma_database_list` (typically `main`) |
| `catalog`    | hardcoded `default` — SQLite has no catalog concept    |
| `user`       | not populated — SQLite has no user model               |
| `db_product` | `"SQLite3 v" + db_version`                             |
| `db_version` | `sqlite_version()`                                     |
| `size`       | filesystem size of the DB file (`os.Stat`)             |

### Per-table fields

| Field       | Source                                                  |
| ----------- | ------------------------------------------------------- |
| `row_count` | live `SELECT COUNT(*) FROM "tbl"`                       |
| `size`      | not reported — SQLite does not expose per-table storage |
