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
| `--data`     | row values                            | `tabledata.go` |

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
whatever order the database returns them. This works when the tables differ only in place. A
single inserted or deleted row, though, puts every following row out of step, and the diff
reports all of them. For example, with ids `1,3,4,6` on the left and `1,2,3,4,5,6` on the right,
positional matching compares `3` with `2`, `4` with `3`, and so on to the end of the table.
Key-aware matching reports exactly two added rows.

This cascade was the original problem in
[#947](https://github.com/neilotoole/sq/issues/947): two copies of a MySQL table that differed by
5 rows produced a diff of over 31,000 lines. When the diff falls back to positional matching, it
says so with a note at the end of the output, so a cascade is never mistaken for real
differences.

### Prior art

Every database diff tool surveyed matches rows by key. Only generic text diffs compare by
position.

| Tool                                                                                                                                               | Matches rows by                                          | Without a key           |
| -------------------------------------------------------------------------------------------------------------------------------------------------- | -------------------------------------------------------- | ----------------------- |
| [SQLite `sqldiff`](https://sqlite.org/sqldiff.html)                                                                                                | rowid, or the declared primary key with `--primarykey`   | uses rowid              |
| [SQL Server `tablediff`](https://learn.microsoft.com/en-us/sql/tools/tablediff-utility)                                                            | primary key, identity or ROWGUID column                  | refuses                 |
| [Redgate SQL Data Compare](https://documentation.red-gate.com/sdc/troubleshooting/unexpected-behavior-technical-questions/what-s-a-comparison-key) | primary key, unique index or constraint, or a custom key | can't compare the table |
| [Datafold `data-diff`](https://docs.datafold.com/data-diff/how-datafold-diffs-data)                                                                | a key given with `-k`, which needn't be declared         | requires a key          |
| [Dolt](https://docs.dolthub.com/concepts/dolt/sql/primary-key)                                                                                     | primary key                                              | adds and deletes only   |
| daff                                                                                                                                               | key columns given with `--id`                            | heuristic               |

Dolt's handling of keyless tables is described in
[this post](https://www.dolthub.com/blog/2020-12-21-keyless-tables): with no row identity, every
change is an add or a delete. That is a better fallback than positional matching, and a candidate
for future work.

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
  connection on each side until it finishes, so table diffs that each hold one connection, and
  wait for another, can use up a source's `conn.max-open` and wait forever
  ([#1610](https://github.com/neilotoole/sq/issues/1610)). So `ExecSourceDiff` and `ExecTableDiff`
  pass `diffdoc.Execute` the concurrency from `dataConcurrency`, which caps it at the lowest
  `conn.max-open` above 0 of the SQL database sources, or half that when both sides are the same source. A
  new path that runs data differs must do the same, and a table data diff mustn't take a second
  connection on either side.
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
- The left start line in `@@` headers drifts after the first hunk once the two sides have
  different row counts. The diff body is correct, but `patch` applies such a diff without
  complaint and puts the later hunks' rows in the wrong place.
- Formats that go through the adapter (json, yaml, markdown) re-diff rendered text, so
  pretty-printed multi-line rows can still cascade.
- MySQL `BIGINT UNSIGNED` values of 2⁶³ or more are compared incorrectly.

## Tests

- `keymerge_internal_test.go`: eligibility, the streaming merge, key comparison and query
  building.
- `tabledata_internal_test.go`: hunk grouping, the stop trailer, the fallback note and collation
  edge cases, using synthetic record streams.
- `tabledata_test.go` and `listing_test.go`: runs of a single table's diff against SQLite
  files, for query errors, stops, failed table listings and a failed or blocked hunk writer.
- `connlimit_test.go` and `connlimit_internal_test.go`: diffs of SQLite and CSV sources with a
  low `conn.max-open`, which must finish or fail at once rather than hang, and the limit that
  `dataConcurrency` computes.
- `diff_test.go`: end-to-end runs of `sq diff` against SQLite files, plus
  `TestDiff_Data_PKAlignAllDrivers` and `TestDiff_Data_StopCancelsQueryAllDrivers`, which run
  against every SQL driver's test database.
