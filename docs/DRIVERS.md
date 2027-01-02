# `sq` driver development

This is the developer guide for implementing and maintaining `sq` drivers. The
[`drivers/`](../drivers/README.md) directory holds the concrete driver implementations:
one package per datasource type (Postgres, MySQL, CSV, JSON, etc.). In `sq`
parlance, a "driver" implements a datasource type. See the
[sq.io drivers section](https://sq.io/docs/drivers) for user-facing
documentation, and [ARCHITECTURE.md](./ARCHITECTURE.md) for a diagram of how
drivers fit into the overall `sq` architecture.

Some drivers carry their own README with maintainer notes (implementation
quirks, upstream-driver workarounds), e.g.
[`clickhouse/README.md`](../drivers/clickhouse/README.md).

## New driver implementations

There are two varieties of drivers: "SQL", and "non-SQL" (aka "Document") drivers.
These are defined by whether they implement just the
[`driver.Driver`](../libsq/driver/driver.go) interface, or also the
[`driver.SQLDriver`](../libsq/driver/driver.go) interface.

The SQL drivers divide again, by how the engine is reached:

- **Embedded**: the engine is a library, and the source is a local file. `sq`
  has two, [`sqlite3`](../drivers/sqlite3) and [`duckdb`](../drivers/duckdb).
  They implement `driver.SQLDriver` like any other SQL driver, but need no
  server, and so no docker image, to serve up their SQL interface.
- **Client/server**: the engine is a separate process reached over the network,
  with a docker image for tests. `sq` has seven: `postgres`, `mysql`, `sqlserver`,
  `clickhouse`, `oracle`, `rqlite` and `cassandra`.
- **Hosted**: the engine is a cloud service with no docker image. `sq` has two,
  [`databricks`](../drivers/databricks) and [`bigquery`](../drivers/bigquery).

> [!NOTE]
> [`rqlite`](../drivers/rqlite) sits on the line but lands on the server side.
> It executes SQLite SQL, so its dialect and type mapping mirror the `sqlite3`
> driver's, but it is reached over HTTP and does have a docker image.

For each client/server SQL driver, it is expected that there exists a
`sakiladb/DRIVER_NAME` docker image, where `DRIVER_NAME` matches the driver
type string (e.g., `sakiladb/postgres`, `sakiladb/mysql`,
`sakiladb/clickhouse`). An engine served by another engine's driver has its
own image, named for the engine: `sakiladb/mariadb` is served by the `mysql`
driver. See the
[sakiladb images](https://hub.docker.com/u/sakiladb). These images contain the
Sakila dataset, enabling uniform integration tests across SQL drivers. The
engines, versions and DSNs are declared in
[`.github/sakila-db.json`](../.github/sakila-db.json); see
[SAKILA.md](./SAKILA.md) and [CI.md](./CI.md).

A hosted engine, which has no docker image, gets a fixture that builds Sakila in the hosted
service instead: see [`dbxfixture`](../drivers/databricks/dbxfixture),
[`bqfixture`](../drivers/bigquery/bqfixture) and [Hosted engines](#hosted-engines) below.

**Getting started:** Examine an existing driver implementation as a reference.

For a client/server SQL driver, [`postgres`](../drivers/postgres) is the most conventional template,
and [`oracle`](../drivers/oracle) is the best place to see how a driver works around engine
quirks. For an embedded SQL driver, see
[`duckdb`](../drivers/duckdb), which also shows how `driver.AccessMode` is used to open a file
read-only versus read-write. For a hosted engine, see [`databricks`](../drivers/databricks),
or [`bigquery`](../drivers/bigquery) if its Go client has no `database/sql` driver.

If the new engine runs another engine's SQL, share code with that engine's driver rather than
copying it. `rqlite` runs SQLite SQL, and reuses the SQLite grammar in
[`drivers/sqlite3/sqlparser`](../drivers/sqlite3/sqlparser) for DDL parsing and rewriting.
Its statement builders, in `drivers/rqlite/builders.go`, are copies of the `sqlite3` driver's,
and copies drift: they're a source of bugs that the shared parser avoids.

If the engine's query language can't express most of the SQL that `sq` renders, see
[`cassandra`](../drivers/cassandra) and [Engines without SQL](#engines-without-sql).

> As mentioned above, a client/server SQL driver needs a `sakiladb/DRIVER_NAME`
> docker image: [open a `sq` issue](https://github.com/neilotoole/sq/issues)
> when you need that docker image. Embedded drivers do not.

For document drivers, see [`csv`](../drivers/csv) or [`json`](../drivers/json).

### Driver ship checklist

When you **add a new driver type** (a new value in `sq driver ls`), ship **code,
site docs, and the end-user agent skill** in the same PR. Treat missing
documentation as incomplete work. This is what keeps [sq.io](https://sq.io),
`npx skills add`, and coding agents aligned with the binary.

Most of these touchpoints aren't enforced by the compiler or by a failing test, which is how
past drivers shipped without some of them. Work through the list.

1. **Driver package**: `drivers/{driver}/` (see [Package structure](#package-structure)).
2. **Driver type**: constant in
   [`libsq/source/drivertype/drivertype.go`](../libsq/source/drivertype/drivertype.go),
   plus a matching `typeCases` entry in
   [`drivertype_test.go`](../libsq/source/drivertype/drivertype_test.go);
   `TestType_Coverage` fails until you add it.
3. **Provider registration, in two places**: `dr.AddProvider(...)` in
   [`cli/run.go`](../cli/run.go) registers the driver for the CLI, and
   `h.registry.AddProvider(...)` in [`testh/testh.go`](../testh/testh.go) registers it for the
   test harness. Without the second, no test can open the source.
4. **Locations**. `source.Source.Location` is a
   [`location.Loc`](../libsq/source/location/loc.go), which hides the location's secrets however
   it's printed, logged or encoded. Get its raw text from `src.Location.Reveal()`, and only to
   connect. Pass `src.Location` itself to logs and errors. Lint allows `Reveal` everywhere in
   `drivers/`, so a review has to check where the text goes.
   [Source locations](./LOCATIONS.md) says which method to use where, and how to add a grammar.
   Each driver has one, and a new driver needs one too. If your driver's library parses URLs with
   `net/url`, you don't have to write a parser. Then, in
   [`location.go`](../libsq/source/location/location.go):
   - Add the URL scheme to `dbSchemes`. It feeds `IsSQL` and `Scheme`. Add a scheme to
     `fileDBSchemes` only if its bare `scheme:path` form names a database file.
     Network drivers use `scheme://...`.
   - For a scheme that [xo/dburl](https://github.com/xo/dburl) knows, add a case to `ParseFields`'
     `switch fields.Scheme` that sets the driver type and database name.
   - For a scheme that dburl doesn't know (as with `rqlite` and `databricks`), dburl can't parse
     or format the location, so add a bypass in each place it's used: in `ParseFields`, in
     `short` (which `Loc.Short` uses), and in `parseSourceLoc` in
     [`cli/complete_location_suggestions.go`](../cli/complete_location_suggestions.go). `bigquery`
     has them too: dburl knows the scheme, but can't parse a project such as `example.com:my-proj`.
   - `sq` rejects a location that the driver's grammar can't read, before it calls the driver. A
     driver with no grammar gets that of a document, which rejects a URL that isn't HTTP. So with no
     grammar, `mydb://h/d` gives `invalid location: unsupported scheme`.
   - A parse error must not show any part of the location that could hold a password, and neither
     must the error it wraps ([#766](https://github.com/neilotoole/sq/issues/766) found rqlite's
     paths leaking them). `net/url` errors quote the whole URL, and their cause can quote part of a
     password as a port. Wrap `httpz.URLErrorReason(err)` instead of the `net/url` or dburl error.
     If the driver's library parses the location itself, call `url.Parse` first, so that you can
     give that reason. Don't show or wrap an error from the library's own parser: see
     [Secrets in errors](#secrets-in-errors).
   - Add each form of location that the driver accepts to
     [`corpus.txt`](../testh/loccorpus/corpus.txt). For a SQL driver, also add a
     `TestConnect_Golden` that records what the driver passes to its library, as in
     [`drivers/oracle`](../drivers/oracle/golden_internal_test.go). Then update the golden files
     with the command below, leaving out `./drivers/{driver}` for a document driver, and check that
     every masked form in the new entries hides the password:

     ```bash
     go test -run Golden ./drivers/{driver} ./libsq/source/location ./libsq/files ./cli \
       ./cli/output ./cli/diff -update
     ```
   - For a SQL driver, add a location with a password to `TestLocationSecrets` in
     [`cli/location_secrets_test.go`](../cli/location_secrets_test.go), which fails until you do.
     It checks that `sq ls -v`, `sq inspect`, `sq ping` and `sq sql` don't print or log the
     password. The last three always fail there. `TestLocationSecrets_Connected` checks the same
     commands after a successful connection, but only for SQLite and DuckDB. If your driver can
     run without a server, add it there. Otherwise, check the output and the debug log yourself.
5. **Shell completion**: implement `ConnParams` and `LocationShape`, which `driver.SQLDriver`
   declares; add a `TestDriverShape_{Driver}` to
   [`cli/complete_location_shapes_test.go`](../cli/complete_location_shapes_test.go)
   ([#741](https://github.com/neilotoole/sq/issues/741) was ClickHouse and Oracle missing it);
   set `NoLocalhost` on the shape's `SegAuthority` segment if the database never runs on
   `localhost`, as with `bigquery` and `databricks`, or completion suggests it;
   and add the scheme to `locSchemes` in
   [`cli/complete_location_test.go`](../cli/complete_location_test.go).
6. **Tests** (see [Test handles](#test-handles)):
   - A handle constant in [`testh/sakila/sakila.go`](../testh/sakila/sakila.go), added on day one
     to the lists the shared suites loop over: `AllHandles()` and `SQLAll()`, plus
     `SQLAllExternal()` for an external engine or `SQLEmbedded()` for an embedded one. rqlite
     went months without the shared suites because its handle was missing from the list they
     used ([#1589](https://github.com/neilotoole/sq/issues/1589)).
   - The source entry in [`testh/testdata/test.sq.yml`](../testh/testdata/test.sq.yml).
   - Integration tests, and a `TestColumnTypes` using `testh/typetest` (see
     [Column-type tests](#column-type-tests)).
7. **CI**:
   - For a client/server engine, add its entry to
     [`.github/sakila-db.json`](../.github/sakila-db.json). The key names the engine; an engine
     served by another engine's driver also sets `driver` (`mariadb` sets `"driver": "mysql"`).
     [`db-pr.yml`](../.github/workflows/db-pr.yml) selects engines from the changed
     `drivers/<engine>/` paths, so it needs no edit.
   - Add the engine to
     [`db-integration.yml`](../.github/workflows/db-integration.yml) in four places: the
     `workflow_dispatch` input, the `INPUT_<ENGINE>` env, the `--arg` to jq, and the jq object
     literal.
   - Add it to the engine lists in [`sakila-start-local.sh`](../sakila-start-local.sh) and
     [`sakila-stop-local.sh`](../sakila-stop-local.sh): the container-name `case`, and the
     default `engines=(...)`.
   - A hosted engine gets its own fixture and workflow instead. See
     [Hosted engines](#hosted-engines).
8. **Call sites outside the driver** that switch on the driver type and fall through silently:
   - If the driver supports `driver.*` source options, add it to the matching group in
     [`configSourceSchema`](../cli/cmd_jsonschema_config.go) or create a group for its options.
     Run `make jsonschema` and `make jsonschema-test` to regenerate the schema and check it
     against the registered options.
   - `foldsTableNameCase` in [`cli/diff/exec_table.go`](../cli/diff/exec_table.go): include the
     engine if it resolves a table name ignoring case, even a quoted one, as SQLite, rqlite,
     DuckDB and Databricks do. The switch is marked `//nolint:exhaustive`, so nothing flags a
     missing case.
9. **sq.io docs**: new page
   `site/content/en/docs/drivers/{driver}.md` (follow an existing driver page;
   link from [`site/content/en/docs/drivers/_index.md`](../site/content/en/docs/drivers/_index.md)).
   For a SQL driver, also add it to that page's comparison tables: supported versions, and schema
   and catalog. Cross-driver comparisons belong on that page, not on the individual driver pages.
   State the server versions the driver supports and the ones CI tests: Oracle 21c broke because
   only 23ai was tested.
10. **Places that list every driver**:
    - the `sq driver ls` output in [`README.md`](../README.md);
    - [`site/layouts/index.html`](../site/layouts/index.html);
    - the generated command help under `site/content/en/docs/cmd/`, including
      `driver-ls.output.txt`: run `make install`, then `bun run gen:cmd-help` in `site/` (see
      [AGENTS.md](../AGENTS.md#generated-site-docs)). The script runs the `sq` on your `PATH`,
      so an older build there reverts other commands' help;
    - [`site/content/en/docs/_index.md`](../site/content/en/docs/_index.md);
    - the list of bundled drivers in `sq add`'s help text, in [`cli/cmd_add.go`](../cli/cmd_add.go);
    - the `coreDrivers` slice, and `sqlDrivers` or `docDrivers`, in
      [`libsq/driver/driver_test.go`](../libsq/driver/driver_test.go).

    rqlite shipped without the first three (fixed in d5cdb9d5 and 8056ace3), and rqlite, DuckDB and
    Databricks were missing from the last two
    ([#1865](https://github.com/neilotoole/sq/pull/1865)).
11. **Counts**: `AGENTS.md`, this file and [ARCHITECTURE.md](./ARCHITECTURE.md) count the SQL
    drivers and engines in places. Search them for the old count when you add one.
12. **End-user agent skill**: required for every new driver:
    - Add `plugins/sq/skills/sq/references/{driver}.md` (short CLI-focused summary;
      **canonical detail stays on sq.io**). Copy
      [`references/postgres.md`](../plugins/sq/skills/sq/references/postgres.md)
      (SQL) or [`references/csv.md`](../plugins/sq/skills/sq/references/csv.md)
      (document).
    - Update the frontmatter `description`, the driver table and the `sq driver ls` examples in
      [`plugins/sq/skills/sq/SKILL.md`](../plugins/sq/skills/sq/SKILL.md).
    - Bump `version` in `plugins/sq/.claude-plugin/plugin.json` and
      `.claude-plugin/marketplace.json`, so Claude Code plugin users get the update.
    - Run `make fmt` to format the markdown (or `make fmt-check` to verify);
      `plugins/**` is formatted by the repo-root [`dprint.json`](../dprint.json).
13. **Suggested CHANGELOG entry.** In the
    [PR description](./PULL_REQUESTS.md#pr-description), name the new driver and
    describe what users can do with it. Mention any preview status or important limitations.
    Leave `CHANGELOG.md` to the release maintainer.

Optional: `drivers/{driver}/README.md` for maintainers (connection strings,
local Docker, envars for tests).

### All drivers

#### Driver type registration

Each driver defines a `Type` constant that corresponds to a value in
[`libsq/source/drivertype/drivertype.go`](../libsq/source/drivertype/drivertype.go).
For example:

```go
// In libsq/source/drivertype/drivertype.go
const ClickHouse = Type("clickhouse")

// In drivers/clickhouse/clickhouse.go
const Type = drivertype.ClickHouse
```

The driver type string (e.g., `"clickhouse"`) is used in:

- Connection URL schemes: `clickhouse://host:port/database`
- Source handles: `@my_clickhouse_db` (the handle itself is user-defined, but
  the driver type determines how the source is processed)
- The `sakiladb` docker image name: `sakiladb/clickhouse`

#### Package structure

Every SQL driver package has these files:

- **`{driver}.go`**: Main driver implementation (`Provider`, `Driver`,
  connection handling).
- **`metadata.go`**: Schema introspection, and usually type mapping. Oracle's type mapping is in
  `render.go`.
- **`render.go`**: SQL statement generation.
- **`errors.go`**: Driver-specific error handling and wrapping.
- **`internal_test.go`**: Exports unexported functions for external test
  packages (see [Test file organization](#test-file-organization)).
- **`coltype_test.go`** and **`testdata/coltypes.ddl`**: the
  [column-type tests](#column-type-tests) and their generated DDL.

There are two exceptions. Cassandra has no `render.go`, `internal_test.go` or `coltypes.ddl`, and
its type mapping is in `decode.go`. BigQuery has `export_test.go` in place of `internal_test.go`,
and its type mapping is in `values.go` and `ddl.go`.

Most also have:

- **`grip.go`**: Database handle wrapper (`Grip` implementation), including the name that a query
  uses for a table: see [Table names in queries](#table-names-in-queries). DuckDB keeps its grip in
  `duckdb.go`.
- **`{driver}_test.go`**: Integration tests using the external test package.

Other files appear where a driver needs them: the write path (`write.go`, `ddl.go`, `insert.go`),
its own batch inserter (`batch.go`, ClickHouse and DuckDB; `load.go`, BigQuery), statement
classification for `sq sql` (`exec.go`, Databricks, Cassandra and BigQuery), and table layout
metadata (`layout.go`, ClickHouse). A driver can also wrap its Go client's `database/sql` driver to
fix what the client reports: rqlite's `sqldriver.go` supplies column type names the client doesn't,
and converts its date and boolean values. Google's BigQuery client has no `database/sql` driver, so
`connector.go`, `conn.go` and `rows.go` implement one.

#### Test file organization

Driver tests mostly use Go's external test package pattern (`package driver_test`), because
[`testh`](../testh) imports every driver package: a test in the driver's own package can't import
`testh` without an import cycle. To test unexported functions from the external package, create
an `internal_test.go` file in the main package that exports them as variables:

```go
// internal_test.go
package clickhouse

// Exported variables for testing unexported functions from external test
// packages. The naming convention is to capitalize the first letter of the
// unexported function name (e.g., buildCreateTableStmt becomes
// BuildCreateTableStmt).

var (
    TableTypeFromEngine  = tableTypeFromEngine
    BuildCreateTableStmt = buildCreateTableStmt
)
```

Then import and use these in your `*_test.go` files:

```go
// metadata_test.go
package clickhouse_test

import (
    "testing"

    "github.com/stretchr/testify/require"

    "github.com/neilotoole/sq/drivers/clickhouse"
    "github.com/neilotoole/sq/libsq/core/sqlz"
)

func TestTableTypeFromEngine(t *testing.T) {
    got := clickhouse.TableTypeFromEngine("MergeTree")
    require.Equal(t, sqlz.TableTypeTable, got)
}
```

Oracle, SQL Server and BigQuery put these exports in `export_test.go` instead. A test that doesn't
need `testh`, only [`testh/tu`](../testh/tu) or nothing, can live in the driver's own package, in a
`*_internal_test.go` file.

#### Test handles

Test handles for sakila sources are defined in
[`testh/sakila/sakila.go`](../testh/sakila/sakila.go). Add your driver's handle
there:

```go
const (
    CH = "@sakila_ch"
)
```

Add the handle to `AllHandles()` and `SQLAll()` from the start, plus `SQLAllExternal()` or
`SQLEmbedded()`: the shared suites in `libsq`, `libsq/driver` and `cli` loop over those lists,
and a handle that's missing from them is silently untested.

A handle names an engine, not a driver. If your driver serves more than one engine, give each its
own handle, as the `mysql` driver's MySQL and MariaDB have `sakila.My` and `sakila.Maria`, and run
the driver's tests as a subtest per handle.

An integration test gets its database from `th.Source`. For an external database, `th.Source` skips
the test when running in short mode (`go test -short`), or when the handle's `SQ_TEST_SRC__*`
envar is unset. The embedded engines, SQLite and DuckDB, always run. Use
`th.SourceConfigured` to check first, for example to build the list of handles a test runs against:

```go
func TestSmoke(t *testing.T) {
    th := testh.New(t)
    src := th.Source(sakila.CH) // Skips under -short, or if SQ_TEST_SRC__SAKILA_CH is unset.
    // ... test code
}
```

Mark other long-running tests with [`tu.SkipShort(t, true)`](../testh/tu/skip.go).

#### Running one engine's tests locally

Set the engine's `SQ_TEST_SRC__*` envar (the envars and local containers are in
[SAKILA.md](./SAKILA.md)), and leave the others unset, so that their tests skip. The shared suites
name their subtests by handle, so a `-run` pattern can also narrow a run to one engine:

```shell
export SQ_TEST_SRC__SAKILA_OR='oracle://sakila:p_ssW0rd@localhost:1521/SAKILA'
go test ./drivers/oracle/...
go test ./libsq/driver/... -run '/@sakila_or'
```

#### Shared test suites

Much of a driver's coverage comes from suites shared by every driver, which run against each
handle in `sakila.SQLAll()`:

- **Query tests** in `libsq/query_*_test.go`. Each `queryTestCase` has a `wantSQL` and, per
  driver, an `override` with the SQL that driver renders. `onlyFor` limits a case to some drivers,
  `skipExec` checks the rendered SQL without running it, and `minDBVersion` skips a driver below
  a server version. `inheritedDriverType` lets an engine that runs another's SQL inherit that
  driver's expected SQL and results: rqlite inherits SQLite's.
- **Driver tests** in [`libsq/driver`](../libsq/driver), and **CLI tests** in [`cli`](../cli).
  Where a driver behaves differently by design, these use per-handle config, such as the
  `driverCfgs` map in `cli/cmd_sql_test.go`, or an inline check of the handle.
- **A skip for a known bug** uses [`tu.SkipIssue`](../testh/tu/skip.go), which names the issue in
  the skip message. Don't skip a test without one.

### SQL drivers

#### Audit the Go client first

Before designing the driver, probe the Go client's `database/sql` surface against a live server.
Most driver bugs so far came from what the client reports or how it binds values, not from the
engine:

- what `ColumnTypeDatabaseTypeName`, `ScanType`, `Nullable` and `DecimalSize` report;
- whether `BeginTx` gives real transactions, a silent no-op, or an error (see
  [Transactions and writes](#transactions-and-writes));
- how parameters of type `[]byte` and `time.Time` are bound;
- how numbers are decoded;
- what error types the client returns.

rqlite ([#775](https://github.com/neilotoole/sq/issues/775),
[#805](https://github.com/neilotoole/sq/issues/805),
[#842](https://github.com/neilotoole/sq/issues/842)), Oracle and Databricks each found gaps here.

#### Type mapping

SQL drivers must map between the database's native types and `sq`'s `kind.Kind`
type system. Key considerations:

- **Wrapper types**: Some databases use wrapper types like `Nullable(T)` or
  `LowCardinality(T)` (ClickHouse). Your type mapping function must unwrap
  these to determine the underlying kind.
- **Parameterized types**: Types like `Decimal(18,4)`, `FixedString(255)`, or
  `VARCHAR(100)` must be matched by their base name. ClickHouse parses its native
  type expression to find that name and report any supported parameters.
- **Unrecognized types**: return `kind.Unknown` and log a warning naming the
  type and column. Nine of the eleven SQL drivers return `kind.Unknown` (DuckDB
  without the warning). ClickHouse falls back to `kind.Text`, because its
  unrecognized types are usually composites it serializes as text anyway.
  Cassandra does so for a user-defined type, which it serializes as JSON.
  Prefer `kind.Unknown`: it tells the rest of `sq` that the kind was not
  resolved, whereas `kind.Text` asserts something that may be wrong.

#### Column-type tests

Every SQL driver has a `TestColumnTypes`, in `coltype_test.go`, that checks what
`sq` reports for every column type the database supports: the inspect fields,
the query result kind, and the values read back. It's built on the shared
harness in [`testh/typetest`](../testh/typetest), other than Cassandra's: CQL has no `NOT NULL` or
`DEFAULT`. A new SQL driver needs one
(see the [driver ship checklist](#driver-ship-checklist)). See
[`testh/typetest/README.md`](../testh/typetest/README.md) for what the tests
prove and how to write them.

Every type the engine can return needs a scan path, or a clean error: a type the driver can't
scan fails every query that touches it. ClickHouse found several this way
([#1388](https://github.com/neilotoole/sq/issues/1388),
[#1640](https://github.com/neilotoole/sq/issues/1640),
[#1684](https://github.com/neilotoole/sq/issues/1684)).

#### Dialect configuration

SQL drivers must return a fully initialized `dialect.Dialect` from the
`Dialect()` method: its zero value isn't usable. The fields:

- **Enquote**: How to quote identifiers. Most drivers use
  `stringz.DoubleQuote`; MySQL uses `stringz.BacktickQuote`. ClickHouse also
  backtick-quotes, but reads backslash escapes inside a quoted identifier, so
  its `enquoteClickHouse` doubles backslashes as well as backticks. Oracle
  double-quotes and uppercases, because it folds unquoted identifiers to
  uppercase but stores quoted ones as written. BigQuery has no escape for a character that it
  doesn't allow in a name, so its `enquote` encodes such a character, and the driver decodes the
  names of the result columns.
- **Placeholders**: `?` positional (SQLite, rqlite, MySQL, ClickHouse, Databricks, Cassandra,
  BigQuery), `$1` numbered (DuckDB, Postgres), `@p1` (SQL Server), or `:1` (Oracle).
- **ExecModeFor**: Decides whether `sq sql` runs a statement as a query or as an exec. It must be
  set: `sq sql` calls it with no nil check. Most drivers use `dialect.DefaultExecModeFor`, which
  classifies a statement such as `WITH ... DELETE` by what follows the `WITH` clause. Databricks has
  its own (`execModeFor` in `drivers/databricks/exec.go`), which sends statements that return rows
  on Databricks, such as `SHOW`, `DESCRIBE`, `OPTIMIZE` and `VACUUM`, to query mode, classifies a
  statement after a `WITH` clause by its outer verb, and `EXECUTE IMMEDIATE` by its literal
  statement. MySQL's sends statements such as `CHECK TABLE` to query mode, because they report
  problems as rows. Cassandra's sends a conditional write, such as `INSERT ... IF NOT EXISTS`, to
  query mode, because it returns a row. BigQuery's sends several statements to query mode, because
  the last one may return rows.
- **RowKeywords**: `sq sql --insert` refuses input before running it if every statement is one such
  as `DELETE`, `CREATE` or `WITH ... DELETE`, and none has one of these keywords outside
  parentheses. Leave it empty for the default, `RETURNING`. SQL Server uses `OUTPUT`, and also
  `SELECT`, `EXEC` and `EXECUTE`, because T-SQL doesn't require a semicolon before the next
  statement.
- **ClassifyFunc** tells the planner which proprietary functions aggregate rows or read a window.
  The driver gets the lower-case name without the leading underscore and the argument count.
  For example, SQLite's `_max(x)` aggregates rows and `_max(x, y)` compares values in one row.
  Fall back to `dialect.DefaultFuncClass` for standard window functions, portable names and
  unlisted calls. Unlisted calls are scalar. Classification affects where the planner places
  the call. It doesn't add an `OVER` clause or change the SQL function name.
- **Ops**: The rendering of SLQ operators. Every driver uses `dialect.DefaultOps()`.
- **Joins**: The join types the engine supports. Every driver uses `jointype.All()` except MySQL,
  which has no full outer join.
- **Catalog**: Whether the database has catalogs as well as schemas. Postgres, SQL Server, DuckDB,
  Databricks and BigQuery (whose catalogs are projects) set it. See
  [Table names in queries](#table-names-in-queries).
- **MaxBatchValues**: The most placeholders in one batch insert statement, counted as rows ×
  columns: `DefaultNewBatchInsert` divides it by the column count to get the rows per batch.
  ClickHouse's own batch inserter reads it as rows per batch instead. DuckDB's uses the Appender
  API, and `MaxBatchValues` applies only when it falls back to `INSERT`. BigQuery's ignores it, and
  writes all the rows in one load job.
- **IntBool**: Whether the database uses integers (0/1) for boolean values.
  Set by MySQL (`TINYINT(1)`) and Oracle (`NUMBER(1,0)`).
- **SingleWriter**: Set when the engine permits only one write transaction at a
  time. SQLite sets it; nothing else does. Without it, concurrent table copies (such as those
  populating a cross-source join DB) contend on the file lock and fail with "database is
  locked" ([#975](https://github.com/neilotoole/sq/issues/975)).
- **IsRowsAffectedUnsupported** and **CountSubmittedRows**: see [Rows affected](#rows-affected).
- **StoresUTC**: Set when the driver converts a time to UTC for a datetime column that has no time
  zone, and reads it back as UTC. Postgres and DuckDB set it. `DBWriter` then writes each date as
  midnight UTC, because some sources return a date as midnight in another time zone, and converting
  that to UTC could change the day. Don't set it if the driver can convert times to another zone, as
  MySQL does with the `loc` param.
- **TxSupport**: see [Transactions and writes](#transactions-and-writes).
- **StableRead**: Set when a plain read of a table can return its rows in a
  different order each time, as with parallel or shared scans. `sq diff --data`
  pairs the rows of keyless tables by position, so it needs a repeatable order.
  PostgreSQL sets `TxStmts`, which turn off `synchronize_seqscans` and parallel
  scans for the read's transaction (this covers a sequential scan of a table, but not every
  view), and ClickHouse, which reads a table's parts in parallel, sets `OrderByColumns`,
  `Unsortable`, `SortType` and `StoredOrder`. BigQuery sets the first three. See
  [#1598](https://github.com/neilotoole/sq/issues/1598) and the
  [`sq diff` internals](../cli/diff/README.md#stable-reads).

See the
[dialect comparison table](./ARCHITECTURE.md#dialect-comparison-table) in
ARCHITECTURE.md for all eleven drivers side by side.

#### Transactions and writes

`DBWriter` ([`libsq/dbwriter.go`](../libsq/dbwriter.go)) does `sq`'s own writes: `--insert` and
cross-source copies. How it writes depends on `Dialect.TxSupport`:

| `TxSupport`     | Meaning                                     | Drivers                                             |
| --------------- | ------------------------------------------- | --------------------------------------------------- |
| `TxFull` (zero) | Real `database/sql` transactions            | Postgres, MySQL, SQL Server, Oracle, SQLite, DuckDB |
| `TxNoOp`        | The client fakes them: writes aren't atomic | ClickHouse, rqlite                                  |
| `TxNone`        | `BeginTx` fails                             | Databricks, Cassandra, BigQuery                     |

With `TxFull`, `DBWriter` writes in a transaction, and rolls it back on failure. Otherwise it
writes through one pinned connection, never claims a rollback, and a failure returns a
`libsq.PartialWriteError` that says what was written:
`insert into <tbl>: N rows written[; M rows in an unconfirmed batch][; the table may have been
created by this command]: <cause>`. A client whose `BeginTx` is a
silent no-op, as clickhouse-go's and gorqlite's are, must set `TxNoOp`, or a failed write would
be reported as rolled back when it wasn't.

A `TxFull` driver that needs to configure the connection before the transaction begins can
implement `driver.InsertConnPreparer`, as SQLite does for an insert into the file that the query
reads.

Without real transactions, what a failed batch wrote depends on the error. A driver can implement
`driver.ExecErrClassifierProvider`, whose `ExecErrClassifier` sorts an error into
`ExecErrRejected` (the server ran the statement and wrote nothing), `ExecErrUnconfirmed` (the
outcome is unknown) or `ExecErrLocal` (it failed before it was sent). Answer `ExecErrRejected`
only when nothing can have been written, and `ExecErrUnconfirmed` when unsure: Databricks answers
rejected only for a Delta table. Without a classifier, `DefaultExecErrClassifier` counts every
failure after submission as unconfirmed. The create-table hook also uses the classifier, to say
whether a failed `CREATE TABLE` may still have created the table (`driver.ExecErrClassifierFor`).
A driver with its own batch inserter reports an unconfirmed batch through
`BatchInsert.WithUnconfirmed`, as ClickHouse and BigQuery do.

A driver with its own batch inserter must also report a panic. If the inserter's goroutine closes
`ErrCh` without an error, the writer takes it that every record was inserted, and commits. So run
the goroutine's work with `driver.RunBatchInsert`, which sends the panic on `ErrCh` as an
`errz.PanicError` before it closes the channel. It sends a panic while inserting before it cleans
up, because the cleanup may never return. It sends a panic in the cleanup too, unless it has already
sent one. It can't recover a panic in another goroutine that the inserter starts, nor count the rows
of the batch that panicked. For those, call `errz.Guard` yourself: Cassandra guards the goroutine of
each row, and ClickHouse guards the batch's `Send`, so that its rows count as unconfirmed. Recover
inside the func passed to `sql.Conn.Raw`, not outside it: after a panic, `Raw` waits for the
transaction to end, as DuckDB's `rawConn` explains.

Some database drivers, such as pgx, do their own scanning. If one panics in `Row.Scan` or
`Rows.Scan`, `database/sql` never releases its lock on the rows, and closing them blocks forever.
`Row.Scan` closes them itself. So in anything that a write calls, such as `TableExists`, read a
single row with `sqlz.ScanRow`, and a single column with `sqlz.RowsScanColumn`.

After a panic, `DBWriter` waits a limited time for each step that ends the write: the inserter
stops, the transaction rolls back, and the connection closes. If a step takes longer, the write
returns an error, and that step and the later ones carry on in the background. The connection stays
open until they finish. If the inserter was still writing, any row that it might yet write counts as
unconfirmed.

A server that caps the combined size of a statement's parameters, whatever their count, needs
`driver.BatchByteLimiter`: `MaxBatchParamBytes` gives the budget and `ParamSize` each value's
size, and `DefaultNewBatchInsert` splits batches to stay under it. A single row over the budget
fails before it's sent. `MaxBatchValues` alone counts values, not bytes.

#### After Ctrl-C

Ctrl-C cancels the command's context, and `sq` exits 2 seconds later if the command hasn't
finished. That can be too short to cancel a statement on the server, or to find out whether a write
was saved. [`shutdown.Grace`](../libsq/core/shutdown/shutdown.go) lets a driver ask for up to 10
seconds in all. The BigQuery, Postgres, MySQL and rqlite drivers are examples.

- **Get it from `Provider.Shutdown`,** a field that's set where the driver is registered, in
  `cli/run.go`. It can be nil.
- **Call `Hold` before the statement starts,** with a message such as `Waiting for BigQuery to confirm
  the write`, and release it when the outcome is known.
- **If the server can't be asked to stop a write, use `Extend`** instead of `Hold`. It returns a
  context for the request that lives on for a while after Ctrl-C, so that the driver gets the server's
  answer.
- **Use `Interrupted` for work whose context isn't canceled,** such as a slow rollback, to cut it
  short when the user interrupts `sq`.
- **Handle the commit of a transaction too.** `--insert` begins its transaction with a context that
  isn't canceled, and `Commit` has no context. So if the commit can take long, cancel it or limit the
  wait for it from `OnInterrupt` or `Interrupted`. The Postgres, MySQL and SQL Server drivers are
  examples.
- **Give the driver's own wait a lower limit,** such as 8 seconds, so that there's time to print the
  outcome.
- **If the outcome isn't known, return `driver.NewCanceledWriteError`.** `sq` then says that the write
  may have been saved, instead of only `canceled`. If a write can run as a query, such as `INSERT ...
  RETURNING`, implement `driver.QueryWriteDetector` too.
- **If the server says that it canceled the statement, return an error that wraps
  `context.Canceled`,** and not only the server's own error. Otherwise, `sq` reports a failure.

#### Rows affected

- **The sentinel**: `dialect.RowsAffectedUnsupported` (-1) means the count is unknown.
  `Truncate`, `CopyTable` and the `PrepareUpdateStmt` execer may return it. It's only for Go code: the
  CLI prints no count for it in text, and `null` in JSON.
- **`IsRowsAffectedUnsupported`**: set when the client's `RowsAffected` is unreliable, so that
  `sq sql` reports a 0 as unknown. ClickHouse and Cassandra set it.
- **`CountSubmittedRows`**: set when the client reports a missing count as 0, so that
  `DefaultNewBatchInsert` counts the rows of each successful batch instead of trusting the count.
  Only Databricks sets it.
- **Stale or zero counts**: rqlite reports SQLite's `changes()`, which is stale after a statement
  that isn't DML, so its driver reports 0 for a statement with no `INSERT`, `UPDATE`, `DELETE` or
  `REPLACE` ([#1592](https://github.com/neilotoole/sq/issues/1592),
  [#1661](https://github.com/neilotoole/sq/issues/1661)). Databricks reports 0 for DDL, CTAS and
  `TRUNCATE`.

#### Inserting values

- **NULLs**: `driver.DefaultInsertMungeFunc` replaces a nil value with the column type's zero
  value when the column is NOT NULL, and also when its nullability is unknown, since it reads
  only the nullable flag. A driver whose client never reports nullability needs its own munge
  func, as Databricks and BigQuery have, or NULLs become zeros.
- **Scan types**: `sq` allocates each scan destination from the column's `ScanType`
  (`record.Meta.NewScanRow`). If the client reports a non-null type, such as `string`, for a
  nullable column, scanning a NULL fails, so report nullable scan types where nullability is
  unknown.
- **Column name case**: when the source's column names differ in case from the destination's, as
  with Oracle's uppercase names, `driver.ResolveTableColumnsFold` matches them ignoring case.
  Postgres and ClickHouse use it in `TableColumnTypes`, and Databricks in its write path.

#### Metadata

The compiler can't tell when a `metadata.Source` field is left unset, and several have been:
ClickHouse once left `Catalog` unset ([#555](https://github.com/neilotoole/sq/issues/555)).
Fill the source identity, version, size, and table fields the engine supports. Leave `Size` nil
when the engine can't report it. Leave a table's `RowCount` nil too if the count is unknown, and never
set it to 0 or -1 instead. `inspect` loads `DBProperties` through `SQLDriver.DBProperties`
for verbose JSON and YAML, after opening the source grip.

Some `SQLDriver` methods have contracts that only their doc comments, in
[`libsq/driver/driver.go`](../libsq/driver/driver.go), and the shared tests enforce:

- `ListCatalogs` returns the current catalog first, then the rest sorted.
- `DBSemver` returns the version `sq` generates SQL for as a canonical, `v`-prefixed semver.
  Set `Source.DBDialect` when the dialect belongs to a different product, as with SQLite on
  rqlite. Its `Semver` matches `DBSemver`. `driver.OpeningPing` uses the method and caches the result.
- `DBProperties` reports settings under their database names. Use the declared types where
  available. Preserve out-of-range integers and non-finite floats as strings. Mask nonempty
  secret values with `stringz.Redacted`. Return an empty map when the engine has no properties.

For tables `sq` creates, honor `schema.Table.PKColName`, and handle `tablefq.T`'s empty `Catalog`
or `Schema` ([#652](https://github.com/neilotoole/sq/issues/652),
[#1029](https://github.com/neilotoole/sq/issues/1029)).

#### Secret placeholders

At `sq add`, `ValidateSource` may receive a location that still holds `${...}` secret
references, such as `${env:PGPASS}`, or `${keyring:...}` from `sq add --store keyring`. It can also be
one whole reference. Find references with `src.Location.Refs()` rather than looking for
`${`, since `$${` is an escape. Then either skip the checks that need the resolved text, as
ClickHouse and rqlite do, or validate the template with each reference replaced by a stand-in, as
Databricks and BigQuery do, deferring a whole-location reference to connect time. Otherwise
`sq add --store keyring` breaks ([#766](https://github.com/neilotoole/sq/issues/766)). `sq`
resolves references when it opens the source (`driver.ResolveSourceSecrets`), so a driver
needn't.

#### Secrets in errors

`sq` masks a source's secrets in errors and logs, so a driver returns the errors from connecting or
running a query as usual. [Errors and logs](./LOCATIONS.md#errors-and-logs) has the rules. But `sq`
can mask only the text that it knows is secret, so a driver has to do these itself:

- **Parse the location before connecting,** with the library's own parser. Then you can tell a
  parsing error from the errors that come later.
- **Never show the library's parsing error.** It can quote any piece of the location, such as the
  part of a password after an unescaped `@`. Return
  `driver.LocationError` instead, as below. Don't wrap the library's error. `sq` checks the location
  against the driver's [grammar](./LOCATIONS.md#rejected-locations) first, but the library can
  reject more than that, such as the value of a param.
- **Add the password that the library reads to `Provider.Scrubber`.** It can come from outside the
  location, such as from an envar or a password file. Leave it out if it's the same as the user, a
  host, the database or the driver's name, because an error has to be able to name those. Set the
  field where the driver is registered, in `cli/run.go` and `testh/testh.go`.

[`driver.LocationError`](../libsq/driver/location.go) finds the reason. MySQL's driver calls it like
this:

```go
func locationError(src *source.Source, err error) error {
	accepts := func(text string) bool {
		dsn, parseErr := dsnFromText(text, true)
		if parseErr == nil {
			_, parseErr = mysql.ParseDSN(dsn)
		}
		return parseErr == nil
	}
	return driver.LocationError(src, err, accepts,
		"interpolateParams cannot be used with unsafe charsets",
		"invalid DSN: did you forget to escape a param value?",
	)
}
```

- `accepts` says if the library can parse a location. `LocationError` calls it with one param left
  out at a time, so it must not connect, or change anything.
- The strings at the end are errors of the library that have fixed text, with nothing from the
  location in them.

The error starts with, for example, `source @h: invalid mysql location`. What follows is the first of these that
applies:

| If                                                                                  | Reason                                  |
| ----------------------------------------------------------------------------------- | --------------------------------------- |
| The library's error is one of those strings                                         | That string                             |
| `sq`'s parser rejects the location too                                              | Its reason: `invalid port at byte 15`   |
| The location is [ambiguous](./LOCATIONS.md#ambiguous-locations)                     | None                                    |
| The library accepts the location without one of its params, and the param has a `=` | The param's name: `invalid param {tls}` |
| Anything else, such as two bad params                                               | None                                    |

- The name of a param is as it's typed, and its value is never shown. If the library's error is
  about a file, the operating system's reason follows, as in
  `invalid param {wallet}: no such file or directory`.
- It's the first param without which the library accepts the location, so another one can be wrong.
  If the `wallet password` of an Oracle location is wrong, the error names `wallet`.
- If the library also reads an envar, check that first. A bad value of `MSSQL_USE_EPA` makes
  go-mssqldb reject every location, so SQL Server's driver gives an error that names the envar.

Postgres, SQL Server, MySQL, ClickHouse and Oracle do all of this. Postgres doesn't use
`LocationError`, because pgx says which param is wrong: see `configParseError` in
[`errors.go`](../drivers/postgres/errors.go). The others don't do all of it yet: rqlite and DuckDB,
for example, can quote the value of a param, with the secrets that `sq` knows masked. That's part of
the work on the location model in [#2101](https://github.com/neilotoole/sq/issues/2101).

#### Optional hooks

These are optional, and only some drivers need them:

- **`driver.ConnParamDetector`**: `sq add` asks the server for connection parameters
  ([#769](https://github.com/neilotoole/sq/issues/769)). rqlite implements it.
- **`errz.WithHuman`**: gives an error a one-line message that the CLI shows instead of the full
  error chain ([#772](https://github.com/neilotoole/sq/issues/772)). rqlite uses it.
- **[`driver.FeatureUnavailableError`](../libsq/driver/feature.go)**: when the driver knows why a
  feature is unavailable, return this error via `errz.Err`. Include the source handle, any known
  server version and the original error, if any. Use `errz.WithHuman` on the cause only for details
  safe to show to the user. Callers can test `errors.Is(err, errors.ErrUnsupported)` or inspect the
  reason with `errors.As`. Use `ReasonDriver` for an operation the `sq` driver lacks and `ReasonDBMS`
  for one the engine lacks. For `ReasonVersion`, `MinDBSemver` is inclusive and `MaxDBSemver` is
  exclusive. Leave either bound empty if it doesn't apply. Oracle uses `Renderer.QueryError` to
  check the server version and the position of an invalid identifier in rendered SLQ. The Oracle
  error code alone is ambiguous.
- **[`driver.Scripter`](../libsq/driver/script.go)**: lets `sq sql --script` run SQL scripts.
  Without it, `--script` is an error. Every SQL driver implements it, in its `script.go`.
  `sq sql` also uses it for its SQL argument. Several statements run as a script does. A single one
  runs with `libsq.ExecStmt`, which calls neither `Start` nor `TxOpen`. If the argument can't be
  split, or `Classify` returns an error, `sq` sends it to the database whole.

  `sq` runs a script as written. It sends the script's statements in order, on one connection,
  without changing them, and sends nothing of its own until the last one has completed. In
  particular, it never begins or commits a transaction: only the script does. Anything else must be
  an option that's off by default. If something goes wrong, such as a transaction that's left open,
  `sq` reports it and doesn't try to repair it. What isn't SQL, such as the `DELIMITER` command of
  MySQL's client or the `GO` lines of SQL Server's, isn't sent. `TestExecScript_SendsOnlyScript`
  checks what `libsq.ExecScript` sends. There are two exceptions. Cassandra's client library refuses
  `USE`, so the driver opens a new session in that keyspace. If BigQuery refuses a statement before
  running it, because of a rate limit or the source's default dataset, the driver sends it again.

  The one method of `driver.Scripter` returns a `driver.ScriptSupport`:
  - `Rules` say how to split a script into statements. For another dialect, add its rules and tests
    to `libsq/core/sqlsplit`, including a `sqlsplit.BlockTracker` if any statement has semicolons in
    its body, as SQLite's `CREATE TRIGGER` does. If the database, or its own library, can split a
    script, use it to test the rules, as `TestSplitter_MatchesDuckDB`,
    `TestSplitter_MatchesPostgres`, `TestSplitter_MatchesMySQL`, `TestSplitter_MatchesClickHouse`,
    `TestSplitter_MatchesRqlite`, `TestSplitter_MatchesCassandra`, `TestSplitter_MatchesSQLServer`,
    `TestSplitter_MatchesOracle`, `TestSplitter_MatchesDatabricks` and
    `TestSplitter_MatchesBigQuery` do.
  - `Classify` says whether a statement returns rows and whether it changes them. Start with
    `driver.DefaultStmtClass`, and handle only what differs.
  - `TxOpen` asks the database whether a transaction is open, so that a script that leaves one open
    is an error. It's called after the last statement. Databricks has no query for that, but turning
    auto-commit on fails while a transaction is open. BigQuery says of each statement whether it ran
    in a transaction. If the database has no transactions, or can't keep one open between
    statements, return false. In the second case, `Classify` returns an error for `BEGIN` and the
    like, as rqlite's does.
  - `CopyIn` is for rules with `CopyData`, for statements such as Postgres's `COPY t FROM STDIN`
    whose data is in the script. ClickHouse's `INSERT INTO t FORMAT CSV` doesn't need it: with
    `InsertData`, the data is part of the statement. `QueryArgs` is for a `database/sql` driver
    that needs options for the queries of a script. rqlite's chooses the server's endpoint. Leave them
    nil otherwise. For a single statement, `sq` calls `QueryArgs` only if `Classify` sets
    `StmtClass.QueryArgs`, for a query that doesn't work without the options.
    `StmtClass.QueryAlone` is for a statement whose rows aren't printed in a script, but are for a
    single statement, such as Databricks's `SET`. `StmtClass.Uncounted` is for a statement
    that can change rows without a count of them, such as a block in MariaDB. If it has no results, `sq`
    then doesn't give a false `0`. For a single statement, it prints `rows affected: unsupported`. A
    script's count is the sum of those that the database reports. It's unknown only if the sum is zero
    and there's such a statement, and the text summary then leaves it out.
  - `IsPartial` is for a dialect where a statement can have semicolons in its body that the rules
    split at, unless the script says otherwise. MySQL's returns true for the start of a
    `CREATE PROCEDURE` with a `BEGIN ... END` body, which needs `DELIMITER` in a script. `sq` then
    sends an SQL argument whole. Leave it nil otherwise.
  - `Affected` is for a database where one query can both change rows and return others. `ErrLine`
    finds the line of an error in a long statement. SQL Server uses both, because its statements are
    batches, and BigQuery because of its `BEGIN ... END` blocks. Leave them nil otherwise.
  - `Start` prepares the connection, without sending anything, and returns a function that's called
    when the script has ended. Oracle's turns off the client library's auto-commit, so that a
    `ROLLBACK` in the script works, and rolls back what the script left open. An Oracle server commits
    when the client logs off, so the driver's `conn` type also rolls back if the client library or
    `database/sql` closes the connection before that. `Check` finds a problem that the database didn't
    report as an error. Oracle's looks for PL/SQL that didn't compile. It's also called for a
    statement of plain `sq sql`, without a script. BigQuery has no connections, so its `Start` makes
    the script's statements run in a BigQuery session. Leave them nil otherwise.
- **`driver.Metadata`** fields: `DefaultPort` for location completion (also shown by `sq driver
  ls`), and `IsEmbeddedSQL` for SQLite and DuckDB.
- **`Renderer.OmitTableAliasAS`**: Oracle omits `AS` for table aliases in `FROM` and `JOIN`.
  Rendering aliases directly keeps quoted text and nested queries intact.
- **`Renderer.FunctionResultKinds`**, with the `hints` argument of `SQLDriver.RecordMeta`: pins
  the result kind of an SLQ function whose SQL type the engine reports loosely
  ([#844](https://github.com/neilotoole/sq/issues/844),
  [#848](https://github.com/neilotoole/sq/issues/848)). SQLite, rqlite, DuckDB and Oracle use
  them.
- **`Renderer.QuoteString`**: renders an SLQ string literal, an `--arg` value, an `--argjson` string
  or a LIKE pattern. The default doubles single quotes. ClickHouse, Databricks and BigQuery escape
  backslashes. MySQL and MariaDB join quoted pieces with a backslash supplied by `QUOTE()` to
  preserve the connection collation in both backslash modes. MySQL native functions with
  literal-only arguments, such as the path in `JSON_VALUE()`, reject the resulting expression when
  the value contains a backslash.
- **Name resolution** in the `Renderer`, for an engine that gives a name another meaning than the
  default SQL expects. `HavingAlias` (MySQL, MariaDB and BigQuery) names a result column in a
  `HAVING` by its alias. `ResultColsFirst` (BigQuery) is for an engine where a result column hides a
  column of the same name in a `GROUP BY` or `HAVING`. `HavingArgsPreferResult` (DuckDB) is for an
  engine where it does so only in the arguments of a function in a `HAVING`. `SelectAliasesFirst`
  (ClickHouse) is for an engine where an alias hides a column of the same name in the select list.
  `FromAliasPrefix` (BigQuery) gives each table an alias, for an engine where a table's name hides
  its column of the same name. `InputHasCol` (MySQL, MariaDB, BigQuery and DuckDB) asks the database
  whether a column exists, when the query doesn't show it.

#### SLQ rendering

A driver's renderer ([`libsq/ast/render`](../libsq/ast/render)) often needs overrides for:

- `LIKE` and its `ESCAPE` clause;
- function names;
- the result kinds of `sum` and `avg`, which `sq` harmonizes across engines (see the
  [query docs](https://sq.io/docs/query/#aggregate-functions));
- `schema()` and `catalog()`.

Add the driver's expected SQL to the query tests in `libsq/query_*_test.go` (see
[Shared test suites](#shared-test-suites)).

#### Table names in queries

`Grip.QualifyTable` returns the name that a query uses for a table, given the source's `catalog` and
`schema` overrides, which come from its configuration or `--src.schema`. Most drivers call
`driver.DefaultQualifyTable`:

- With a schema override, the name is `schema.table`, or `catalog.schema.table` if there's a catalog
  override too, and the dialect has catalogs.
- Otherwise it's just the table. Postgres, SQL Server, Databricks and BigQuery connect to the catalog
  override. They would read `catalog.table` as `schema.table`. See
  [#1840](https://github.com/neilotoole/sq/issues/1840). The database then finds the table as it
  normally would: Postgres in the schemas of the server's `search_path`, SQL Server in the user's
  default schema, and Databricks in the catalog's default schema. BigQuery has no default dataset in
  that case, so a query of a table needs the schema override too.

If only the catalog is set, Postgres ignores `search_path` in the location, including assignments in
`options`, even when the catalog is unchanged. A schema override comes first in the existing search
path.

DuckDB has its own rule. It stays connected to the source's database, so it needs the catalog in the
name. It can take `X` in `X.table` to be a catalog or a schema, so the name says which one `X` is: for a
catalog override alone, it's `catalog.main.table`.

A document driver, such as CSV, must return the name from the `Grip` of the database that the document
is ingested into. The document source's own overrides don't apply there, so don't call
`driver.DefaultQualifyTable` with it.

The name is only for queries. A driver's methods that change a table, such as `DropTable`, get a plain
name. If the table's schema has to be in the SQL, the driver adds it, as Postgres, SQL Server, DuckDB,
SQLite and rqlite do.

#### Engines without SQL

An engine whose query language can't express most of SLQ, such as Cassandra, needs no renderer. Its
driver implements [`driver.TableReadPlanner`](../libsq/driver/tableread.go) instead, and `sq`
executes what the engine can't on the scratch database. See
[ARCHITECTURE.md](./ARCHITECTURE.md#engines-that-cant-execute-sql) for how `sq` uses it.

- **`TableReadCols`** returns a table's columns. For each one, `Operand` converts a value in the
  query to the form that a record has, so that the scratch database compares like with like. Set
  `Unordered` if the engine orders the type differently from the values in records, and the query
  should fail rather than use the scratch database's order.
- **`PlanTableRead`** returns the statement for a read. List a filter in `Applied` only if the
  engine matches exactly the rows that SLQ would. If it can match more, such as with an index that
  ignores case, use the filter but leave it out of `Applied`. Leave the filter out of the statement
  if it can match fewer.
- **Values** go in `Args`, not in `Stmt`, which `sq` logs. `SQL` is for `--render-sql`.
- **Cost.** Return an error for a read that costs more than the user is likely to expect.
  Cassandra's driver returns a `driver.FeatureUnavailableError` with `ReasonDisabled`, whose `Option`
  names the option that allows the read.

The shared query tests run on such a driver too. Its SQL is that of the scratch database, so those
tests compare only the results.

#### Library logging

A Go client may log on its own. `sq` sets `slog.SetDefault`, which also captures the standard
library's `log` package. A client with its own logger, such as zerolog, must be routed through a
process-level target, not through the provider's logger: [`testh`](../testh) registers a new
provider for each test, and the client's logger is usually a package global. Databricks routes
databricks-sql-go's zerolog this way, in `drivers/databricks/logging.go`, and forwards only fixed
fields, never the client's message text.

#### Database-specific quirks

Document any database-specific behaviors that affect driver implementation, such as:

- **DDL requirements**: ClickHouse's MergeTree engine requires an `ORDER BY`
  clause, and nullable columns cannot be used in the sorting key.
- **Update syntax**: Some databases use non-standard UPDATE syntax (e.g.,
  ClickHouse uses `ALTER TABLE ... UPDATE`).
- **Schema vs catalog**: Terminology varies between databases. Document how
  your driver maps "catalog" and "schema" concepts.

#### Nullable column handling

When creating tables, be aware of how nullable columns interact with other
database features. For example, ClickHouse's MergeTree engine doesn't allow a nullable column in
`ORDER BY`, so its `buildCreateTableStmtName`, in `drivers/clickhouse/render.go`:

1. Takes the primary key column from `tblDef.PKColName`, if a column of that name exists.
2. Wraps each other column that isn't NOT NULL in `Nullable(T)`. The primary key column is never
   nullable.
3. Orders by the primary key column if there is one, else by the first NOT NULL column, else by
   `tuple()`.

#### Hosted engines

A hosted engine, such as Databricks or BigQuery, has no docker image, so its tests need a different
setup:

- **A fixture**: [`dbxfixture`](../drivers/databricks/dbxfixture) and
  [`bqfixture`](../drivers/bigquery/bqfixture) build Sakila in the service, in a throwaway catalog
  or dataset for each test run, and the test handle resolves its location at run time. Local runs
  can pin one instead. See SAKILA.md: [Databricks](./SAKILA.md#databricks),
  [BigQuery](./SAKILA.md#bigquery).
- **Its own workflow**: [`db-databricks.yml`](../.github/workflows/db-databricks.yml) and
  [`db-bigquery.yml`](../.github/workflows/db-bigquery.yml) run the shared suites weekly, as a
  release gate, and on PRs that change the driver. `db-pr.yml` leaves them out of its matrix
  selection. A hosted engine costs money to test, so limit the cost: Databricks' workflow has a
  monthly spending limit, and BigQuery's project has a daily quota. See CI.md:
  [Databricks](./CI.md#databricks), [BigQuery](./CI.md#bigquery).
- **Latency**: each statement takes 0.2 to 2 seconds, so test counts and batch sizes matter.
- **Failures**: test output can hold secrets, so the workflow prints only each failed test's name,
  time and redacted error text, with the fixture's `failures` command. Both fixtures use
  [`testh/cilog`](../testh/cilog).

### Non-SQL drivers

Non-SQL (document) drivers handle file-based data sources like CSV, JSON, and
Excel files. These drivers implement only `driver.Driver`, not `driver.SQLDriver`: they have no
`Dialect` and no Kind→DB-type mapping of their own, since the scratch database they ingest into
supplies those. [`csv`](../drivers/csv) is the simplest complete example.

Key considerations:

- **Provider**: a document `Provider` takes an `Ingester` and `Files` in addition to the logger,
  and one provider can serve several types (the CSV provider serves `csv` and `tsv`, so its
  `driveri` carries its type). Set `driver.Metadata.Monotable` for a format that holds a single
  table, as CSV does and an XLSX workbook doesn't.
- **Ingest pattern**: `Open` doesn't connect. It hands an ingest func to `Ingester.OpenIngest`,
  which manages the scratch database (SQLite) and the ingest cache, and returns a `Grip` on the
  scratch database. After the ingest, the scratch database is closed and reopened read-only, if
  its driver implements `driver.ReadOnlyReopener`, so that a query can't change the ingested data.
  An ingest func must not keep using the `Grip` that it's given after it returns.
  The document's own `Grip` returns the scratch `Grip`'s `QualifyTable` and `BackingSource`.
  See `Open` in [`csv.go`](../drivers/csv/csv.go) and
  [`csv/ingest.go`](../drivers/csv/ingest.go).
- **Type detection**: a `files.TypeDetectFunc` lets `sq add` infer the type from the file. It
  returns a type plus a confidence score, so that competing detectors can be ranked. A format
  with magic bytes (as XLSX has) can be far more decisive than CSV, which has to guess from
  structure. See [`csv/detect_type.go`](../drivers/csv/detect_type.go). Register the detectors
  with `Files.AddDriverDetectors` next to the provider, in both `FinishRunInit` and the test
  harness's `Helper.init` in [`testh.go`](../testh/testh.go). The CSV driver registers one
  detector for both delimiters so it can compare a larger sample when its initial scores tie
  at high confidence.
- **Column kind detection**: Implement heuristics to detect column types from data
  values. See [`csv/detect_field_kinds.go`](../drivers/csv/detect_field_kinds.go).
  A driver sets `Dialect.CanWidenIngest` only if it can change column kinds without
  rounding or reformatting earlier numbers. SQLite supports this, so it can start
  inserting after `ingest.sample-size` rows. Other scratch databases need the final
  column kinds before the first insert. Scan the remaining rows without retaining them,
  then replay the input. `files.Files.TwoPassReader` rewinds regular files and buffers
  streams with overflow to disk. It interrupts a blocked pipe or download if the context
  is canceled during detection. Header detection still uses the configured sample.
  Pass the sample's detectors and munge funcs to
  [`libsq.NewIngestWriter`](../libsq/ingest.go) and send the raw rows, including the
  sample, with `libsq.WriteIngestRecords`. If reading can block, pass the interrupt
  function from `files.IngestReaderCleanup` and defer the returned close function.
  This interrupts the read if the writer fails. A driver needs nothing more for
  Ctrl-C, which cancels the command's context: `files.Files` then closes stdin or
  cancels the download itself, including during type detection. Canceling only a
  context derived from the command's doesn't interrupt a blocked read outside the
  writer or `TwoPassReader`.
  The writer uses a [`kind.Widener`](../libsq/core/kind/widen.go) to check each value.
  When a row changes one or more column kinds, the writer flushes the preceding rows,
  alters the table and starts a new batch insert in the same transaction. On a database without
  transactions, it keeps the same connection throughout. The row that caused the change
  and subsequent rows use the new kinds and munge funcs. Integers outside the range
  from -2^53 to 2^53 rule out `Float`, since even a float that represents the integer
  exactly can lose digits when SQLite converts it to text.
  Pass `Dialect.IngestDecimal` to `kind.NewDetectorWithDecimal` so the detector can
  check the scratch database's decimal range separately from the float64 round-trip
  check. With the default SQLite scratch database, both `Decimal` and `Float` can
  store a REAL, so a value that loses digits rules out both. A number in exponent
  notation can only be a `Float` and avoids the integer conversion of a NUMERIC column.
  Fixed-scale databases use the integer and fractional limits of the actual column.
  For Oracle NUMBER, check the magnitude and significant digits independently.
  Bind Oracle NUMBER and BINARY_DOUBLE values as strings with an integer coefficient
  and exponent, such as `15E-1` for `1.5`. This avoids the session's decimal separator
  and keeps go-ora from encoding native floats as NUMBER, which has a smaller exponent range.
  Bind floats to exact decimal columns as decimal strings to avoid rounding when
  the database scales a binary float. Drivers such as ClickHouse require native
  integer and float arguments, and can reject integers in text and decimal columns.
  Use the detector's munge funcs to bind values to the detected column types.
  JSON keeps numbers that would lose digits as strings during decoding so the
  detector sees the original digits. Header detection still counts them as numbers.
  When a numeric column widens to text, SQLite uses `kind.FormatIngestFloat` for
  existing REAL values, just as JSON does for floats inserted directly as text.
  For CSV with `driver.csv.empty-as-null=false`, a UUID column stored as text keeps
  blanks as empty strings. A native UUID column in DuckDB uses NULL for blanks
  before and after the change. Drivers pass `Dialect.TextKinds` to
  `driver.DefaultInsertMungeFunc` for kinds stored as text.
  JSON and JSONL handle schema changes in [`json/ingest.go`](../drivers/json/ingest.go)
  because a row can also add columns. When the full schema is known before insertion
  (that is, `CanWidenIngest` is false), write a full record per object with
  `NewIngestWriter`, which uses the driver's batch inserter. DuckDB is slow without it, and
  ClickHouse's prepared inserts buffer rows until commit, which a nontransactional writer
  never calls.
  Do not reread the source to convert earlier rows. In an int column that widens to text,
  `"0001"` inserted before the change becomes `"1"`, while `"0002"` inserted after it keeps
  its leading zeros.
- **Header detection**: For tabular formats, detect whether the first row
  contains headers. Pass the sample rows to `driver.DetectHeaderRow` in
  [`libsq/driver/ingest.go`](../libsq/driver/ingest.go), the rule that CSV and XLSX share.
