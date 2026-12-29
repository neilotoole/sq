# `testh/diffdb`

Package `diffdb` checks that a test leaves a database as it found it. It snapshots the database's
tables and their row counts before the test, takes a second snapshot afterwards, and fails the test
if they differ in ways the test is responsible for. It does for database tables what
[`goleak`](https://github.com/uber-go/goleak) does for goroutines.

It lives in the `sq` repo, but it's written so that it could become its own module: it doesn't
import `sq`'s drivers or metadata types. The caller supplies a function that lists the tables, and
`sq`'s test harness supplies one built on `sq`'s driver metadata.

## What it checks

`Checker.Verify` fails the test if:

- **A tracked table changed.** A tracked table is any table that `Config.Ignore` doesn't exclude.
  The set of tracked table names must be the same before and after, and each one must have the same
  row count. Cassandra doesn't report row counts, so only the names are compared there.
- **A table the test created still exists.** `Config.Created` lists the tables the test created,
  and each one must be gone by the time `Verify` runs. Names are compared case-insensitively,
  because some databases (Oracle, for one) store unquoted identifiers in upper case.

It doesn't check column definitions, indexes, view definitions, or data changes that leave a row
count unchanged. It sees only what the snapshot function reports.

## Shared databases

When tests run in parallel against one database, each test's snapshots also see the tables that
other tests are creating and dropping. Comparing every table would fail on that churn, so:

- `Config.Ignore` excludes tables by name. Give each test's scratch tables a recognizable name (for
  example, a random suffix) and ignore that pattern.
- `Config.Created` still checks the test's own scratch tables, by exact name, so ignoring the
  pattern doesn't hide this test's leaks.

This handles other tests' scratch tables, but not a concurrent test that changes a tracked table,
for example by inserting rows into a fixture table. That still fails the check. For a reliable
result, run the tests serially against a database nothing else is using.

## Using it in `sq` tests

`Helper.DiffDB` in [`testh`](../testh.go) sets up a `Checker` for an `sq` source:

- **Snapshot** reads the source's metadata (`SourceMetadata`), the same data `sq inspect` shows.
- **Ignore** excludes the harness's scratch-table names (`stringz.UniqTableName` and
  `stringz.UniqSuffix`), so the sakila tables and views are tracked.
- **Created** lists the tables created through `Helper.CreateTable` and `Helper.CopyTable`.

It's off by default. To run it on each shared container-backed source a test loads (`@sakila_pg`,
`@sakila_my` and so on), set `SQ_TEST_DIFFDB`, and run serially:

```shell
SQ_TEST_DIFFDB=true go test -p 1 -parallel 1 ./drivers/... ./libsq/...
```

The envar skips other sources, such as the per-test copies of the SQLite and DuckDB fixtures and
databases a test creates for itself. Those are discarded after the test, and tests often create
fixed-name tables in them without dropping them. A test can call `th.DiffDB(src)` itself to check
any SQL source.

Serially means nothing else either: tests from another `go test` process using the same containers
fail the check too.

Tables a test creates with its own SQL, rather than through the `Helper`, aren't in the `Created`
list. If such a table has a scratch name and leaks, `DiffDB` doesn't catch it. With
`SQ_TEST_SCRATCH_SWEEP=true`, the harness's stale scratch-table sweep drops a leaked
`stringz.UniqTableName` table once it's more than an hour old (see
[`docs/SAKILA.md`](../../docs/SAKILA.md#running-external-engines-locally)).

## Using it elsewhere

```go
func TestSomething(t *testing.T) {
	ctx := context.Background()
	db := openTestDB(t) // your *sql.DB

	checker, err := diffdb.New(ctx, diffdb.Config{
		Name:     "testdb",
		Snapshot: func(ctx context.Context) ([]diffdb.Table, error) { return listTables(ctx, db) },
		Ignore:   func(name string) bool { return strings.HasPrefix(name, "tmp_") },
	})
	require.NoError(t, err)
	t.Cleanup(func() { checker.Verify(ctx, t) })

	// ... the test ...
}
```

`listTables` is yours to write. For example, query `information_schema.tables` and run
`SELECT COUNT(*)` against each table.

Two details matter:

- **Order.** `Verify` must run after the test's own tables are dropped. `t.Cleanup` runs functions
  last-in, first-out, so register the `Verify` cleanup before the cleanups that drop tables.
- **Context.** Don't pass `t.Context()` to `Verify`: it's canceled before cleanup functions run.

`Verify` reports through `t.Errorf` and never calls `t.FailNow`, so a failure doesn't stop the
cleanups registered before it from running.
