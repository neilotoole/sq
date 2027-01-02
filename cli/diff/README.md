# `sq diff` internals

Contributor notes for the `cli/diff` package, which implements
[`sq diff`](https://sq.io/docs/diff). This covers how the diff works and why it is designed the
way it is. For usage, see the [user docs](https://sq.io/docs/diff).

`sq diff` is marked beta. Expect the details here to change.

## What gets compared

`sq diff` compares two sources (`@a @b`) or two tables (`@a.t1 @b.t2`). The mode flags select
what is compared:

| Mode         | Compares                              | Implemented in |
| ------------ | ------------------------------------- | -------------- |
| `--overview` | source metadata, without schema       | `overview.go`  |
| `--dbprops`  | database/server properties            | `dbprops.go`   |
| `--schema`   | table structure, optionally row count | `schema.go`    |
| `--counts`   | row count of each table               | `schema.go`    |
| `--data`     | row values                            | `tabledata.go` |

With `--schema`, `--counts` adds the row count to the structure, and an unknown count is left out.
Without `--schema`, the counts have their own diff, and an unknown count is an error. That error is
returned after the other differs finish, so that it doesn't cancel them (see `unknownCounts`). The
data differs, for example, can run at the same time, with `--counts --data`.

Rows are counted only if the diff compares the counts, because counting can be slow, or fail. Every
differ that reads a table's metadata asks for it with `Config.rowCounts`, even if it doesn't use the
count, so that they share the cached metadata, and each table is counted once at most. The overview
never needs the counts.

The metadata modes render each side to YAML (`render.go`) and diff the text. `--data` is
different: it streams rows from both tables and compares them record by record. Most of the
complexity, and the rest of this document, is about `--data`.

`exec_source.go` and `exec_table.go` are the entry points for source-level and table-level diffs.
A source-level `--data` diff compares every table in the union of both sources' table names, so a
table that exists on only one side is diffed against a missing table (see
[Invariants](#invariants)).

## The `--data` pipeline

A table data diff (`diffTableData`) runs as a set of goroutines connected by channels:

```text
query td1 ──> rs1.recCh ─┐
                         ├─> collation ──> recPairsCh ──> recordDiffer.exec ──> RecordHunkWriter
query td2 ──> rs2.recCh ─┘     (pairs)                      (hunks)              (text, csv, ...)
```

1. **Queries.** Each table is read with an SLQ query built by `dataQuery`. Each query writes
   records into a `dbResults`, a minimal `libsq.RecordWriter`.
2. **Collation.** One goroutine reads both record streams and pairs them up into `record.Pair`
   values. A pair with a nil side means a row exists in only one table. This is the only place
   that decides which row is compared with which.
3. **Hunks.** `recordDiffer.exec` groups differing pairs, plus context pairs, into hunks. It keeps
   a small trailing buffer of pairs for the context lines before a difference.
4. **Rendering.** A `RecordHunkWriter` renders each hunk in the output format. The text and csv
   formats have native writers (`cli/output/tablew/tablewdiff.go`, `cli/output/csvw/csvdiff.go`)
   that walk the pairs directly. Other formats (json, yaml, markdown, ...) go through
   `recordHunkWriterAdapter`, which renders each side with the format's ordinary record writer and
   diffs the resulting text.

### Rows in hunk headers

In the text, csv, tsv, jsonl and jsona formats, the numbers in a hunk header count rows. In jsonl and
jsona, each row is one line. In text, csv and tsv, a value with a newline takes several lines, but
the diff writers still count it as one row. In the others (json, yaml, markdown, html and xml), the
numbers aren't row numbers, so the header also gives the table rows
([#1855](https://github.com/neilotoole/sq/issues/1855)):

| Header                                            | Meaning                                                |
| ------------------------------------------------- | ------------------------------------------------------ |
| `@@ -27,7 +27,7 @@ row 12`                        | Row 12 of both tables                                  |
| `@@ -27,7 +27,7 @@ rows 12-14`                    | Rows 12 to 14 of both tables                           |
| `@@ -27,7 +27,12 @@ rows 12-14 left, 11-14 right` | The rows have different numbers in the two tables      |
| `@@ -3,7 +2,0 @@ row 3 left`                      | The hunk shows only the left table, e.g. a removed row |
| `@@ -6,0 +7,7 @@ row 31 right`                    | The hunk shows only the right table, e.g. an added row |

- **The rows are those of the text hunk**, not of the whole group of rows that was rendered. A row
  counts if the hunk has at least one line of it, changed or context. So the range can start with a
  row of which the hunk shows only the closing `},`. `addHunkRows` works this out from where each
  record starts and ends in the rendered text, which the adapter gets by flushing the record writer
  after each record.
- **A line that's added or removed inside a row doesn't make the row one-sided.** With
  `--unified 0`, such a hunk only has lines from one table: for example, XML leaves out an element
  whose value is now NULL. The row is still in both tables, so the header gives both, as in
  `row 12`. This only covers a hunk that shows a part of one row. Lines such as `},` and `{` are the
  same in every row, so if an added row is next to a changed one, the text diff can match a line with
  another row's. Then a hunk can still give one side for a row that's in both tables: if row 2 is
  added and row 3 is changed, a JSON hunk can say `rows 2-3 right`.
- **Rows are numbered from 1 in each table**, in the order that the diff reads them, which is key
  order for key-aware matching. The two sides are counted separately, so the numbers stay right
  after an added or removed row, unlike the start lines before them.
- **If a hunk has no line of any row, the header gives the rows of the whole group.** That happens
  if the hunk is all in the document's header, for example because a column has a different name in
  each table's Markdown header, or if the whole document is on one line, as in compact JSON.

The numbers before the second `@@` count lines. The start lines usually aren't lines of the full
output: each group is rendered as a document of its own, and the group's row offset is added to the
line number in that document, for the group's first text hunk only. `patch` finds the lines anyway,
by their context.

### Memory

Nothing in the pipeline holds a whole table in memory. Memory is bounded by the channel buffers
(`tuning.record-buffer`) and the size of the largest hunk (`diff.max-hunk-size`).

## Row matching

How rows are paired decides whether the diff is useful. There are two strategies, chosen per
table pair before the queries start.

### Key-aware matching

When both tables have a usable primary key, both queries are ordered by the key
(`dataQuery` appends `| order_by(."pk")`), and `mergeRecordsByKey` merges the two ordered streams
the way a merge join does, with one record of lookahead per side:

- key only in the left table: removed (`-`)
- key only in the right table: added (`+`)
- key in both, values differ: changed (`-old`, `+new`)
- key in both, values equal: unchanged (context only)

The eligibility check is `pkMergeKey`. A primary key is usable only if:

- both tables have one, over the same set of column names. Key columns are matched by name, so
  the table column order doesn't matter. Both queries are ordered by the key columns in the left
  table's column order;
- every key column is an integer (`kind.Int`);
- no key column is nullable;
- no key column name contains `"` or `\`.

The integer rule exists because the merge is only correct if the database's `ORDER BY` order
matches the order `compareIntKey` uses in process. Integer ordering is the same on every
database. String ordering isn't: it depends on the database's collation, and often on the
column's. Supporting string keys means solving that first.

The nullable rule exists because a NULL key can't be compared as an integer, and databases
disagree on where NULLs sort. Most databases don't allow NULL in a primary key, but SQLite does
for any key column that isn't the rowid alias, such as `id INT PRIMARY KEY`. For this to work,
drivers must report nullability accurately: the SQLite and rqlite drivers report an
`INTEGER PRIMARY KEY` rowid alias as not nullable, even without an explicit `NOT NULL`.
`TestDiff_Data_PKAlignAllDrivers` checks that key matching is used for each SQL driver.

The name rule exists because the `order_by` selector is SLQ, and the SLQ parser doesn't unescape a
quoted selector: `."a\"b"` reaches the SQL renderer as `a\"b`. The resulting `ORDER BY` names a
column that doesn't exist, which SQLite treats as a string literal, so the rows arrive unsorted.

The merge also relies on the decoded key values keeping the database's equality and order. On
rqlite that doesn't hold for very large keys: rqlite returns results as JSON, and gorqlite
decodes every number as `float64`, so integers beyond 2^53 lose precision and distinct keys can
decode as equal. This is accepted for now (see [Known limitations](#known-limitations)).

### Positional matching

Without a usable key, `collatePositional` pairs row 1 with row 1, row 2 with row 2, and so on, in
the order the database returns them. This works when the tables differ only in place. A
single inserted or deleted row, though, puts every following row out of step, and the diff
reports all of them. For example, with ids `1,3,4,6` on the left and `1,2,3,4,5,6` on the right,
positional matching compares `3` with `2`, `4` with `3`, and so on to the end of the table.
Key-aware matching reports exactly two added rows.

This cascade was the original problem in
[#947](https://github.com/neilotoole/sq/issues/947): two copies of a MySQL table that differed by
5 rows produced a diff of over 31,000 lines. When the diff falls back to positional matching, it
says so with a note at the end of the output, so a cascade is never mistaken for real
differences. If one table has no rows, or doesn't exist, every row is one-sided and nothing can be
out of step, so the note is left out.

#### Stable reads

SQL doesn't guarantee row order without `ORDER BY`, and some databases return a plain table read
in a different order each time, so positional matching could pair unrelated rows, and report
differences between identical tables
([#1598](https://github.com/neilotoole/sq/issues/1598)):

- PostgreSQL, with `synchronize_seqscans` on (the default), can start a sequential scan of a table
  larger than a quarter of `shared_buffers` where an earlier scan of the table stopped, or join a
  concurrent scan. A diff that stops early with `--stop` leaves exactly that state behind. A server
  tuned for parallel queries can also read the table with a parallel sequential scan, whose
  workers return rows in whatever order they read them.
- ClickHouse reads a table's parts in parallel, so any table with more than one part, or with one
  large part, comes back in a different order each time.
- DuckDB returns a table's rows in insertion order while `preserve_insertion_order` is on (the
  default), but never guarantees the order of a `GROUP BY`, so a multi-threaded read of a view can
  return its rows in a different order each time
  ([#1804](https://github.com/neilotoole/sq/issues/1804)).

So each side reads its table as its dialect's `dialect.StableRead` describes (`stableRead` and
`stableOrders` in `stableread.go`):

- **PostgreSQL** runs the query in a transaction, rolled back afterwards, after turning off
  `synchronize_seqscans` and setting `max_parallel_workers_per_gather` to 0 for the transaction
  (`StableRead.TxStmts`, run by the query pipeline from `libsq.QueryContext.TxStmts`). The first
  two statements each set a setting with `set_config`, from the setting's row in `pg_settings`
  (`stableReadSetting`), so on a server that doesn't have the setting it does nothing. `SET LOCAL`
  fails there: PostgreSQL 9.5 has no `max_parallel_workers_per_gather`, and with `SET LOCAL` a diff
  of keyless tables failed on it with `unrecognized configuration parameter`. Those two read
  `pg_settings`, which every role can by default. On a server where `SELECT` on `pg_settings` is
  revoked from `PUBLIC`, the diff fails with `permission denied for view pg_settings`, and the error
  gives the statement that failed. The settings end with the transaction, so they can't stay on a
  pooled connection or reach another client behind a pooler such as PgBouncer. A third statement,
  `DISCARD PLANS`, makes the server plan the query under the settings. The driver keeps each query
  as a prepared statement on its connection, and the server keeps the plan of a prepared statement
  that has no parameters, even when a setting changes. Without `DISCARD PLANS`, a connection that
  had read the table before, outside the transaction, read it again with that plan, parallel
  workers included: on a pool of one connection that had read the left table once, with parallel
  scans favored, a diff of two identical 450,000-row tables reported differences in 6 of 6 runs on
  PostgreSQL 9.6 and on 18, and with `DISCARD PLANS`, in none. The plan made under the settings
  stays cached after the transaction ends: a later read of the table on that server connection can
  run without parallel workers, until the server plans it again, and a pooler such as PgBouncer can
  give the connection to another client. A pooler in statement mode rejects the
  transaction: through PgBouncer with `pool_mode = statement`, the diff fails with
  `transaction blocks not allowed in statement pooling mode`. The rollback also undoes a write the
  query makes, such as an audit row inserted by a function that a view calls, which a read outside a
  transaction keeps. It doesn't undo everything: a sequence that `nextval` advanced stays advanced.
  The settings cover a sequential scan of a table, not every query. They don't choose the plan: if
  the planner reads the table another way, the rows come back in that plan's order. With
  `enable_seqscan` off, for example, a table that has an index on all its columns is read by an
  index-only scan, in the index's order. A view can still return its rows in a different order each
  time: a `UNION ALL` over `postgres_fdw` foreign tables on different foreign servers, with
  `async_capable` set, returns each table's rows as they arrive, and a diff of such a view against
  itself, with 20,000 rows in each table, reported differences in 8 of 8 runs, with or without the
  settings. Each read runs the three statements first: each of the first two looks up one row of
  `pg_settings`, and `DISCARD PLANS` makes the server plan each prepared statement on the
  connection again the next time it runs. Ordering the query instead, on a table with no index that
  gives the order, would cost a full sort of the table before the first row arrives: on 5M rows, an
  early `--stop` took 1.4 s with an integer first column and about 9 s with a text first column,
  against 0.2 to 0.5 s unordered.
- **ClickHouse** orders the query by the table's columns (`StableRead.OrderByColumns`), except those
  whose type can't appear in `ORDER BY` (`Variant`, `Dynamic`, `AggregateFunction`, `QBit` and
  `Geometry`, alone or nested). The columns of the table's sorting key come first, as `sq inspect`
  reports it in `layout.sort_order`, and the other columns follow, in the order the read returns
  them. Each part is stored sorted by the sorting key, so ClickHouse merges the sorted parts, and
  usually sorts only the rows that share a key value. Ordered by the columns in column order
  instead, unless that order starts with the sorting key, it sorts the whole table before it returns
  the first row. On a 50M-row table whose sorting key is its second column, an early `--stop` read
  about 2.5M rows of each table and used 60 MiB of server memory, against all 50M rows and 1.2 GiB
  ordered by the columns in column order.
  - The sorting key is used up to its first expression, such as `toDate(ts)`, because SLQ's
    `order_by` takes only columns
    ([#1671](https://github.com/neilotoole/sq/issues/1671)), or its first column that `SELECT *`
    doesn't return, a hidden MATERIALIZED column. The diff doesn't compare such a column, so two
    copies can hold different values in it for the same compared row, such as a value set
    explicitly on insert, and ordering by it would put their rows in a different order. A table
    whose sorting key starts with a hidden MATERIALIZED column is sorted in full.
  - Only the columns that `SELECT *` returns, which the diff compares, are ordered by. It doesn't
    return EPHEMERAL columns, and by default doesn't return MATERIALIZED and ALIAS columns; the
    source settings `asterisk_include_materialized_columns` and `asterisk_include_alias_columns`
    make it return those. It doesn't always return the columns in the table's column order, either:
    an ALIAS column that the setting includes comes after the table's ordinary columns, wherever
    the table declares it, and on ClickHouse 25.8 with the old analyzer (`enable_analyzer = 0`), so
    does an included MATERIALIZED column. The table's metadata doesn't say any of that, so the diff
    asks ClickHouse. Before a sorted read of a table, it runs the read for no rows
    (`resultColumns`, which adds `LIMIT 0`), and takes the columns, and their order, from the
    result. With no row to return, ClickHouse usually doesn't read the table's data: on a 20M-row
    table, and on a view that aggregates it and a view that sorts it, the query read 0 rows. Some
    views do make it read rows, though. Over a 1M-row table, on ClickHouse 25.8 and 26.11, the read
    for no rows of a view with a scalar subquery, and of a view whose `WHERE` has an `IN` subquery,
    each read all 1M rows, and that of a view with a subquery in its `FROM` read none. On 25.8,
    that of a view with a window function read 327,680 of the 1M rows; on 26.11, it read none. The
    order doesn't need a hidden column: rows that tie on every column the diff compares look the
    same to the diff, in any order. Ordering by a hidden column would also bring in values the diff
    can't see, and can fail where `SELECT *` doesn't: ClickHouse rejects an `ORDER BY` on an
    EPHEMERAL column, which has no value, and computes an ALIAS column, or a MATERIALIZED column
    that `ALTER TABLE` added after a part was written, for every row, which fails if its expression
    does, as `toDate(s)` does on a string that isn't a date.
  - The read for no rows runs before the data read, as a separate query, so the table can change
    in between. If its column order changes, as after `ALTER TABLE ... MODIFY COLUMN ... FIRST`,
    that run's order was built for the old columns, and the rows can come out of step. A diff of
    a two-row table against a view of the same rows, which exited 0 before and after such a
    change, showed both rows as changed during it, under the note for sorted rows, and exited 1.
    Every diff reads a table's metadata before its rows, with the same gap.
  - Both tables must be read in the same order for their rows to line up. The diff compares the two
    tables' columns by position: the first column that `SELECT *` returns from one table with the
    first from the other, whatever their names. So if both are ClickHouse tables, the two orders are
    built by position too (`pairedOrders`). Each table is ordered by its own column at each
    position, and both use only the sorting key positions that the two keys share at their start, in
    the same direction. Two copies of a table with the same sorting key share all of it. A column
    that's renamed in one table is still ordered with its counterpart, and a column isn't ordered
    with a column of the other table that only shares its name, such as a hidden ALIAS column.
  - If both are ClickHouse tables, a column whose type sorts differently in the two tables is left
    out of both orders, and the shared sorting key ends before it; the key columns after it are
    ordered with the other columns. ClickHouse sorts each table by its own type, and two types can
    read as the same values but sort them differently: `Enum8('b' = 1, 'a' = 2)` sorts by the
    numbers, so `b` comes before `a`, but `String` sorts `a` first, and `UUID` sorts by its two
    64-bit halves rather than as text. Ordered by such a column, rows that tie on every other column
    come out in a different order in the two tables wherever the two types order their values
    differently, and do so every time. `StableRead.SortType` says which types sort alike: on
    ClickHouse, a type sorts like the type it wraps in `Nullable` or `LowCardinality`, every integer
    type sorts like every other, and so do every floating-point type and every `Decimal` type,
    whatever its precision and scale. `Date` sorts like `Date32`, and `DateTime` like `DateTime64`,
    at any precision and in any time zone. Any other two types that differ are taken to sort
    differently.
  - If an order leaves out a column that the diff compares, because of its type, the table's stored
    order comes last (`StableRead.StoredOrder`, `storedOrder`). On a table of the MergeTree family,
    that's the virtual columns `_part_index` and `_part_offset`: the row's part, and its place in
    the part. Rows that tie on the ordered columns, but differ in a column left out, then come back
    in the order the table stores them, which is the order a read on one thread returns them in, so
    a table and a copy that store those rows in the same order line up. Without the stored order,
    ClickHouse's sort decides the order of such rows, and can decide differently for each table: its
    sort of a `String` column doesn't keep tied rows in order, but its sort of a
    `LowCardinality(String)` column does. A 100-row table of a `LowCardinality(String)` column and
    an `Enum8` column, diffed against its `sq --insert` copy, whose columns are both
    `Nullable(String)`, then showed differences in each of 3 runs. The order doesn't use
    `_part`, the part's name: it sorts as text, so `all_10_10_0` comes before `all_2_2_0`, and the
    order of tied rows would change when parts are merged. If no compared column is left out, the
    stored order isn't added: rows that tie on every compared column look the same to the diff.
    Sorting by the two columns costs memory. On a 20M-row table of four narrow columns, a full read
    ordered from the sorting key took 3.3 to 3.6 s and 335 MiB of server memory without them, and
    3.5 to 5.4 s and 490 MiB with them. Sorted in full, it took 4.5 s and 345 MiB without them, and
    4.8 s and 680 MiB with them. The read also needs the `SELECT` privilege on the two columns. A
    user whose grant lists the table's columns, such as `GRANT SELECT(k, v)`, needs `_part_index`
    and `_part_offset` in the list too. Without them, the diff fails with ClickHouse's access
    error, which names the missing grant.
  - If that leaves no column that both tables can be ordered by, such as when every column's type
    differs, both tables are read in their stored order alone. Their rows then line up only if both
    tables store them in the same order, which a copy written in another order doesn't: a table in
    3 parts and its `sq --insert` copy, read that way, showed differences in each of 3 runs. If
    either table has no stored order, as a view or a `Log` table doesn't, both reads are ordered by
    the columns whose types differ after all, so that each read still repeats, and two types that
    differ but do sort alike still line up.
  - A table with no column to order by, and no stored order, is read as it is: for example, a view
    whose only column is a `Variant`. The diff doesn't fail for want of an order. sq can't read a
    `Variant` value yet, though, so the diff of such a view fails at its first row with a scan
    error, as any read of it does.
  - A table with no sorting key, or none that it shares with the other table, is sorted in full.
    Diffing two keyless 50M-row tables used 1.2 GiB of server memory, and took 1.4 to 6.9 s to
    stop early.
  - A descending `Nullable` key column is also sorted in full: the table stores its NULLs first,
    but `ORDER BY col DESC` puts them last, and SLQ's `order_by` can't say `NULLS FIRST`.
  - If the other table isn't a ClickHouse table, only the ClickHouse side is ordered (`sideOrder`),
    by its whole sorting key and then its other columns. The rows line up only if the other table is
    stored in the same order, such as a table loaded in order of its first column.

  Ordering also makes the result independent of the part layout: `max_threads = 1` would make a
  read repeatable, but two copies of a table with different part layouts, which background merges
  change at any time, would still differ.

  If ClickHouse rejects the `ORDER BY`, the diff fails, and the error says that sq read the table
  in sorted order (`execDataQuery`). That happens when the sort exceeds a server limit, such as
  `max_rows_to_sort` or `max_memory_usage`, or a column's type can't be ordered, such as a type
  added in a later release that `Unsortable` doesn't know. Reading the table unordered instead
  would pair unrelated rows, and the diff would report differences between identical tables.
- **BigQuery**, which also returns a table's rows in no fixed order, orders the query by the table's
  columns, in column order: it has no `StableRead.StoredOrder`. `JSON`, `GEOGRAPHY`, `ARRAY` and
  `STRUCT` columns are left out of the sort. Otherwise it works as for ClickHouse. The sort is free,
  and so is the read for no rows. BigQuery sorts the final result in a single worker, so the sort of
  a very large table can fail.
- **DuckDB** orders both queries by the tables' columns, in column order, but only if both tables are
  in DuckDB and at least one of them is a view (`StableRead.OrderPair`). Two tables are read as they
  are, and so is a DuckDB table or view compared with a table from another driver. Sorting a table
  would lose its insertion order, which is what lines it up with the CSV file or SQLite table that it
  was loaded from, and keeps a row added at the end of a copy from putting other rows out of step.
  - Each column is followed by `ASC NULLS LAST`, and a `VARCHAR` column by `COLLATE C` before that
    (`StableRead.SortClause`, rendered through `libsq.QueryContext.SortClauses`, because SLQ's
    `order_by` can't express either). The two sources can have different `default_order`,
    `default_null_order` and `default_collation` settings, which would otherwise sort them
    differently. In a collation such as `NOCASE`, `abc` and `ABC` tie, and could come back in either
    order. DuckDB permits `COLLATE` only on a `VARCHAR`, so a nested one, as in `VARCHAR[]`, sorts by
    its own collation.
  - Every DuckDB type can be ordered by. Every integer type sorts like every other, and so do both
    floating-point types, every `DECIMAL`, and every `TIMESTAMP` without a time zone. The stored order
    of a table is `rowid`. A view has none.
  - If the metadata of either table can't be fetched, both are read as they are, rather than the diff
    failing. DuckDB matches a table's name without regard to case, but the metadata lookup doesn't,
    so that includes a table or view whose name is given in another case.
  - A table on a source with `preserve_insertion_order=false` is still read in no fixed order. Sorting
    wouldn't fix that: with the setting off, DuckDB 2.0 can return a large result out of order even
    with an `ORDER BY` ([duckdb/duckdb#30665](https://github.com/duckdb/duckdb/issues/30665)), so a
    large view on such a source can still differ from itself too.
- Every other driver reads the table as is. SQLite, MySQL and SQL Server returned the
  same order on every repeated read tested, and MySQL and SQL Server also during concurrent scans
  of the same table.

On every driver but ClickHouse and BigQuery, and DuckDB when it sorts, the order is stable, but it is still the order in which
each table is stored, so two tables that hold the same rows in a different order still don't line
up. For example, PostgreSQL writes an updated row's new version elsewhere in the table, and SQL
Server writes a parallel `SELECT ... INTO` copy in a different order. The fallback note says so.
Matching keyless tables on the whole row, instead of by position, would fix that (see
[Prior art](#prior-art)).

ClickHouse sorts the rows, so two ClickHouse tables whose columns sort alike, position by position,
line up when they hold the same rows, whatever order they store them in. The exception is rows that
tie in the sort but that the diff tells apart. Rows that differ only in a column left out of the
sort come back in each table's stored order, so they line up only if both tables store them in the
same order. Rows that differ only in values that ClickHouse sorts as equal but sq reads as
different, such as `[-0]` and `[0]` in an `Array(Float64)` column, come back in whatever order the
sort leaves them. The reverse is values that ClickHouse sorts apart but sq reads as the same: sq
reads an array as its elements joined by commas
([#545](https://github.com/neilotoole/sq/issues/545)), so `['a,b']` and `['a','b']` in an
`Array(String)` column both read as `a,b`. The diff can't tell such rows apart. If two tables
differ only in such values, and the values sort to the same places in both, the diff shows no
difference. If a value sorts its row to another place in one table, past rows that read
differently, the diff shows rows that look the same, in a different order. A ClickHouse table and a
table from another driver line up only if
the other table is stored in the same order. When both tables were read sorted by every column the
diff compares, each sorted the same way in both (`sameOrder` from `stableOrders`), the note leaves
out the same rows in a different order, and adds a changed value that moves a row: the row's new
place in the sort puts the rows between its old and new places out of step. If either sort left out
a column, the note is the same as on any other driver.

A ClickHouse side whose table metadata can't be fetched, or reports that the table doesn't exist,
or whose read for no rows fails (`sortedColumns`), has no order to read its table in. Its read runs
unsorted, and is stopped at its first row (`readUnsorted`): if there is one, the side fails, as
when the sort itself fails, and the error is reported as that side's query error, at once. If the
read returns no rows, it's the side's result, as from any read. The read is the check for a row,
run once, so that the two can't disagree, as they could for a view that returns rows at random, or
under a source setting such as ClickHouse's `offset`. If the read fails before its first row, the
error includes the error that left the side without an order, which names the table. A table that
doesn't exist needs no order either, so its diff goes on. When the fetch of the pair fails, the
metadata of each sorted side is fetched on its own, so that the error names the side that failed,
and the other side is still sorted.

### Prior art

Database diff tools match rows by key. Without one, they refuse, ask the user for key columns, or
treat the whole row as the key. Only generic text diffs, and sq's fallback, compare by position.

| Tool                                         | Matches rows by                                          | Without a key                                                                     |
| -------------------------------------------- | -------------------------------------------------------- | --------------------------------------------------------------------------------- |
| [SQLite `sqldiff`][sqldiff]                  | rowid, or the declared primary key with `--primarykey`   | uses rowid                                                                        |
| [SQL Server `tablediff`][tablediff]          | primary key, identity or ROWGUID column                  | refuses                                                                           |
| [Redgate SQL Data Compare][redgate]          | primary key, unique index or constraint, or a custom key | needs a custom key                                                                |
| [dbForge Data Compare][dbforge]              | primary key, unique identifier, or a custom key          | excludes the rows; optionally uses the first column, or all mapped columns        |
| [DBeaver Data Compare][dbeaver]              | unique key, or key columns chosen by the user            | the user chooses key columns                                                      |
| [Oracle `DBMS_COMPARISON`][oracle]           | an index column that uniquely identifies rows            | not supported                                                                     |
| [data-diff][data-diff], [reladiff][reladiff] | a key given with `-k`, which needn't be declared         | assumes a column named `id`                                                       |
| [Google Data Validation Tool][dvt]           | `--primary-key`                                          | no row-level validation                                                           |
| [datacompy][datacompy]                       | `join_columns`                                           | requires join columns                                                             |
| [spark-extension `diff`][spark-ext]          | optional id columns                                      | matches whole rows: inserts and deletes only                                      |
| [Dolt][dolt]                                 | primary key                                              | adds and deletes only                                                             |
| [daff][daff]                                 | key columns given with `--id`                            | heuristic                                                                         |
| [qsv `diff`][qsv]                            | key columns, default column 0                            | uses column 0                                                                     |
| [SQL Workbench/J `WbDataDiff`][wbdiff]       | primary key                                              | needs a key                                                                       |
| [DataGrip Compare Data][datagrip]            | not documented                                           | not documented; a "Tolerance" setting treats rows differing in N columns as equal |

Notes:

- **Duplicate key values.** Tools that accept a user-chosen key warn that it must be unique.
  DBeaver says results can be incorrect, dbForge marks such rows as conflicts, and datacompy pairs
  duplicates within a key arbitrarily.
- **Whole-row matching** is the established fallback for tables with no key: Dolt, spark-extension
  without id columns, and dbForge's all-mapped-columns option. Dolt's handling of keyless tables is
  described in [this post](https://www.dolthub.com/blog/2020-12-21-keyless-tables): with no row
  identity, every change is an add or a delete. That is a better fallback than positional matching,
  and a candidate for future work ([#1390](https://github.com/neilotoole/sq/issues/1390)).
- **data-diff** was archived by Datafold on May 17, 2024. [reladiff][reladiff] is a fork by its
  main author that keeps the same CLI. [namidiff][namidiff], a fork of reladiff, added string keys
  on MySQL and PostgreSQL by forcing a code-point collation on the key in the `ORDER BY`
  (`COLLATE "C"` on PostgreSQL, a binary collation on MySQL), so the database order matches an
  in-process comparison
  ([NamiLinkLabs/namidiff#8](https://github.com/NamiLinkLabs/namidiff/pull/8)).
- **DataGrip** compares 500 rows by default. It's an interactive viewer, not a tool for comparing
  whole tables.

### In-database checksums

Several tools avoid reading both tables in full. Each database hashes ranges of rows, only the
hashes cross the network, and the tool drills into the ranges whose hashes differ:

- data-diff's `hashdiff` splits the key range into segments and bisects the segments that differ.
- [pg_comparator][pg_comparator] (PostgreSQL, MySQL, SQLite) checksums each row, then combines
  the checksums with XOR into a tree of summaries and explores only the branches that differ.
- Oracle `DBMS_COMPARISON` splits the index column's range into buckets, hashes each bucket with
  `ORA_HASH` on both sides, and splits and rescans the buckets that differ.
- [Percona `pt-table-checksum`][pt-checksum] checksums chunks of rows, chunked by primary key or
  unique index, to check MySQL replicas.
- Google's Data Validation Tool can compare a hash of the selected columns (`--hash`).

All of them need a key or index to define the ranges, and the hash only matches if both sides
render each value identically, which across engines means per-engine normalization of types such
as timestamps and floats. sq reads both tables in full instead.

[data-diff]: https://github.com/datafold/data-diff
[datacompy]: https://capitalone.github.io/datacompy/pandas_usage.html
[datagrip]: https://www.jetbrains.com/help/datagrip/compare-data.html
[daff]: https://pypi.org/project/daff
[dbeaver]: https://dbeaver.com/docs/dbeaver/Data-compare/
[dbforge]: https://docs.devart.com/data-compare-for-postgresql/comparing-data/what-is-a-comparison-key.html
[dolt]: https://docs.dolthub.com/concepts/dolt/sql/primary-key
[dvt]: https://pypi.org/project/google-pso-data-validator/
[namidiff]: https://github.com/NamiLinkLabs/namidiff
[oracle]: https://docs.oracle.com/en/database/oracle/oracle-database/19/arpls/DBMS_COMPARISON.html
[pg_comparator]: https://www.cri.minesparis.psl.eu/people/coelho/sw/pg_comparator/
[pt-checksum]: https://docs.percona.com/percona-toolkit/pt-table-checksum.html
[qsv]: https://github.com/jqnatividad/qsv
[redgate]: https://documentation.red-gate.com/sdc/troubleshooting/unexpected-behavior-technical-questions/what-s-a-comparison-key
[reladiff]: https://github.com/erezsh/reladiff
[spark-ext]: https://github.com/G-Research/spark-extension/blob/v2.12.0/DIFF.md
[sqldiff]: https://sqlite.org/sqldiff.html
[tablediff]: https://learn.microsoft.com/en-us/sql/tools/tablediff-utility
[wbdiff]: https://www.sql-workbench.eu/manual/compare-commands.html

## Invariants

Changes to this package must preserve these:

- **No whole-table buffering.** Rows are streamed, and memory is bounded by the hunk size
  (`diff.max-hunk-size`). An earlier version ran out of memory on large tables
  ([#353](https://github.com/neilotoole/sq/issues/353)).
- **`--stop` is never silent.** `--stop N` stops after N differences, plus up to `-U` lines of
  trailing context. A difference found while collecting that context is not shown as context: it
  is a truncated difference, and the diff stops there. Otherwise both collation paths keep
  reading, without emitting, for up to `stopLookaheadRows` (1,000) rows, looking for another
  difference. If one exists they stop the queries (via `dbCancel(errz.ErrStop)`), and the
  `stopped after N differences; more exist` trailer is printed. If the look-ahead reaches its cap
  first, they stop the queries via `dbCancel(errStopUnchecked)`, and the trailer says the
  remaining rows weren't compared. If the data ends first, there is no trailer. The trailer must
  never claim a truncation that didn't happen. The cap matters because the diff document can't be
  read until it's sealed: an unbounded look-ahead delays all output until the end of the table.
  Both paths share this logic in `stopTracker`.
- **A missing table is empty.** If a table doesn't exist on one side, the query engine never
  calls `dbResults.Open`, so the query goroutine calls `signalNotExist` to signal end-of-data.
  Without it, the collation would report that the query returned no results.
- **Unified-diff headers follow GNU diff.** The native writers build `@@ -l,s +l,s @@` headers
  with `diffdoc.HunkRange`, using separate counts for each side and GNU diff's conventions,
  including the start line of an empty range. `TestDiff_Data_HunkHeaderCounts` checks single-hunk
  headers against GNU diff output. Later hunks don't yet have a correct left start line (see
  [Known limitations](#known-limitations)).
- **A diff with context applies as a patch**, apart from the cases in
  [Known limitations](#known-limitations). The counts in a hunk header are always lines, never rows,
  because tools such as `patch` use them to find the end of the hunk. Every text hunk needs its own
  header, including when one group of rows renders to several: without it, the lines that the diff
  skips look like they aren't there. `TestDiff_Data_ApplyPatch` applies diffs in each format that
  goes through the adapter. The rows go after the second `@@` instead (see
  [Rows in hunk headers](#rows-in-hunk-headers)).
- **Errors seal the document.** On error, the collation sets the cause before closing
  `recPairsCh`, so the consumer can't seal the diff document with a nil error while the real
  error is still in flight.
- **A query error is reported if and only if the diff reads that far, or is certain to.** The query
  engine closes a query's record channel before it returns the query's error, so the collation reads
  each side via `dbResults.next`, which treats a closed channel as the end of the data only once the
  query has returned without error. With a `--stop` limit (above 0), a query doesn't cancel the diff
  itself: the diff can stop before it reaches the row that failed, which makes the error moot, and
  if the query canceled the diff, the outcome would depend on timing
  ([#1602](https://github.com/neilotoole/sq/issues/1602)). So that a slow other side doesn't delay
  an error the diff is certain to report, `next`, `waitOpen` and `wait` watch the other side's
  query. If that query failed, and the collation is certain to read its error before it could stop,
  given how far it has got, they return the error at once. The positional collation works that out
  from `stopTracker.minPairsToStop`; the key merge only when it must read that side before it pairs
  another record, and has none of its records left to read. Otherwise the error waits until the
  collation reads up to it or stops, as a diff that read both sides in order would, and so does an
  error that arrives while the collation is blocked handing a pair to the exec goroutine, as when
  the hunk writer is slow. The wait is bounded only by those: a hunk writer that never returns holds
  up the error with it, as it would for a diff that read in order. That can be later than a query
  that canceled the diff at once, but it's the price of the same outcome, error or stop, on every
  run, and it's deliberate. (If both sides fail, which of their errors is reported can vary.) With
  `--stop 0`, every error is certain to be reported, so the query cancels the diff at once, without
  waiting for the collation to read up to it. (A command that writes more than one diff, for several
  tables, or for another mode such as `--schema` with `--data`, still returns only once any write of
  an earlier diff to its output has returned.)
- **Data diffs stay within the sources' connection limits.** Each table data diff holds one
  connection on each side until its reads finish. When both pools are bounded, table diffs that
  each hold one connection and wait for another can fill both pools and wait forever
  ([#1610](https://github.com/neilotoole/sq/issues/1610)). `ExecSourceDiff` uses the lower positive
  pool limit for paired reads, or half the limit when both sides share a pool. An unlimited
  embedded pool lets the other pool govern its own reads. Remote pools can have limits on a
  server or proxy. Verified one-sided reads can stream independently of the pair limit. A pair
  frees its slot when both reads finish, while its rendering can continue. Metadata work uses
  the configured concurrency, so a data query error can cancel a stalled lookup.
  `ExecTableDiff` also keeps the configured
  concurrency. With one connection for both sides, `ExecSourceDiff` checks the limit when it has
  tables to compare. `ExecTableDiff` probes for a table whose read fails as not found. If it needs
  the catalog to verify that error, the lookup gets first use of the shared pool, including any
  bad-connection retries. It
  publishes the one-sided data diff only after confirming the table is missing.
- **One `QueryContext` per query.** The two table queries run concurrently, and preparing a query
  mutates its `libsq.QueryContext`, so each query must get its own. Run `go test -race` on this
  package after changing the pipeline: CI runs the race detector on master merges and nightly,
  but not on pull requests. To run it in CI on a branch, dispatch the workflow
  (`gh workflow run main.yml --ref <branch>`).

## Known limitations

Follow-up work is tracked in [#1390](https://github.com/neilotoole/sq/issues/1390). In brief:

- Only integer keys are used for key-aware matching. Other key types fall back to positional.
- Key column names containing `"` or `\` fall back, until the SLQ parser unescapes quoted
  selectors ([#1487](https://github.com/neilotoole/sq/issues/1487)).
- On rqlite, integer key values beyond 2^53 lose precision (gorqlite decodes numbers as
  `float64`), so key matching can misreport rows for such keys. An exact decode is planned in
  gorqlite.
- Key column names must match exactly, so Oracle (which reports upper-case names) falls back
  when compared with another database.
- ClickHouse doesn't report a primary key, so its tables always fall back.
- Positional matching pairs rows in each table's stored order, so two tables that hold the same rows
  in a different order show as different, except two ClickHouse tables, two BigQuery tables, or a
  DuckDB view and another DuckDB view or table, whose columns sort alike, which are sorted first
  (see [Stable reads](#stable-reads)).
- The left start line in `@@` headers drifts after the first hunk once the two sides have
  different row counts. The diff body is correct, but `patch` applies such a diff without
  complaint and puts the later hunks' rows in the wrong place.
- A diff in a format that goes through the adapter may not apply as a patch to the table's output in
  that format:
  - With `--unified 0`, if a text hunk only adds or only removes lines, go-udiff leaves out the
    other side's count of `0` (`@@ -16 +16 @@`, not `@@ -16 +15,0 @@`), which `patch` rejects.
  - If a group of rows reaches `diff.max-hunk-size`, the next group starts right after it. Each is
    rendered as a document of its own, so a hunk can show the start or end of a document, such as a
    Markdown header, in the middle of the table.
  - A changed row that renders the same in both tables is printed as a whole document per side.
  - `sq diff` shows fractions of a second, but `sq` leaves them out of a table's output by default.
- Formats that go through the adapter (json, yaml, markdown) re-diff rendered text, so
  pretty-printed multi-line rows can still cascade.
- MySQL `BIGINT UNSIGNED` values of 2⁶³ or more are compared incorrectly.

## Tests

- `keymerge_internal_test.go`: eligibility, the streaming merge, key comparison and query
  building.
- `stableread_internal_test.go`: the order of a stable read, using synthetic table metadata:
  the compared columns, the sorting key prefix, the order of one side and of a pair, and the
  ordered query.
- `tabledata_internal_test.go`: hunk grouping, the stop trailer, the fallback note and collation
  edge cases, using synthetic record streams.
- `tabledata_test.go` and `listing_test.go`: runs of a single table's diff against local files,
  mostly SQLite, for query errors, stops, failed table listings, a failed or blocked hunk writer,
  and the read for no rows.
- `connlimit_test.go` and `connlimit_internal_test.go`: diffs of SQLite and CSV sources with a
  low `conn.max-open`, including empty sources and missing tables, and the limit that
  `dataConcurrency` computes.
- `internal_test.go` and `render_internal_test.go`: metadata rendered as YAML, hunk offsets, and
  the matching of table names between two listings.
- `hunkrows_internal_test.go`: the table rows in hunk headers.
- `benchmark_test.go`: a benchmark of a single table's diff.
- `diff_test.go`: end-to-end runs of `sq diff` against local files, mostly SQLite, plus the tests
  that need a database server. `TestDiff_Data_PKAlignAllDrivers`,
  `TestDiff_Data_StopCancelsQueryAllDrivers` and `TestDiff_Table_MissingOneSide_AllDrivers` run
  against every SQL driver's test database. The `TestDiff_Data_StableRead_ClickHouse*` tests run
  against the ClickHouse test database, and the `TestDiff_Data_StableRead_Postgres*` tests and
  `TestDiff_Table_CaseMismatchExactEngine` against the Postgres one.
