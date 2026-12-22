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
real-time analytics. The driver requires ClickHouse 25.8 or later, and is tested against 25.8, 26.3, 26.8 and 26.11.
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
sq add 'clickhouse://default:@localhost:9000/default'
```

With authentication:

```shell
sq add 'clickhouse://user:password@host:9000/database' --handle @ch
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

## Notes

### Active schema & catalog

ClickHouse "database" maps to `sq`'s [schema and catalog](/docs/concepts/#schema--catalog) concepts.

When executing a `sq` query, you can use `--src.schema` to specify the active schema.

```shell
sq --src.schema=system '.tables | .[0:3]'
```

### Table engine

When `sq` creates tables (e.g., via `--insert` or `tbl copy`), it uses the
[MergeTree](https://clickhouse.com/docs/en/engines/table-engines/mergetree-family/mergetree)
engine. MergeTree is the standard ClickHouse table engine for most workloads.

MergeTree requires an `ORDER BY` sorting key, and ClickHouse doesn't allow nullable columns in
it. A table created by `--insert` has every column `Nullable` and `ORDER BY tuple()`, which means
no sorting key. `sq tbl copy` orders by the first `NOT NULL` column of the source table, else
`tuple()`.

### Mutations

ClickHouse does not support standard SQL `UPDATE` syntax directly. Instead,
it uses `ALTER TABLE ... UPDATE` for mutations. `sq` handles this transparently:
you can use `sq` normally and the driver generates the correct ClickHouse-specific
SQL. Mutations are forced to execute synchronously (via `mutations_sync = 1`)
so that data is consistent immediately after the operation returns.

### Rows affected

ClickHouse does not report the number of rows affected by DML operations
(`INSERT`, `UPDATE`, `DELETE`). When using `sq` with ClickHouse, you'll see
`rows affected: unsupported` in text output, or `-1` in JSON/YAML/etc output.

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

Arrays of non-nullable string, enum, integer, float and bool types, among others, can be read.
Arrays of many other element types, such as `Array(Nullable(String))`,
`Array(Date)` or `Array(UUID)`, can't be read yet. When `sq` reads a row with such
an array, the query fails with an error that names the column and its type:

```shell
$ sq sql "SELECT CAST(['2026-01-02'] AS Array(Date)) AS release_dates"
sq: column "release_dates": unsupported type Array(Date) (scanned as []time.Time)
```

A few types, such as `Map(String, Int128)` or an array of tuples of 128-bit
integers, make the ClickHouse Go driver panic while it reads the row, before `sq`
gets the value. The query then fails with an error that names the source, but
not the column:

```shell
$ sq sql "SELECT CAST(map('a', 1) AS Map(String, Int128)) AS scores"
sq: query against @sakila_ch: read row: panic: reflect.Value.SetMapIndex: value of type big.Int is not assignable to type *big.Int
```

See [#1750](https://github.com/neilotoole/sq/issues/1750).

#### Binary data

ClickHouse has no dedicated binary or `BLOB` type. Its `String` type holds
arbitrary bytes (including null bytes) and deliberately stands in for `BLOB`,
`VARCHAR`, `CLOB`, and `TEXT`. Binary data therefore stores fine, but a column
cannot be marked as binary versus text: `sq` maps `String` and `FixedString` to
`kind.Text`, and a `kind.Bytes` value written to ClickHouse reads back as
`kind.Text`. This is intentional upstream (see
[ClickHouse/ClickHouse#53482](https://github.com/ClickHouse/ClickHouse/issues/53482)),
not a gap awaiting a fix, so a faithful binary column is not representable on
ClickHouse.

### Inspect field provenance

`sq inspect` populates the fields below from ClickHouse built-in functions
and the `system.tables` catalog.

#### Source-level fields

| Field                       | Source                                                          |
| --------------------------- | --------------------------------------------------------------- |
| `name`, `schema`, `catalog` | `currentDatabase()`                                             |
| `user`                      | `currentUser()`                                                 |
| `db_product`                | `"ClickHouse " + version()`                                     |
| `db_version`                | `version()`                                                     |
| `size`                      | `SELECT SUM(total_bytes) FROM system.tables WHERE database = ?` |

#### Per-table fields

| Field       | Source                                                                                            |
| ----------- | ------------------------------------------------------------------------------------------------- |
| `row_count` | `total_rows` from `system.tables` (note: approximate for some engines such as `MergeTree` family) |
| `size`      | `total_bytes` from `system.tables`                                                                |
| `layout`    | `sorting_key`, `partition_key` and `engine_full` (for sort directions) from `system.tables`       |

## Related

- [#544](https://github.com/neilotoole/sq/issues/544): Type roundtrip issues (`kind.Time`, `kind.Bytes`)
- [#545](https://github.com/neilotoole/sq/issues/545): Array types flattened to CSV text
  (information loss)
