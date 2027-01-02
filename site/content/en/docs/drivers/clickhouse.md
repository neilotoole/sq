---
title: "ClickHouse"
description: "ClickHouse"
draft: false
images: []
weight: 4035
toc: true
url: /docs/drivers/clickhouse
---

The `sq` ClickHouse driver implements connectivity for
[ClickHouse](https://clickhouse.com), an open-source columnar database focused on
real-time analytics. The driver requires ClickHouse 25.8 or later, and is tested against 25.8, 26.3, 26.8 and 26.12.
The driver implements all optional driver features.

{{< alert icon="🐥" >}}
The ClickHouse driver is in beta release. There is still work to be done with
testing and edge cases. It is likely that the implementation will change
based upon user feedback. If you find a bug, please open an
[issue](https://github.com/neilotoole/sq/issues/new/choose).
{{< /alert >}}

## Add source

Use [`sq add`](/docs/cmd/add) to add a source. The location argument should
start with `clickhouse://`. For example:

```shell
$ sq add 'clickhouse://default:@localhost:9000/sakila' --handle @sakila/ch
```

`--handle` is optional. Without it, `sq` [makes a handle](/docs/cmd/add) from the database name, such
as `@sakila`.

With authentication:

```shell
$ sq add 'clickhouse://user:password@host:9000/database' --handle @ch
```

## Connection string format

```text
clickhouse://username:password@hostname:9000/database
clickhouse://username:password@hostname:9000/database?param=value
```

Default ports:

| Protocol | Non-Secure | Secure (TLS) |
| -------- | ---------- | ------------ |
| Native   | `9000`     | `9440`       |

If the port is omitted, `sq` auto-applies the default port: `9000` for
non-secure connections, or `9440` when `secure=true` is specified.

## SQL scripts

Use [`sq sql --script`](/docs/cmd/sql#sql-scripts) to run a SQL script:

```shell
$ sq sql --src @sakila/ch --script schema.sql
```

The script can have the data for an `INSERT` in another
[format](https://clickhouse.com/docs/interfaces/formats), such as `CSV` or `JSONEachRow`. As in
ClickHouse's own client, the data ends at a blank line, or at the end of the script, and not at a
semicolon:

```shell
$ cat people.sql
CREATE TABLE person (id Int32, name String) ENGINE = MergeTree ORDER BY id;
INSERT INTO person FORMAT CSV
1,Alice
2,Bob

SELECT * FROM person ORDER BY id;

$ sq sql --src @sakila/ch --script people.sql
id  name
1   Alice
2   Bob
3 statements executed
```

- `INSERT ... FROM INFILE`, `INSERT` with `input()`, and `SELECT ... INTO OUTFILE` aren't supported.
  They need ClickHouse's own client.
- In a file with Windows line endings, a blank line doesn't end the data of an `INSERT`, as in
  ClickHouse's own client. The data then goes on to the end of the file.
- ClickHouse has no transactions by default. If a statement fails, what ran before it stays. An
  `INSERT` that fails can leave some of its rows in the table.
- ClickHouse is slow at running many small `INSERT` statements. Put many rows in each one instead.
- If a statement takes longer than five minutes, `sq` stops waiting for it, and the script fails. To
  allow more time, add `read_timeout` to the source's location, such as `?read_timeout=1h`.
- An `ALTER TABLE ... UPDATE` or `ALTER TABLE ... DELETE` can finish after the script has moved on.
  Add `SETTINGS mutations_sync = 1` to a statement to wait for its changes.

## Interrupted writes

If you stop a write with `Ctrl-C`, `sq` asks ClickHouse to stop the statement, and exits at once.
ClickHouse doesn't say whether the statement was stopped or had just finished. It also saves rows in
blocks, so a statement that was stopped can have saved some of its rows:

```shell
$ sq sql --src @sakila/ch 'INSERT INTO events SELECT * FROM big_table'
^Csq: canceled: the write may have been saved
```

So check the table before you run the write again. The server can take a moment to stop, because it
finishes the block that it's working on.

- **For `sq tbl copy`,** the new table can be left with some of its rows.
- **For `CREATE TABLE ... AS SELECT`,** it depends on the version of ClickHouse and the engine of the
  database. For example, ClickHouse 25.8 leaves a table with some of the rows, but 26.12 usually
  leaves no table.
- **If the source's location starts with `http://` or `https://`,** the server isn't asked to stop, and
  can go on with the statement in the background.
- **`ALTER TABLE ... UPDATE` and `ALTER TABLE ... DELETE`** go on in the background, even if you stop
  them.
- **For `--insert`,** `sq` prints how many rows were written. If ClickHouse hadn't confirmed the last
  batch, `sq` prints the number of rows in that too.
- **For a script,** `sq` prints which statement was interrupted. That statement may also have saved some
  rows.
- **A query** prints only `canceled`.

## Notes

### Active schema & catalog

ClickHouse "database" maps to `sq`'s [schema and catalog](/docs/concepts/#schema--catalog) concepts.

When executing a `sq` query, you can use `--src.schema` to specify the active schema.

```shell
$ sq --src.schema=system '.tables | .[0:3]'
```

The override, from `--src.schema` or the source's `schema` field, becomes the connection's current
database. So native SQL, `schema()` and `--insert` use it too. The `sq tbl` commands don't have a
`--src.schema` flag, but they use the `schema` field. If the database doesn't exist, `sq` can't
connect.

### Outer joins

In a [left, right or full join](/docs/query/joins#join-types), some rows have no match in the other
table. `sq` returns null for the other table's columns, as on other databases. ClickHouse's own
default is the default value of the column's type, such as `0` or an empty string, so `sq` adds the
[`join_use_nulls`](https://clickhouse.com/docs/operations/settings/settings#join_use_nulls) setting
to the query. A column whose type can't be `Nullable`, such as an `Array`, still gets its default
value.

`sq` doesn't change native SQL, so [`sq sql`](/docs/cmd/sql) uses ClickHouse's default.

To choose the behavior for both, set `join_use_nulls` in the source's location:

```shell
$ sq add 'clickhouse://user:password@host:9000/database?join_use_nulls=0' --handle @ch
```

A user with `readonly = 1` can't change settings, so ClickHouse refuses an outer join with
`Cannot modify 'join_use_nulls' setting in readonly mode`. With `join_use_nulls=0` in the location,
the query works, but returns default values instead of nulls.

### Table engine

When `sq` creates tables (e.g., via `--insert` or `tbl copy`), it uses the
[MergeTree](https://clickhouse.com/docs/en/engines/table-engines/mergetree-family/mergetree)
engine. MergeTree is the standard ClickHouse table engine for most workloads.

MergeTree requires an `ORDER BY` sorting key, and ClickHouse doesn't allow nullable columns in
it. A table created by `--insert` has every column `Nullable` and `ORDER BY tuple()`, which means
no sorting key. `sq tbl copy` orders by the first `NOT NULL` column of the source table, else
`tuple()`.

### Mutations

ClickHouse uses `ALTER TABLE ... UPDATE` instead of the standard SQL `UPDATE`. `sq` generates the
right SQL for you, and waits for the change to finish (`mutations_sync = 1`), so the data is
consistent as soon as the command returns.

### Rows affected

ClickHouse does not report the number of rows affected by DML operations
(`INSERT`, `UPDATE`, `DELETE`). When using `sq` with ClickHouse, you'll see
`rows affected: unsupported` in text output. In JSON, `rows_affected` is `null`.

### Type mapping

ClickHouse's type system is richer than `sq`'s
[kind system](/docs/concepts), so some type coarsening occurs.
Wrapper types such as `Nullable(T)` and `LowCardinality(T)` are unwrapped
before mapping. For example, `LowCardinality(Nullable(String))` is treated
as `String`, which maps to `kind.Text`.

| ClickHouse Type (read)                | sq Kind         | ClickHouse Type (write) | Notes                                                                |
| ------------------------------------- | --------------- | ----------------------- | -------------------------------------------------------------------- |
| `Int8`, `Int16`, `Int32`, `Int64`     | `kind.Int`      | `Int64`                 | All signed integers                                                  |
| `UInt8`, `UInt16`, `UInt32`, `UInt64` | `kind.Int`      | `Int64`                 | All unsigned integers                                                |
| `Float32`, `Float64`                  | `kind.Float`    | `Float64`               |                                                                      |
| `Decimal(P,S)`, `Decimal128(S)`, etc. | `kind.Decimal`  | `Decimal(18,4)`         | All Decimal variants                                                 |
| `Bool`                                | `kind.Bool`     | `Bool`                  |                                                                      |
| `String`, `FixedString(N)`            | `kind.Text`     | `String`                |                                                                      |
| `UUID`                                | `kind.UUID`     | `UUID`                  |                                                                      |
| `Date`, `Date32`                      | `kind.Date`     | `Date`                  |                                                                      |
| `DateTime`, `DateTime64`              | `kind.Datetime` | `DateTime`              | Including parameterized variants                                     |
| `Array(T)`                            | `kind.Text`     | `String`                | Serialized as comma-separated text (see [Array types](#array-types)) |
| `Enum8(...)`, `Enum16(...)`           | `kind.Text`     | `String`                |                                                                      |
| `Map(K,V)`, `Tuple(...)`              | `kind.Text`     | `String`                |                                                                      |
| —                                     | `kind.Time`     | `DateTime`              | ClickHouse has no time-only type                                     |
| —                                     | `kind.Bytes`    | `String`                | Binary data stored as String                                         |

Nullable columns are wrapped with `Nullable(T)` (e.g., `Nullable(String)`,
`Nullable(Int64)`). ClickHouse columns are non-nullable by default.

The mapping is not a perfect round-trip. For example, `Int8` and `Int64`
both become `kind.Int`, and `kind.Int` always maps back to `Int64`. Similarly,
`kind.Time` maps to `DateTime`, which reads back as `kind.Datetime`, and
`kind.Bytes` maps to `String`, which reads back as `kind.Text`.
See [#544](https://github.com/neilotoole/sq/issues/544).

#### Array types

`Array(T)` types (e.g., `Array(String)`, `Array(Int32)`) are serialized as
comma-separated text values. For example, `["Action", "Drama"]` becomes
`Action,Drama` as `kind.Text`. This means that the original array structure
cannot be reconstructed from the text representation.
See [#545](https://github.com/neilotoole/sq/issues/545).

`sq` can read arrays of non-nullable string, enum, integer, float and bool types, among others. It
can't yet read arrays of many other types, such as `Array(Nullable(String))`, `Array(Date)` or
`Array(UUID)`. A query that returns one fails with an error that names the column and its type:

```shell
$ sq sql "SELECT CAST(['2026-01-02'] AS Array(Date)) AS release_dates"
sq: column "release_dates": unsupported type Array(Date) (scanned as []time.Time)
```

A few types, such as `Map(String, Int128)` or an array of tuples of 128-bit
integers, make the ClickHouse Go driver panic while it reads the row, before `sq`
gets the value. The query then fails with an error that names the source, but
not the column:

```shell
$ sq sql --src @sakila/ch "SELECT CAST(map('a', 1) AS Map(String, Int128)) AS scores"
sq: query against @sakila/ch: read row: panic: reflect.Value.SetMapIndex: value of type big.Int is not assignable to type *big.Int
```

See [#1750](https://github.com/neilotoole/sq/issues/1750).

#### Binary data

ClickHouse has no binary or `BLOB` type. Its `String` type can hold any bytes, and stands in for
`BLOB`, `VARCHAR`, `CLOB` and `TEXT`. [This is intentional](https://github.com/ClickHouse/ClickHouse/issues/53482).

You can store binary data in ClickHouse, but you can't mark a column as binary. `sq` maps `String`
and `FixedString` to `kind.Text`, so a `kind.Bytes` value written to ClickHouse reads back as
`kind.Text`.

### Inspect field provenance

`sq inspect` populates the fields below from ClickHouse built-in functions
and the `system.tables` catalog.

#### Source-level fields

| Field                       | Source                                                            |
| --------------------------- | ----------------------------------------------------------------- |
| `name`, `schema`, `catalog` | `currentDatabase()`, which is the schema override if there is one |
| `user`                      | `currentUser()`                                                   |
| `db_product`                | `"ClickHouse " + version()`                                       |
| `db_version`                | `version()`                                                       |
| `size`                      | `SELECT SUM(total_bytes) FROM system.tables WHERE database = ?`   |

`--dbprops` and verbose JSON or YAML report the non-obsolete session settings from
`system.settings`. Use `catalog` for the database being inspected, including a schema override.
On servers that expose a `database` setting, that setting describes the session's database.

#### Per-table fields

| Field       | Source                                                                                      |
| ----------- | ------------------------------------------------------------------------------------------- |
| `row_count` | `total_rows` from `system.tables`. See [Row counts](#row-counts)                            |
| `size`      | `total_bytes` from `system.tables`                                                          |
| `layout`    | `sorting_key`, `partition_key` and `engine_full` (for sort directions) from `system.tables` |

#### Row counts

If ClickHouse doesn't report how many rows a table or view has, `sq` doesn't count them, because that
could run an expensive query. The row count is then unknown: an empty cell in text output, and `null`
in JSON and YAML. This happens for:

- Views, except for most materialized views that store their own rows. If you created the view with
  `TO`, its rows are in another table, and the count is unknown.
- Tables with some engines, such as `Distributed`, `File` and `TinyLog`.

To count the rows, query the table, as in `sq '@sakila/ch.film_list | count'`.

After a `DELETE`, the count of a `MergeTree` table can still include the deleted rows for a while.

## Related

- [#544](https://github.com/neilotoole/sq/issues/544): Type roundtrip issues (`kind.Time`, `kind.Bytes`)
- [#545](https://github.com/neilotoole/sq/issues/545): Array types flattened to CSV text
  (information loss)
