# Sakila test data

[Sakila](https://dev.mysql.com/doc/sakila/en/) is a well-known sample database
(a DVD-rental store: `actor`, `film`, `customer`, `payment`, …) originally
published for MySQL. `sq` uses Sakila as its **canonical test dataset**: the
same logical schema and data, materialized once per datasource type, so a
single query can be exercised uniformly across every SQL engine and the document
formats (CSV, TSV, Excel).

## The `sakiladb` project

The external database engines are served by the pre-built Docker images from the
[`github.com/sakiladb`](https://github.com/sakiladb) organization:

- **Registries:** published to both
  [Docker Hub](https://hub.docker.com/u/sakiladb) (`sakiladb/*`) and the
  [GitHub Container Registry](https://github.com/orgs/sakiladb/packages)
  (`ghcr.io/sakiladb/*`) as identical, cosign-signed images. Prefer **GHCR from
  CI**: Docker Hub rate-limits pulls from shared CI-runner IPs, whereas GHCR does
  not.
- **One image per engine, named for it:** usually the `sq` driver type string (see
  [`DRIVERS.md`](./DRIVERS.md#driver-type-registration)), such as `sakiladb/postgres`; an
  engine served by another engine's driver is named for the engine (`sakiladb/mariadb`).
- **Preloaded and health-checked:** each image ships the Sakila dataset and a
  Docker `HEALTHCHECK`, so callers can wait for readiness.

`sq` does **not** vendor these servers; the images are the single source of a
ready-to-query Sakila instance for each engine.

## Two flavors: embedded vs external

Sakila reaches `sq`'s tests two ways:

- **Embedded fixtures**: checked into the repo under `drivers/*/testdata/`, so
  they need no container and run under `go test -short`:
  - SQLite: [`drivers/sqlite3/testdata/sakila.db`](../drivers/sqlite3/testdata)
  - DuckDB: [`drivers/duckdb/testdata/sakila.duckdb`](../drivers/duckdb/testdata)
  - Excel: [`drivers/xlsx/testdata/sakila.xlsx`](../drivers/xlsx/testdata)
  - CSV / TSV: [`drivers/csv/testdata/sakila-csv/`](../drivers/csv/testdata)
    (and `sakila-tsv/`, plus `*-noheader/` variants)
  - Parquet: [`drivers/parquet/testdata/sakila-parquet/`](../drivers/parquet/testdata)
- **External engines**: Postgres, MySQL, MariaDB, SQL Server, ClickHouse,
  Oracle, rqlite, and Cassandra, each requiring a running `sakiladb/*` container. Tests that touch
  these skip automatically under `-short`: the test harness (`th.Source`) skips them.

## Test handles (`testh/sakila`)

The [`testh/sakila`](../testh/sakila) package
([`sakila.go`](../testh/sakila/sakila.go)) is the Go-side source of truth for
test code. It defines:

- **Handle constants** are the `@sakila_*` source handles: `@sakila_sl3`, `@sakila_duck`,
  `@sakila_pg`, `@sakila_my`, `@sakila_maria`, `@sakila_ms`, `@sakila_ch`, `@sakila_or`,
  `@sakila_rq`, `@sakila_dbx`, `@sakila_cass`, `@sakila_bq`, plus the document handles
  `@sakila_xlsx`, `@sakila_csv_actor`, `@sakila_tsv_actor`, `@sakila_parquet_actor`, and their variants. The engine
  **version** is a property of the image the source points at, not of the handle
  ([#958](https://github.com/neilotoole/sq/issues/958)). MySQL and MariaDB are separate engines with
  separate handles, though both are served by the `mysql` driver: a test that should run on both
  runs a subtest for each of `sakila.My` and `sakila.Maria`, and `testh.Helper.Open` fails the test
  if either handle points at the other engine.
- **Handle sets** are helpers that select the right group for a test:
  `SQLEmbedded()` (SQLite, DuckDB), `SQLAllExternal()`, `SQLAll()` (one
  handle per SQL engine, the standard test matrix), `AllHandles()`, and
  `CrossSourceDests()` for cross-source (origin × dest) matrices. A test that
  can't run on an engine skips it, with a reason, rather than using a smaller
  set.
- **Dataset facts**: table names and row counts (`TblActor` / `TblActorCount`
  = 200, `TblFilmCount` = 1000, `TblPaymentCount` = 16049, …) plus column
  name/kind helpers, so assertions don't hard-code magic numbers.

## Source configuration

The test harness registers all Sakila sources from
[`testh/testdata/test.sq.yml`](../testh/testdata/test.sq.yml), which maps each
handle to a location:

- **Embedded** handles resolve to a fixture path under the repo (e.g.
  `sqlite3://.../drivers/sqlite3/testdata/sakila.db`).
- **External** handles resolve to an envar that carries the DSN: `SQ_TEST_SRC__SAKILA_PG`, `_MY`,
  `_MARIA`, `_MS`, `_CH`, `_OR`, `_RQ`, `_DBX`, `_CASS`, `_BQ`. When the envar is unset, that source
  is simply unavailable and its tests skip.

## The engine matrix

[`.github/sakila-db.json`](../.github/sakila-db.json) is the **single source of
truth** for the external engines: for each engine it records the host port, the DSN, the
`SQ_TEST_SRC__SAKILA_*` envar name, and the image `tags` (versions) to exercise, newest first.
CI and the local scripts both read it. To list the tags:

```shell
jq -r 'to_entries[] | "\(.key): \(.value.tags | join(", "))"' .github/sakila-db.json
```

| Engine     | Envar                       | Port |
| ---------- | --------------------------- | ---- |
| postgres   | `SQ_TEST_SRC__SAKILA_PG`    | 5432 |
| mysql      | `SQ_TEST_SRC__SAKILA_MY`    | 3306 |
| mariadb    | `SQ_TEST_SRC__SAKILA_MARIA` | 3307 |
| sqlserver  | `SQ_TEST_SRC__SAKILA_MS`    | 1433 |
| clickhouse | `SQ_TEST_SRC__SAKILA_CH`    | 9000 |
| oracle     | `SQ_TEST_SRC__SAKILA_OR`    | 1521 |
| rqlite     | `SQ_TEST_SRC__SAKILA_RQ`    | 4001 |
| cassandra  | `SQ_TEST_SRC__SAKILA_CASS`  | 9042 |

When you change the tags, update the supported-versions table on the sq.io
[drivers page](../site/content/en/docs/drivers/_index.md) to match. That table gives the database
version behind each tag (for example, `postgres:9` is 9.6 and `mysql:8` is 8.4), not the tag.

Databricks (`SQ_TEST_SRC__SAKILA_DBX`) and BigQuery (`SQ_TEST_SRC__SAKILA_BQ`) are not in the
manifest: they are hosted, not containers. See [Databricks](#databricks) and [BigQuery](#bigquery).

The `mariadb` image listens on 3306 like `mysql`'s, and is published on host port 3307
(`container_port` in the manifest), so both can run at once.

The ClickHouse tags are exact ClickHouse releases (`YY.M`), which don't change once published.
`sakiladb/clickhouse` also publishes `:YY` for each year's newest LTS release, which moves when
that year's next LTS ships, so the matrix lists releases rather than `:YY`.

The rqlite tag is an rqlite minor version, such as `10.11`. `sakiladb/rqlite` also publishes `:10`,
which moves with each new minor. rqlite changes behavior in minor versions, so the matrix doesn't use
`:10`.

The Cassandra image has the 16 tables, and no views: a Cassandra view reads a single table. Its
columns are in Cassandra's order, with the primary key first and then the rest by name.

Cassandra has materialized views off by default. `container_env` in the manifest sets
`JVM_EXTRA_OPTS` to turn them on, and CI and `sakila-start-local.sh` pass it to the container. On a
server that you start without it, `TestMaterializedView` skips. The value replaces the image's own, so
it repeats that too.

## Running external engines locally

[`sakila-start-local.sh`](../sakila-start-local.sh) starts every engine from the
matrix above (`docker run --pull always` on each `sakiladb/*` image at its first
tag) and waits for the `HEALTHCHECK` to report healthy. Progress goes to stderr,
and an `export SQ_TEST_SRC__SAKILA_*` line for each source goes to stdout, so you
can source its output to set those envars in the current shell, then run the
tests:

```bash
source <(./sakila-start-local.sh)   # start containers + export the DSN envars
make test                           # external-engine tests now run
./sakila-stop-local.sh              # tear the containers down
```

Both scripts take engine names (the keys of
[`sakila-db.json`](../.github/sakila-db.json)) to work on a subset, which helps on a machine
that can't run all eight at once:

```bash
source <(./sakila-start-local.sh postgres mysql)   # just these two
./sakila-stop-local.sh postgres mysql
```

Tests for an engine that isn't running skip themselves, since its envar is unset.
`make test-short` skips everything that needs a container, even with the envars set, so leave out
`-short` to test against the containers.

Tests drop the scratch tables they create, but a killed test run (Ctrl-C, an IDE stop button)
skips that cleanup, and the tables stay on a container you keep running. Set
`SQ_TEST_SCRATCH_SWEEP=true` to have the test harness drop leftover scratch tables. Containers you
start fresh for each run don't need it.

> [!WARNING]
> Enable the sweep only for disposable sakila containers. It runs on every configured `@sakila_*`
> source a test loads, at most once per run for each, and drops every base table in the current
> schema whose name has the harness's generated shape (`<base>__<8 chars>`) and that is more than
> an hour old, whoever created it. It can't tell a harness table from one you made with a name of
> that shape. The only other check is that the schema holds the sakila `actor`, `film_actor` and
> `payment` tables, which a copy of sakila with your own tables added also passes.

The sweep works on MySQL, SQL Server and ClickHouse. Postgres, rqlite and Cassandra don't record
when a table was created, and Oracle's case and session rules make it hard to be sure the dropped
table is the one selected, so those four are skipped.

## CI

In CI, the same matrix drives the reusable **DB integration** workflow
(nightly at the version bookends, weekly at every version, on driver PRs, on release tags,
or on demand). See
[`docs/CI.md`](./CI.md#db-integration) for how
[`db-integration.yml`](../.github/workflows/db-integration.yml),
[`db-scheduled.yml`](../.github/workflows/db-scheduled.yml),
[`db-pr.yml`](../.github/workflows/db-pr.yml), and `main.yml`'s `db-release` job consume
[`.github/sakila-db.json`](../.github/sakila-db.json).

## Databricks

Databricks is hosted only, so there is no `sakiladb/databricks` image. Instead,
[`drivers/databricks/dbxfixture`](../drivers/databricks/dbxfixture) builds a private copy of Sakila
in a Databricks workspace, through the Statement Execution and Unity Catalog REST APIs. It never
uses sq's own Databricks driver, so a driver bug cannot corrupt the fixture it is tested against.
[CI.md](./CI.md#databricks) covers the workflow.

- **Opt-in:** `SQ_TEST_SRC__SAKILA_DBX` holds sq's Databricks location,
  `databricks://token:<PAT>@<host>:443/sql/1.0/warehouses/<id>`. Unset or blank, the Databricks
  tests skip; set but malformed, they fail, without printing the token. The shared suites
  (`./libsq/...`, `./cli/...`) pick up `@sakila_dbx` from the same envar. Run with `-count=1`: a
  cached result never contacts the workspace.
- **Run catalogs:** without a `?catalog=` query, the first test process of a `go test`
  invocation builds catalog `sq_test_run_<host>_<runid>`, schema `sakila` (about 15 to 40
  seconds), and the invocation's other processes reuse it. A failed build stays marked as
  building, so the others fail fast. Later runs sweep run catalogs older than an age threshold.
  CI names its run catalog explicitly, `sq_test_run_gh<run_id>_<run_attempt>`.
- **Pinned catalogs, for local work:** add `?catalog=sq_test_dev_<name>` to build a copy once and
  reuse it. Pinned copies are never rebuilt or swept. If the Sakila SQL or the fixture's build
  logic changes, the copy's hash no longer matches and the tests fail, naming both hashes; reset
  it with `go run ./drivers/databricks/dbxfixture/cmd/dbxfixture drop <catalog>`. Tests that write
  (they call `th.DBXWritable`) skip with a pinned catalog, so run them without `?catalog=`.
- **Catalog override reads:** `TestLive_CatalogOverrideTableReads` requires a writable run
  catalog, so it skips when the location pins one. It also needs permission to create a scratch
  schema, and to create, read and drop views in `default` and the scratch schema. Creating a
  view needs the `CREATE TABLE` privilege Databricks requires for views, plus `USE CATALOG` on
  the catalog and `USE SCHEMA` on each schema.
- **Table quota:** a dropped copy's tables count against the workspace's table quota until
  Databricks purges them (after 7 days by default). Free Edition allows 500 tables, about 21
  copies a week, which is another reason to pin locally.
- **Ownership:** the fixture only touches catalogs named `sq_test_*` whose comment carries its
  marker (`sq test fixture: building since=<unix>` or `complete sha256=<hash>`). The
  `sq_test_run_` prefix is reserved for run catalogs.
- **Reference:** the Databricks Sakila follows sq's MySQL Sakila (`sakiladb/mysql`). The schema
  files are ported by hand (unsigned integers map to the smallest signed type that holds them,
  `year` to `INT`, `TIMESTAMP_NTZ` for timestamps, `special_features` as `ARRAY<STRING>`, no
  indexes or defaults). The data file is generated from MySQL by
  `go run ./drivers/databricks/dbxfixture/sakila/gen` (with `SQ_TEST_SRC__SAKILA_MY` set) and
  committed; it is byte-identical on regeneration.
- **Parity:** `drivers/databricks/dbxfixture/parity_test.go` compares the fixture with MySQL,
  column by column, row by row and view by view. It needs both envars, so it runs locally, not
  in CI. The generator and the parity tests reject a MySQL location with a query string.

## BigQuery

BigQuery is hosted only too. [`drivers/bigquery/bqfixture`](../drivers/bigquery/bqfixture) builds
Sakila in a dataset of a Google Cloud project, with Google's client rather than `sq`'s driver.
[CI.md](./CI.md#bigquery) covers the workflow.

- **Opt-in:** `SQ_TEST_SRC__SAKILA_BQ` holds `sq`'s BigQuery location, whose dataset is optional:
  `bigquery://<project>`. Unset or blank, the BigQuery tests skip; set but malformed, they fail. Run
  with `-count=1`: a cached result never contacts BigQuery.
- **Login:** the fixture never uses the machine's default Google login, which could be for any
  account. Name a credentials file in the envar `GOOGLE_APPLICATION_CREDENTIALS`, or with
  `credentials_file=` in the location. Without one, the tests fail. The login needs the role
  BigQuery User on the project.
- **Run datasets:** if the location has no dataset, the first test process of a `go test` invocation
  builds `sq_test_run_<host>_<runid>`, in under 10 seconds, and the invocation's other processes
  reuse it. The tests don't drop it. Its tables expire after 24 hours, and a later build sweeps the
  empty dataset. CI names its own, `sq_test_run_gh<run_id>_<run_attempt>`.
- **Pinned datasets, for local work:** use `bigquery://<project>/sq_test_dev_<name>` to build a copy
  once and reuse it. A pinned dataset is never rebuilt or swept, and its tables don't expire. Tests
  that write (they call `th.BQWritable`) skip with one.
- **Dropping a dataset:** run `go run ./drivers/bigquery/bqfixture/cmd/bqfixture drop <dataset>`,
  with the envar set. This is also the fix if a build fails, or if the Sakila files change: the
  tests then fail until the dataset is dropped.
- **Ownership:** the fixture deletes a dataset only if its name starts with `sq_test_` and it has
  the label `sq_test_fixture`, whose value is the state of the build.
- **Reference:** `go run ./drivers/bigquery/bqfixture/sakila/gen` generates the schema and data
  files from those of the Databricks fixture, so they also follow `sq`'s MySQL Sakila. Run it again
  after a change to the Databricks files.
- **Cost:** BigQuery bills for queries, at least 10 MiB for each table that a query reads. A run of
  every suite bills about 8 GiB, so run only the tests you need.

## Regenerating embedded fixtures

The in-repo fixtures are generated by scripts, not hand-authored, one generator
per format:

- **SQLite:** [`recreate_sakila_sqlite.sh`](../drivers/sqlite3/testdata/recreate_sakila_sqlite.sh)
- **DuckDB:** the [`portsakila`](../drivers/duckdb/internal/portsakila) tool
  (`go run ./drivers/duckdb/internal/portsakila/cmd/portsakila`), which ports the
  SQLite fixture and emits the `duckdb-sakila-*.sql` scripts it then executes
- **CSV/TSV:** [`generate-sakila.sh`](../drivers/csv/testdata/generate-sakila.sh)
- **XLSX:** the [`genxlsx`](../drivers/xlsx/internal/genxlsx) command
  (`go run ./drivers/xlsx/internal/genxlsx`)
- **Parquet:** [`generate-sakila.sh`](../drivers/parquet/testdata/generate-sakila.sh), which
  converts the CSV fixtures with the `duckdb` CLI

Regenerate with those when the schema or data changes, rather than editing the
binary fixtures directly.

## User-facing Sakila

Sakila also underpins the end-user docs: the [sq.io](https://sq.io) tutorial and
command examples query `@sakila` sources, and downloadable Sakila datasets are
served from the site ([`site/static/testdata/`](../site/static/testdata), e.g.
[`sq.io/testdata/sakila.db`](https://sq.io/testdata/sakila.db)) so readers can
follow along.

Those published files are copies of the canonical fixtures, not a separate
dataset. Generate them with:

```shell
go run ./test/fixtures/internal/gentestdata
```

It copies the plain files and rebuilds `sakila-csv.tar.gz` and
`sakila-tsv.tar.gz` deterministically, so re-running on an unchanged tree
produces identical bytes. [`test/fixtures`](../test/fixtures) guards the result:
if a published copy drifts from its canonical source, the test fails and names
the command. Don't edit `site/static/testdata/` by hand.

Because the docs show query output from these files, restoring them changes
documented output too. Sweep `site/content` for the affected values in the same
change.

## See also

- [`testh/sakila`](../testh/sakila): the Go test-constants package.
- [`.github/sakila-db.json`](../.github/sakila-db.json): the engine/version
  matrix.
- [`docs/DRIVERS.md`](./DRIVERS.md): driver development, including the
  `sakiladb/{driver}` image requirement for new SQL drivers.
- [`docs/CI.md`](./CI.md): the CI workflows that run the integration suites.
