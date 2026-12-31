---
title: "DuckDB"
description: "DuckDB driver"
draft: false
images: []
weight: 4042
toc: true
url: /docs/drivers/duckdb
---

`sq`'s DuckDB driver implements connectivity for
[DuckDB](https://duckdb.org). It makes use of the backing
[`duckdb/duckdb-go/v2`](https://github.com/duckdb/duckdb-go) library,
which statically links `libduckdb`. The driver implements all optional
`sq` driver features.

## Add source

Use [`sq add`](/docs/cmd/add) to add a source. The location is the path of the DuckDB
file, either relative or absolute:

```shell
$ sq add ./sales.duckdb
@sales  duckdb  sales.duckdb
```

`sq` makes a [handle](/docs/concepts#handle) from the file name. To choose your own, use `--handle`.
This one is used in a later example:

```shell
$ sq add ./sakila.duckdb --handle @sakila/duck
@sakila/duck  duckdb  sakila.duckdb
```

`sq` can [detect](/docs/source/detect#driver-type) that a file is a DuckDB datafile
via the `.duckdb` or `.ddb` extension, or by the `DUCK` magic header at byte
offset 8. If auto-detection doesn't trigger, specify the driver explicitly:

```shell
$ sq add --driver=duckdb ./sakila.duckdb --handle @sakila/duck
```

Use the `duckdb://` scheme to pass connection parameters or to open an
in-memory database:

```shell
# Persistent file via URI
$ sq add 'duckdb:///abs/path/sakila.duckdb'

# In-memory database
$ sq add 'duckdb://:memory:'

# File with connection parameters
$ sq add 'duckdb:///path/sakila.duckdb?memory_limit=4GB&threads=4'
```

## Extensions

The driver statically links the `json`, `parquet`, `icu`, `autocomplete`,
`tpch` and `tpcds` extensions (plus DuckDB's core functions). These work
offline with no setup.

DuckDB installs and loads the other extensions in its autoload list, including `httpfs`, `excel`,
`fts` and `inet`, the first time a query uses them. The first use downloads the extension to
DuckDB's extension directory (`~/.duckdb` by default), so it needs network access once per DuckDB
version.

Extensions outside that list, such as `spatial` and community extensions, need an explicit `INSTALL`
and `LOAD`. Do that in the same [`sq sql`](/docs/cmd/sql) argument or
[SQL script](/docs/cmd/sql#sql-scripts), ahead of the statements that need the extension:

```sql
INSTALL spatial;
LOAD spatial;
SELECT ST_AsText(ST_Point(1, 2)) AS point;
```

With `--insert`, the SQL must be a single query, so it can't have a `LOAD` first. Instead,
save the query's result with `CREATE TABLE ... AS`, and then copy that table.

```sql
-- Query a Parquet file directly (statically linked)
SELECT * FROM read_parquet('file.parquet');

-- Query a remote CSV via HTTPS (autoloads httpfs)
SELECT * FROM read_csv_auto('https://example.com/data.csv');

-- Query an S3 object (set AWS credentials first)
SELECT * FROM read_parquet('s3://bucket/key.parquet');
```

DuckDB does not autoload `excel` for `COPY ... TO 'file.xlsx'`, so that
statement works only with `INSTALL excel` and `LOAD excel` ahead of it.
It's simpler to use `sq`'s own [`--xlsx`](/docs/output#xlsx) output:

```shell
$ sq --xlsx .actor > actor.xlsx
```

Setting the `enable_external_access=false` connection parameter disables
automatic install and load of every non-static extension, even one that is
already cached; only the statically linked extensions remain usable.

## SQL scripts

Use [`sq sql --script`](/docs/cmd/sql#sql-scripts) to run a SQL script:

```shell
$ cat people.sql
CREATE TABLE person (id INT, name TEXT);
INSERT INTO person VALUES (1, 'Alice'), (2, 'Bob');
COPY person TO 'person.parquet';
SELECT * FROM 'person.parquet';

$ sq sql --src @sakila/duck --script people.sql
id  name
1   Alice
2   Bob
4 statements executed, 2 rows affected
```

DuckDB is slow at running many small `INSERT` statements: 10,000 of them can take several seconds.
If a script has that many, it's much faster to insert many rows with each one, or to use
`COPY ... FROM`.

## Connection parameters

Pass parameters as URL query strings after the file path:

```shell
$ sq add 'duckdb:///path/db.duckdb?memory_limit=4GB&threads=4'
```

| Parameter                | Values                      | Description                            |
| ------------------------ | --------------------------- | -------------------------------------- |
| `access_mode`            | `READ_WRITE`, `READ_ONLY`   | Open the database read-only            |
| `memory_limit`           | e.g. `4GB`                  | Maximum memory DuckDB may use          |
| `threads`                | integer                     | Number of threads                      |
| `default_order`          | `ASC`, `DESC`               | Default sort order                     |
| `default_null_order`     | `NULLS_FIRST`, `NULLS_LAST` | Default NULL sort position             |
| `enable_external_access` | `true`, `false`             | Allow reading from external files/URLs |
| `enable_object_cache`    | `true`, `false`             | Cache metadata for remote objects      |
| `temp_directory`         | path                        | Directory for temporary files          |
| `wal_autocheckpoint`     | e.g. `1000`                 | WAL autocheckpoint threshold (pages)   |

DuckDB supports [many more settings](https://duckdb.org/docs/configuration/overview);
the list above covers the parameters most commonly used from the CLI.

## Schema

The default schema is `main`. Use `--src.schema`, or the source's `schema` field, to set another. It
becomes the connection's current schema, but DuckDB also looks in `main`. So in native SQL, a table
name without a schema can still refer to a table in `main`, if the schema you set doesn't have that
table. SLQ queries, `--insert` and the `sq tbl` commands use only the schema you set. `sq tbl`
doesn't have the `--src.schema` flag, but it uses the `schema` field.

If the schema doesn't exist, `sq` rejects `--src.schema`. It doesn't check the `schema` field, so
native SQL then uses `main`.

## Read-only access by default

For commands that don't write to the source, `sq` opens DuckDB databases with
`access_mode=READ_ONLY`. This applies to [`sq inspect`](/docs/cmd/inspect),
[`sq`](/docs/cmd/sq), [`sq diff`](/docs/cmd/diff), and [`sq ping`](/docs/cmd/ping).

The benefits: `sq` does not touch the file's WAL or modification time, multiple `sq`
processes can read the same file concurrently, and `sq inspect` works on files you have
read-only access to.

Commands that write ([`sq tbl copy`](/docs/cmd/tbl-copy),
[`sq tbl drop`](/docs/cmd/tbl-drop),
[`sq tbl truncate`](/docs/cmd/tbl-truncate)) continue to open `READ_WRITE`.

For [`sq sql`](/docs/cmd/sql), the default remains `READ_WRITE` because the SQL
statement is opaque to `sq`. Use `sq sql --readonly` (or `--ro`) to opt in to
read-only mode.

To override the default for any command, set `access_mode` explicitly in the source
location:

```shell
$ sq add 'duckdb:///data/inventory.duckdb?access_mode=READ_WRITE' --handle @inv
```

For `sq inspect`, `sq slq`, `sq diff` and `sq ping`, an `access_mode` in the location always
overrides the default.

`sq sql --readonly` (or `--ro`) returns an error if the location sets `access_mode=READ_WRITE`,
because the two contradict each other. It also returns an error if you
[`--insert`](/docs/output#insert) into the source that you're reading, because DuckDB can't open one
file both read-only and for writing.

With `--readonly`, SQL can still read other files, and attach another database to read from it. But
`sq` returns an error if the SQL:

- Attaches a database for writing, as `ATTACH 'other.duckdb' (READ_WRITE)` does. If the source is an
  in-memory database, a plain `ATTACH` is refused too, because DuckDB would open the file for writing.
  You can still attach a new in-memory database, with `ATTACH ':memory:' (READ_WRITE)`.
- Connects to a database for writing, as `CONNECT 'postgres:...' (READ_WRITE)` does. The rules are the
  same as for `ATTACH`.
- Uses `IMPORT DATABASE`, because that runs SQL from other files.
- Changes `access_mode`, because `ATTACH` could then open a file for writing.
- Has a kind of statement that `sq` doesn't know, because it might write.

If you only want to read from the other database, add `READ_ONLY`, as in
`ATTACH 'other.duckdb' (READ_ONLY)`. This also helps if `sq` refuses an `ATTACH` because it has an
option that `sq` doesn't know.

`--readonly` doesn't prevent `COPY ... TO` or `EXPORT DATABASE` from writing files. They replace a
file that already exists. `--readonly` protects against mistakes, but don't rely on it to run SQL that
you don't trust.

If a location sets `access_mode=READ_ONLY`, and also sets `access_mode` to another value, `sq` returns
an error. It also returns an error if the location sets `access_mode=READ_ONLY` where DuckDB ignores
it, as in `access_mode=READ_ONLY;threads=2` (with `;` instead of `&`).

{{< alert icon="👉" >}}
If the path of a DuckDB file contains `#`, the parameters in its location have no effect, so `sq`
can't open the file read-only. `sq sql --readonly` returns an error. So does any command that opens
the file, if its location sets `access_mode=READ_ONLY`. Otherwise, commands such as `sq inspect` open
the file `READ_WRITE`. To avoid this, rename the file or directory.
{{< /alert >}}

## Type mapping

| DuckDB type                                               | `sq` kind  | Notes                                                                                                    |
| --------------------------------------------------------- | ---------- | -------------------------------------------------------------------------------------------------------- |
| `BOOLEAN`                                                 | `bool`     |                                                                                                          |
| `TINYINT` … `BIGINT`, `UTINYINT`, `USMALLINT`, `UINTEGER` | `int`      |                                                                                                          |
| `HUGEINT`, `UHUGEINT`, `UBIGINT`, `INT128`                | `decimal`  | Promoted to `decimal` because values can exceed `int64`.                                                 |
| `FLOAT`, `REAL`, `DOUBLE`                                 | `float`    |                                                                                                          |
| `DECIMAL(p,s)`                                            | `decimal`  |                                                                                                          |
| `VARCHAR`, `TEXT`, `STRING`                               | `text`     |                                                                                                          |
| `BLOB`, `BYTEA`                                           | `bytes`    |                                                                                                          |
| `DATE`                                                    | `date`     |                                                                                                          |
| `TIME`, `TIME WITH TIME ZONE`                             | `time`     |                                                                                                          |
| `TIMESTAMP`, `TIMESTAMP_S/MS/NS`, `TIMESTAMPTZ`           | `datetime` |                                                                                                          |
| `INTERVAL`                                                | `text`     | DuckDB's native text form; typed kinds tracked in [#681](https://github.com/neilotoole/sq/issues/681).   |
| `UUID`                                                    | `uuid`     | Lowercase hex-dash form.                                                                                 |
| `JSON`                                                    | `text`     | Already JSON.                                                                                            |
| `LIST` / `ARRAY`                                          | `text`     | Go-style stringification; JSON projection planned ([#609](https://github.com/neilotoole/sq/issues/609)). |
| `STRUCT`                                                  | `text`     | Go-style stringification; JSON projection planned ([#609](https://github.com/neilotoole/sq/issues/609)). |
| `MAP`                                                     | `text`     | Go-style stringification; JSON projection planned ([#609](https://github.com/neilotoole/sq/issues/609)). |
| `ENUM`                                                    | `text`     | Underlying value.                                                                                        |
| `BIT`                                                     | `text`     | Bit-string.                                                                                              |

Composite types (`LIST`, `STRUCT`, `MAP`) are currently stringified via Go's
default formatting (`fmt.Sprintf("%v", v)`). First-class JSON projection via
DuckDB's `to_json(col)` is planned as a follow-up — see [#609](https://github.com/neilotoole/sq/issues/609).

## Limitations

- **DuckDB allows only one writer per database file.** If two `sq` processes open the same file at
  the same time, the second gets a lock error. If a script runs `sq` in parallel against one file,
  make it write one at a time. Read-only access (`access_mode=READ_ONLY`) from several processes is
  safe.
