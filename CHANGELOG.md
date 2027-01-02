# CHANGELOG

This file lists the notable changes in each `sq` release. `sq` is a decade+ old and still in no hurry
to reach `v1.0.0`. Until it does, things can change on a regular basis: look for ☢️ before you
upgrade.

**Emoji:** ☢️ breaking change, 🔒 security fix, 🐥 beta feature, 🫡 thanks to contributors.

## [v0.63.1] - 2027-01-02

This release signs the `.rpm` packages. `sq` itself hasn't changed since `v0.63.0`.

### Added

- [#2630], [#2651]: The `.rpm` packages are now signed with our own key. If you download the `.rpm` and
  install it with `rpm`, first [import the key](https://sq.io/docs/install/other#rpm). On Fedora 45
  and later, `rpm` refuses a package without a signature that it can check. If you use the
  [install command](https://sq.io/docs/install) or upgrade with `dnf`, you don't need to do anything.

## [v0.63.0] - 2027-01-02

On Debian and Ubuntu, the `sq` package is now called `sqio`. Nothing else has changed since
`v0.62.0`.

> [!IMPORTANT]
> **Before upgrading**, review the breaking change (☢️) below if you use Debian or Ubuntu. If you're
> on `v0.61.0` or earlier, also review those in
> [`v0.62.0`](https://github.com/neilotoole/sq/releases/tag/v0.62.0).

### Changed

- ☢️ [#2569], [#2589]: **The [`sqio` package](https://sq.io/docs/install/other#sqio)**. Debian and
  Ubuntu have a different package called `sq`, an encryption tool, and `apt upgrade` could replace
  ours with it. So our `.deb` is now called `sqio`. The command is still `sq`, and the packages for
  other systems keep their name. (🫡: [@c-nv-s](https://github.com/c-nv-s))
  - To switch, run `sudo apt remove sq`, then the [install command](https://sq.io/docs/install)
    again. Your config and data sources won't be touched.
  - If you only run the install command, it explains these steps, leaves your `sq` as it is, and
    exits with an error. This could affect a script that runs it again on the same machine.
  - If you download the `.deb`, install the new one with
    `sudo apt install ./sqio_0.63.0_linux_amd64.deb`, or `arm64`.
  - 👉 If you last ran the install command before `v0.58.0`, switch before you upgrade Debian or
    Ubuntu to a new release. Otherwise, their `sq` can still replace ours.
  - After you switch, don't run `apt install sq`. It replaces `sqio` with the other `sq`.

## [v0.62.0] - 2027-01-02

Every command now starts faster, and [diagrams](https://sq.io/docs/inspect/diagrams) have a new
look. In JSON output, a count that `sq` doesn't know is now `null`. The
[JSON Schemas](https://sq.io/docs/jsonschema) have a new revision (`rev6`), which also adds
[`sq tbl copy`](https://sq.io/docs/cmd/tbl-copy) and
[`sq tbl truncate`](https://sq.io/docs/cmd/tbl-truncate).

> [!IMPORTANT]
> There were several `sq` releases over the holidays. **Before upgrading**, review the breaking
> changes (☢️) in each release since your installed version of `sq`. There have been some
> significant ones, especially from
> [`v0.57.0`](https://github.com/neilotoole/sq/releases/tag/v0.57.0) onwards, to queries, command
> output and other behavior.
>
> In particular, if you have a script that reads `sq`'s JSON output, check the changes to the
> [JSON Schemas](https://sq.io/docs/jsonschema#revisions-and-compatibility) and to
> [`sq inspect` output](https://sq.io/docs/inspect/changelog).

### Changed

- ☢️ [#2629], [#2634]: **Unknown counts are now `null`** in JSON and YAML output, not a `-1`
  sentinel as before (or, in some cases, `0`). This could affect `row_count` in
  [`sq inspect`](https://sq.io/docs/inspect) and `rows_affected` in
  [`sq sql`](https://sq.io/docs/cmd/sql#results). If your script looks for `-1`, look for `null`
  instead.
- **[`sq inspect`](https://sq.io/docs/inspect)**. If you have a script that reads `sq inspect`
  output, see the [inspect changelog](https://sq.io/docs/inspect/changelog/#v0-62-0).
  - ☢️ [#2490], [#2583], [#2604]: On Postgres, SQLite and rqlite, some views and tables that `sq`
    can't read or count are now listed, with a row count of `null`.
    (🫡: [@ump45nose](https://github.com/ump45nose))
  - ☢️ [#1194], [#2582]:
    [SVG and PNG diagrams](https://sq.io/docs/inspect/diagrams#svg-and-png) have a new look, in
    color, and the SVG has a new structure.
  - ☢️ [#2595], [#2599], [#2603]: Some `--dbprops` values have changed for SQLite, rqlite and files
    such as CSV. This also fixes some false differences in `sq diff`.
  - [#2574]: Fixed a rare problem with Postgres tables that are dropped while the command runs.
- [#1855]: **[`sq diff --data`](https://sq.io/docs/diff#--format)**. It's now easier to see
  which rows differ in formats such as `json` and `yaml`, where a row takes up several lines: each
  `@@` line also gives the row numbers, as in `rows 12-14`.
  (🫡: [@khoipn21](https://github.com/khoipn21))
- [#2623]: **[Linux package repositories](https://sq.io/docs/install/other#repos)**.
  [`install.sh`](https://sq.io/docs/install) now sets up `apt` and `yum` to get `sq` from
  `pkg.sq.io` instead of `fury.io`. Existing installs keep working. To switch, run the install
  command again. If your network only allows approved hosts, allow `pkg.sq.io` first.
- 👉 [#2569]: **Debian and Ubuntu**. In `v0.63.0`, the `.deb` package will be renamed from `sq` to
  `sqio`, because Debian and Ubuntu have
  [a different package called `sq`](https://sq.io/docs/install/other#sequoia), which can replace
  ours. The command will still be `sq`. If you download the `.deb` yourself, use the
  [install command](https://sq.io/docs/install) to avoid this now.

### Fixed

- [#1194]: **Startup**. Every command starts faster. Also fixed an occasional crash at startup on
  Windows.
- [#2375], [#2607]: **Ctrl-C during a write**. On most databases, `sq` now tells you if the write
  may have been saved. Before, it could just say `canceled`.
- **`sq tbl`**:
  - [#2571]: [`sq tbl truncate`](https://sq.io/docs/cmd/tbl-truncate) of a SQL Server view deleted
    the rows of the view's table. It now refuses a view.
  - [#2062], [#2317], [#2621]: [`sq tbl copy`](https://sq.io/docs/cmd/tbl-copy) and
    `sq tbl truncate` now support `--json` and `--jsonschema`.
    (🫡: [@ump45nose](https://github.com/ump45nose))
- **[Output formats](https://sq.io/docs/output)**:
  - ☢️ [#2606]: [`--xlsx`](https://sq.io/docs/output#xlsx) now gives an error if a value is too long
    for an Excel cell, instead of cutting it off.
  - ☢️ [#2601], [#2611]: Special characters in
    [custom date and time formats](https://sq.io/docs/config#formatdatetime) are now escaped in
    JSON, XML, HTML and Markdown. If you escaped a JSON format by hand, as in `%Y \"%m\"`, remove
    the backslashes. (🫡: [@Zhfrn88](https://github.com/Zhfrn88))
  - ☢️ [#2619]: When printing results, `sq` ignored
    [`format.time`](https://sq.io/docs/config#formattime) for time columns from some databases. It
    now uses it.
  - [#2619], [#2622]: Fixed some invalid [YAML](https://sq.io/docs/output#yaml), and some text that
    could be read as a number.
- **[`sq diff`](https://sq.io/docs/diff)**:
  - [#2584], [#2586]: `--data` could show the wrong rows if a value had several lines.
  - [#2590], [#2592]: A large diff could be cut off with no error, for example if the disk was full.
- **[Sources](https://sq.io/docs/source)**:
  - [#2594]: [`sq add`](https://sq.io/docs/cmd/add) of a large remote file could time out.
  - [#1813]: While another `sq` process downloaded a remote file, reading other sources could stall.
    (🫡: [@AdrianoMMacedo](https://github.com/AdrianoMMacedo))
  - [#2561], [#2600], [#2602], [#2609]: Various
    [location completion](https://sq.io/docs/cmd/add#location-completion) fixes, mostly for Bash.
    (🫡: [@KRISHNA-MANOHAR123](https://github.com/KRISHNA-MANOHAR123))
  - [#2089]: [Placeholders](https://sq.io/docs/secrets#url-encoding) such as `${keyring:db}` were
    sometimes URL-encoded by mistake. (🫡: [@1RB](https://github.com/1RB))
- **[Config](https://sq.io/docs/config)**:
  - [#2622]: Some unusual option values, such as `? %H`, made the config file unreadable.
  - [#2585]: [`sq config edit`](https://sq.io/docs/cmd/config-edit) no longer loses your changes if
    you make a mistake, and now reports misspelled options.
- **Databases**:
  - 🔒 [#2020], [#2615]: [Postgres](https://sq.io/docs/drivers/postgres): fixed a rare problem with
    passwords that contain both `?` and `=`, if you chose another catalog with
    [`--src.schema`](https://sq.io/docs/source#override-the-schema).
    (🫡: [@amdadulbari](https://github.com/amdadulbari))
  - [#2580]: [SQL Server](https://sq.io/docs/drivers/sqlserver): `sq` could hang if the server
    didn't answer.
  - [#2588]: [MySQL](https://sq.io/docs/drivers/mysql): `sq` crashed if the location had the
    parameter `strict`.
  - [#2629]: MySQL and [MariaDB](https://sq.io/docs/drivers/mysql#mariadb): `sq inspect` mixed up
    tables whose names differ only in case, such as `Sales` and `sales`.
  - [#2558], [#2572]: [DuckDB](https://sq.io/docs/drivers/duckdb): clearer errors for a `sum()`
    that's infinite or `NaN`. (🫡: [@1akashkalita](https://github.com/1akashkalita))
- [#2613]: You can now opt in to **[release notices](https://sq.io/docs/cmd/version#notices)**,
  which tell you when there's a new version of `sq`. They're off by default.
- [#2568]: **[`install.sh`](https://sq.io/docs/install)** on Alpine sometimes failed to find the
  latest version of `sq`.
- [#1634], [#1783], [#2023]: **Tests and internals**. Various improvements.
  - 🫡: [@devkartikrathi](https://github.com/devkartikrathi),
    [@loaff123](https://github.com/loaff123), [@mvanhorn](https://github.com/mvanhorn)

## [v0.61.0] - 2026-12-30

> [!IMPORTANT]
> **Before upgrading**, review the breaking changes (☢️). If you're on `v0.59.0` or earlier, also
> review those in [`v0.60.0`](https://github.com/neilotoole/sq/releases/tag/v0.60.0).

### Added

- [#2543], [#2549]: **[Columns as conditions](https://sq.io/docs/query#boolean-values)**. Filter on a
  boolean column with `where(.active)`.
- [#2481]: **[`sq sql --xlsx`](https://sq.io/docs/cmd/sql#results)**. If you run several queries at
  once, the results of each one now get their own worksheet.
- [#2532]: **Signed macOS binaries**. macOS no longer blocks `sq` if you
  [download it](https://sq.io/docs/install/other#binaries) with a browser.
- [#2200]: **[Release notices](https://sq.io/docs/cmd/version#notices)**. In a terminal, `sq` tells
  you about a new release, at most once a day. To turn this off, use
  `sq config set update.check false`. (🫡: [@drluckyspin](https://github.com/drluckyspin))

### Changed

- ☢️ [#2552]: **Boolean columns in files**. In CSV, Excel and some JSON files, filters such as
  `where(.active == true)` silently gave wrong results. They now work, but `.active == "true"` no
  longer matches.
- ☢️ [#2557]: **[Joins](https://sq.io/docs/query/joins#join-conditions)** on a column with its table
  name, such as `join(.address, .address.address_id)`, matched nearly every pair of rows. They now
  compare the column in the two tables. To join on a boolean being true, use `.b.active == true`.
- ☢️ [#2510], [#2514]: **[Source locations](https://sq.io/docs/source)**. The
  [keyring](https://sq.io/docs/secrets#keyring) now stores only the password, not the whole
  location. Existing sources still work. Output shows a placeholder such as `${env:PW}`, not
  `xxxxx`. [`sq add`](https://sq.io/docs/cmd/add) refuses an invalid location, even with
  `--skip-verify`.
- ☢️ [#2527], [#2537], [#2548]: **[`sq diff`](https://sq.io/docs/diff)** is faster on large tables,
  and includes Postgres materialized views and foreign tables, and MariaDB system-versioned tables.
  [`--counts`](https://sq.io/docs/diff#compare-row-counts) now works by itself, and then fails if a
  count is unknown. Flags that compare nothing fail too.
- ☢️ [#2533], [#2537]: **[`sq inspect`](https://sq.io/docs/inspect) output**. ClickHouse row counts,
  and some Postgres and MariaDB table types, have changed. See the
  [upgrade guide](https://sq.io/docs/inspect/changelog/#v0-61-0).
- ☢️ [#2384]: **[ClickHouse outer joins](https://sq.io/docs/drivers/clickhouse#outer-joins)**.
  Columns of unmatched rows are now null, not a default such as `0`. To undo this, or if the
  ClickHouse user has `readonly = 1`, add `join_use_nulls=0` to the source's location.

### Fixed

- 🔒 [#2514]: **Passwords in errors**. An error no longer shows the password if you type a location
  in place of a name, as in `sq ping rqlite://alice:hunter2@db`.
- [#2375]: **Ctrl-C during a write** to [Postgres](https://sq.io/docs/drivers/postgres) or
  [BigQuery](https://sq.io/docs/drivers/bigquery#interrupted-writes). `sq` could say `canceled` when
  the write was saved. It now checks first.
- [#2542]: **[`having`](https://sq.io/docs/query#having)** with an aggregate's alias could give wrong
  results or an error.
- [#2453]: **[Piped CSV and TSV](https://sq.io/docs/source/detect#driver-type)** with two columns is
  now detected, if it has at least three rows. (🫡: [@ump45nose](https://github.com/ump45nose))
- **Databases**:
  - [#1679], [#2380]: [SQL Server](https://sq.io/docs/drivers/sqlserver): selecting or comparing the
    result of a comparison or [`contains()`](https://sq.io/docs/query/functions#contains) was an
    error. (🫡: [@khoipn21](https://github.com/khoipn21))
  - [#2537]: [Postgres](https://sq.io/docs/drivers/postgres#materialized-views): `sq inspect` failed
    on some materialized views.
  - [#2541]: [MariaDB](https://sq.io/docs/drivers/mysql#mariadb): `sq sql` lost the results of a
    block such as `BEGIN NOT ATOMIC ... END`.
  - [#2525], [#2556]: [BigQuery](https://sq.io/docs/drivers/bigquery): stalled connections, and
    inserts refused because of a rate limit.
  - [#2526]: [rqlite](https://sq.io/docs/drivers/rqlite): `not authorized` errors with the next
    release, `v10.11.2`.

## [v0.60.1] - 2026-12-29

> [!IMPORTANT]
> **Upgrading from `v0.59.0` or earlier?** First review the breaking changes (☢️) in
> [`v0.60.0`](https://github.com/neilotoole/sq/releases/tag/v0.60.0). It came out shortly before
> this release, so they're easy to miss.

### Fixed

- **Hangs while writing to a database** ([#2515]). `sq` could hang if it hit an internal error during
  an [`--insert`](https://sq.io/docs/output#insert), or while it loaded a file such as a CSV. In most
  such cases, it now stops and reports the error. If the database supports transactions, `sq` also
  rolls back the write. (🫡: [@drluckyspin](https://github.com/drluckyspin))

## [v0.60.0] - 2026-12-29

`sq` can now execute arbitrary SQL scripts via
[`sq sql --script`](https://sq.io/docs/cmd/sql#sql-scripts), and also now has a
[Google BigQuery driver](https://sq.io/docs/drivers/bigquery) (beta).

> [!IMPORTANT]
> **Before upgrading**, review the breaking changes (☢️). They affect SLQ queries, sources with a
> `schema` set, CSV and Excel files, `--output`, new source handles, Postgres sources that use
> `sslmode=verify-ca`, and scripts that use [`sq sql`](https://sq.io/docs/cmd/sql),
> [`sq inspect`](https://sq.io/docs/inspect) or [`sq ls`](https://sq.io/docs/cmd/ls).
>
> Skipping a release? Also review the breaking changes in
> [`v0.59.0`](https://github.com/neilotoole/sq/releases/tag/v0.59.0) and, if you're on `v0.57.0` or
> earlier, the many in [`v0.58.1`](https://github.com/neilotoole/sq/releases/tag/v0.58.1).

### Added

- **[SQL scripts](https://sq.io/docs/cmd/sql#sql-scripts)** ([#430]). Run a script of any length
  against a database with `sq sql --script`, from a file or stdin. `sq` prints the result of every
  statement. `sq sql` also accepts several statements in its argument.
  (🫡: [@c-nv-s](https://github.com/c-nv-s))
- 🐥 **[BigQuery](https://sq.io/docs/drivers/bigquery) driver** ([#85]). Query, inspect and write to
  Google BigQuery. (🫡: [@chapmanjacobd](https://github.com/chapmanjacobd))
- **[`--argjson`](https://sq.io/docs/query#numbers-booleans-and-null)** ([#2429]). Pass a number,
  boolean or null to a query, as in jq.
- **[`!` and `~` operators](https://sq.io/docs/query#operators)** ([#2328]): logical not and bitwise
  not. (🫡: [@devkartikrathi](https://github.com/devkartikrathi))

### Changed

- ☢️ **[SLQ queries](https://sq.io/docs/query#fundamentals)** ([#1539]). `sq` now rejects a query if
  it would ignore part of it. Put each step in its own segment: `.actor | .first_name`, not
  `.actor.first_name`. (🫡: [@khoipn21](https://github.com/khoipn21))
- ☢️ **CSV and Excel files** ([#2316], [#2498]). If every column is text, `sq` now uses the first
  row as the [header](https://sq.io/docs/detect#header-row), unless it looks like data. In Excel,
  `sq` reads a cell's value, not its displayed text, so `13%` can be `0.125`.
  (🫡: [@dmitriybabichev](https://github.com/dmitriybabichev))
- ☢️ **[`sq sql`](https://sq.io/docs/cmd/sql)** ([#2443]). On Postgres, several statements no longer
  share a transaction, unless you use `BEGIN` and `COMMIT`. On SQLite and DuckDB, `--readonly` is
  stricter. On Oracle, compilation errors now make the command fail.
- ☢️ **[Schema overrides](https://sq.io/docs/source#source-override)** ([#1762]). Commands that
  change tables, such as `--insert` and [`sq tbl drop`](https://sq.io/docs/cmd/tbl-drop), now use
  only the schema that's set for the source. Previously they could change a table in the default
  schema.
- ☢️ **[`--output`](https://sq.io/docs/output)** ([#2432]). `sq` now replaces the file only if the
  command succeeds. In Docker, mount the output directory, not a file.
- ☢️ **[Sources](https://sq.io/docs/source)** ([#1734]). New handles must be lowercase; existing
  ones still work. Output masks more of a source's location. To see all of it, add `--reveal`.
- ☢️ 🔒 **Postgres `sslmode=verify-ca`** ([#2424]). Without a root certificate configured, `sq` now
  also checks the server's host name
  ([GHSA-w722-7wvf-5whx](https://github.com/jackc/pgx/security/advisories/GHSA-w722-7wvf-5whx)). To
  check only the certificate authority, set `sslrootcert`.
- ☢️ **[`sq inspect`](https://sq.io/docs/inspect) output** ([#1728]). Mostly affects `--dbprops`.
  See the [upgrade guide](https://sq.io/docs/inspect/changelog/#v0-60-0).
  (🫡: [@helmipradita](https://github.com/helmipradita))
- ☢️ **`sq scratch`** ([#2358]). Removed this hidden command, and the `scratch` field in
  `sq ls --json`.

### Fixed

- 🔒 **Security tightening** ([#1561]). Fixed various unusual cases where `sq` could show credentials
  in its output or logs, and an escaping bug with a non-default Postgres server setting.
  (🫡: [@AnityaLab](https://github.com/AnityaLab))
- **Query results**. Fixed wrong results or errors for:
  - Row ranges that end before they start, such as `.[5:2]` ([#2452]).
  - [`contains()`](https://sq.io/docs/query/functions#contains) and similar functions in a
    comparison ([#2473]).
  - [Aliases](https://sq.io/docs/query#column-aliases) that match another column's name ([#2315]).
  - [Joins](https://sq.io/docs/query/joins) across sources, if a column has no declared type
    ([#2318]).
  - The `RFC3339Z` and `ISO8601Z` [time formats](https://sq.io/docs/output#dates-and-times), which
    didn't convert to UTC ([#2471]).
  - 🫡: [@Lazorisnotgood](https://github.com/Lazorisnotgood),
    [@Monish-cloud8](https://github.com/Monish-cloud8), [@ump45nose](https://github.com/ump45nose)
- **JSON, CSV and Excel files** ([#1730]). Fixed [JSON](https://sq.io/docs/drivers/json) values
  stored in the wrong columns, and some errors and hangs.
  (🫡: [@drluckyspin](https://github.com/drluckyspin))
- **[`--insert`](https://sq.io/docs/output#insert)** ([#1632], [#2361]). Now works with duplicate
  column names, such as from a join, and with synonyms on SQL Server and Oracle.
  - 🫡: [@hedigrrr1](https://github.com/hedigrrr1), [@voida6](https://github.com/voida6),
    [@Jelly-RayTian](https://github.com/Jelly-RayTian), [@ump45nose](https://github.com/ump45nose)
- **`sq sql`** ([#2443]). Statements with `RETURNING` now print their rows, and `COPY ... TO STDOUT`
  is an error instead of a hang. `--insert` no longer runs `WITH ... DELETE` and similar.
  (🫡: [@Ayham970](https://github.com/Ayham970))
- **`sq inspect`** ([#1728]). On SQL Server and SQLite, one unreadable view or virtual table no
  longer makes the whole command fail.
  - 🫡: [@helmipradita](https://github.com/helmipradita), [@ump45nose](https://github.com/ump45nose),
    [@arturbordignon](https://github.com/arturbordignon)
- **Databases**:
  - [Postgres](https://sq.io/docs/drivers/postgres): connections with some special characters in the
    password ([#2426]).
  - [Oracle](https://sq.io/docs/drivers/oracle): statements that ran twice after certain errors
    ([#2436]).
  - [ClickHouse](https://sq.io/docs/drivers/clickhouse): `no rows in result set` errors ([#2227]).
  - [rqlite](https://sq.io/docs/drivers/rqlite): duplicate rows if a write timed out on a cluster
    ([#2467]).
  - [Cassandra](https://sq.io/docs/drivers/cassandra): lost connections on a port other than 9042
    ([#2412]).
  - [SQLite](https://sq.io/docs/drivers/sqlite): stalls on some large inserts from a database into
    itself ([#2295]).
  - 🫡: [@thaildhe172591](https://github.com/thaildhe172591),
    [@jakezwang](https://github.com/jakezwang), [@rohan4naik](https://github.com/rohan4naik),
    [@jamesainslie](https://github.com/jamesainslie),
    [@SMAbbasHussain](https://github.com/SMAbbasHussain)
- **Commands**:
  - `sq add` accepts connection strings such as `'host=db user=alice'` ([#2506]).
  - [`sq mv`](https://sq.io/docs/cmd/mv) no longer reports false conflicts ([#2390]).
  - Ctrl-C stops `sq` promptly while it waits for piped input ([#2313]).
  - Various small fixes to output, flags and [`install.sh`](https://sq.io/docs/install).
  - 🫡: [@vantaflow](https://github.com/vantaflow), [@amdadulbari](https://github.com/amdadulbari),
    [@basil-k-aji-dev](https://github.com/basil-k-aji-dev)
- **Tests** ([#1973], [#2099]). Fixed a flaky test, and added a regression test.
  (🫡: [@1RB](https://github.com/1RB), [@momolly1024](https://github.com/momolly1024))

## [v0.59.0] - 2026-12-24

Highlights include a new [Cassandra driver](https://sq.io/docs/drivers/cassandra) (beta), much
faster inserts into [DuckDB](https://sq.io/docs/drivers/duckdb), and
[editor support](https://sq.io/docs/config#editor-support) for `sq`'s config files. This release
also stops some errors and logs from showing passwords (🔒).

> [!IMPORTANT]
> **Before upgrading**, review the breaking changes (☢️). They affect SQLite sources that have
> parameters such as `mode=ro`, Oracle dates, and scripts that read the output of
> [`sq inspect`](https://sq.io/docs/inspect) or [`sq version`](https://sq.io/docs/cmd/version).
>
> If you're upgrading from `v0.57.0` or earlier, also review the breaking changes in
> [`v0.58.1`](https://github.com/neilotoole/sq/releases/tag/v0.58.1).

### Added

- 🐥 **[Cassandra](https://sq.io/docs/drivers/cassandra) driver** ([#2204], [#2284]). Query
  and inspect Apache Cassandra, join its tables with other sources, and insert into existing tables.
  By default, `sq` refuses a query that has to read a whole table, unless it returns every row or
  only counts them. To allow other queries, set
  [`driver.cassandra.allow-full-scan`](https://sq.io/docs/drivers/cassandra#full-table-scans).
  (🫡: [@jamesainslie](https://github.com/jamesainslie))
- **[Editor support for config](https://sq.io/docs/config#editor-support)** ([#2241]). YAML editors
  can now suggest options and flag mistakes in `sq.yml` and
  [`sq config edit`](https://sq.io/docs/cmd/config-edit).

### Changed

- ☢️ **[SQLite location parameters](https://sq.io/docs/drivers/sqlite#add-source)** ([#2210],
  [#2214]). `mode`, `immutable` and `cache` now apply to every command. Some commands used to ignore
  them. For example, writes to a `mode=ro` source now fail. If a `mode=memory` source is now empty,
  or a `cache=shared` source fails with `database table is locked`, remove the parameter.
- ☢️ **Oracle dates** ([#2265], [#2281]). `DATE` and `TIMESTAMP` values are now read as UTC and
  keep their clock time. Previously they got the Oracle server's UTC offset, which could shift them
  when they were copied to another database. If yours are in another time zone,
  [set `SERVER LOCATION`](https://sq.io/docs/drivers/oracle#dates-and-time-zones). `sq` now returns
  an error if that isn't a valid time zone name.
- ☢️ **`sq inspect` output** ([#2182], [#2236], [#2237], [#1432]). rqlite sources now list incoming
  foreign keys, unique constraints and indexes. Some foreign keys on Postgres, SQLite and rqlite were
  wrong or missing, and are now correct. The
  [upgrade guide](https://sq.io/docs/inspect/changelog/#v0-59-0) shows each change.
  (🫡: [@yuga-hashimoto](https://github.com/yuga-hashimoto))
- ☢️ **[Update check](https://sq.io/docs/cmd/version#update-check)** ([#2198], [#2199], [#2213]).
  `sq version` no longer goes online in scripts. To get `latest_version` in JSON or YAML, add
  `--check`. In a terminal, `sq version` checks at most once a day, and `sq version -v` shows how to
  upgrade. You can also [turn checks off](https://sq.io/docs/config#updatecheck).
  (🫡: [@drluckyspin](https://github.com/drluckyspin))
- ☢️ **Rosé Pine [theme](https://sq.io/docs/config/themes)** ([#2205]). The two themes from `v0.58.2`
  are now one, which adapts to light and dark terminals. If you use either, run
  `sq config set theme rose-pine`. (🫡: [@drluckyspin](https://github.com/drluckyspin))
- **DuckDB inserts** ([#2242], [#2233]). [`--insert`](https://sq.io/docs/output#insert) into DuckDB
  is about ten times faster.
- **[`--render-sql`](https://sq.io/docs/cmd/sq#render-sql)** ([#2284]). If a query runs in `sq`'s own
  join database, the text output now has a comment that names the SQL dialect, such as
  `-- sqlite3:`. (🫡: [@jamesainslie](https://github.com/jamesainslie))
- 🐥 **[`sq explore`](https://sq.io/docs/cmd/explore)** ([#2216], [#2235], [#2237]). Miscellaneous
  tinkering with the early beta.

### Fixed

- 🔒 **Passwords in output**
  ([GHSA-9hvg-86wc-xv3m](https://github.com/neilotoole/sq/security/advisories/GHSA-9hvg-86wc-xv3m),
  [#2125]):
  - If `sq` can't parse a source location as a URL, the error no longer shows its password.
    Previously, MySQL and Oracle errors could show a password that's stored only in an envar or a
    file.
  - [`sq ls -v`](https://sq.io/docs/cmd/ls), logs, errors and shell completion no longer show a
    password or token in a location's parameters if it contains a `#` or comes after one.
  - 🫡: [@jamesainslie](https://github.com/jamesainslie), [@biisal](https://github.com/biisal)
- **Inserts** ([#2238], [#2243], [#2215], [#2272], [#2251], [#2271]).
  [`sq sql --insert`](https://sq.io/docs/cmd/sql) now refuses a statement such as
  `DELETE FROM actor`. Previously it deleted the rows from the source, then crashed.
  - Inserts no longer take minutes when the query reads the same SQLite database, fail at once when
    another process is writing to it, or hang when
    [`conn.max-open`](https://sq.io/docs/config#connmax-open) is `1`.
  - 🫡: [@Lumichandesu](https://github.com/Lumichandesu)
- **SQLite and [rqlite](https://sq.io/docs/drivers/rqlite)** ([#2219], [#2067], [#1432], [#2255],
  [#2266], [#2273]):
  - `sq sql --readonly` now blocks writes to a SQLite source. Read-only commands no longer create a
    missing database file in some cases.
  - `sq` ignores case in table names, as these databases do.
    [`sq tbl copy`](https://sq.io/docs/cmd/tbl-copy) no longer creates broken triggers.
  - `sq inspect` no longer fails on SQLite foreign keys such as `REFERENCES parent`, or crashes an
    rqlite server that has about 200 tables or more.
  - On rqlite, [`conn.open-timeout`](https://sq.io/docs/config#connopen-timeout) and the location's
    [`timeout`](https://sq.io/docs/drivers/rqlite#timeout) now take effect. To limit queries, use
    `timeout`, even with `insecure=true`.
  - 🫡: [@stan270](https://github.com/stan270)
- **[SQL Server](https://sq.io/docs/drivers/sqlserver)** ([#2283]). `sq inspect` no longer fails if
  the database is 2 GB or larger, or if a view has more than about 2.1 billion rows. It's also much
  less likely to stall or fail with a deadlock while other sessions create or drop tables.
- **Document sources** ([#2236], [#2207]). SQL run on a CSV, Excel or other document source can no
  longer change its cached data, which made later queries return wrong results. Canceling a JSON
  import on Windows no longer leaves a partial cache file. (🫡:
  [@Ayham970](https://github.com/Ayham970))
- **[Config](https://sq.io/docs/config)** ([#2173], [#2251], [#2192], [#2208]). Options that you set
  for all sources now also apply to [`sq diff`](https://sq.io/docs/diff),
  [`sq ping`](https://sq.io/docs/cmd/ping), [`sq add`](https://sq.io/docs/cmd/add) and the
  destination of `sq sql --insert`. Running several `sq` commands at once no longer loses config
  changes, or blocks them while `sq add` waits for a password.
  - 🫡: [@HY-Kai741](https://github.com/HY-Kai741), [@jamesainslie](https://github.com/jamesainslie)
- **[Schema overrides](https://sq.io/docs/source#source-override)** ([#2058], [#2278], [#2203]).
  `sq inspect` on Oracle, SQL Server and ClickHouse, and `sq diff`, now use the schema that's set
  for the source. Joins such as `.actor:a | join(.film_actor:f, .actor_id)` no longer fail when one
  is set.
  - 🫡: [@stan270](https://github.com/stan270), [@arturbordignon](https://github.com/arturbordignon)
- **`sq diff --data`** ([#1866]). Redirected or piped output no longer has stray color codes, such as
  `31m`. (🫡: [@lyn1dev](https://github.com/lyn1dev))

## [v0.58.2] - 2026-12-22

This release has security fixes (🔒) and two new color themes.

> [!IMPORTANT]
> **Upgrading from `v0.57.0` or earlier?** First review the breaking changes (☢️) in
> [`v0.58.1`](https://github.com/neilotoole/sq/releases/tag/v0.58.1). It came out shortly before
> this release, so they're easy to miss. They affect SLQ queries, how `sq` reads files, and the
> output of commands such as [`sq inspect`](https://sq.io/docs/inspect).

### Added

- **[Color themes](https://sq.io/docs/config/themes)** ([#2195]). Two built-in themes from the
  [Rosé Pine](https://rosepinetheme.com/palette/) palette: `rose-pine-dawn` for light backgrounds,
  and `rose-pine-dark` for dark ones. (🫡: [@drluckyspin](https://github.com/drluckyspin))

### Fixed

- 🔒 **Security fixes**
  ([GHSA-96q9-cpv5-6w73](https://github.com/neilotoole/sq/security/advisories/GHSA-96q9-cpv5-6w73)):
  - On Linux, each user now gets a private folder for temporary files. Previously users shared
    folders in `/tmp`, so one user could interfere with another, and `sq` crashed for everyone
    except the first user to run it, including after a `sudo` install.
  - Output now masks signed URL credentials and API keys in HTTP source locations.
  - When `sq db exec` fails, the log no longer includes `psql`'s output, which can contain SQL or
    credentials. It still appears on stderr.
  - Errors for malformed secret placeholders no longer quote text that could be part of a password.
  - 🫡: [@iefken](https://github.com/iefken), who reported the last three.

## [v0.58.1] - 2026-12-22

There's no `v0.58.0` release: its build failed partway through, so we fixed it and moved on to
`v0.58.1`.

Highlights include a new [Databricks driver](https://sq.io/docs/drivers/databricks) (beta),
customizable [color themes](https://sq.io/docs/config/themes), a command that teaches AI agents to
use `sq` ([`sq skill`](https://sq.io/docs/cmd/skill)), automatic
[UUID detection](https://sq.io/docs/detect#uuid-detection), and an early beta of
[`sq explore`](https://sq.io/docs/cmd/explore), an interactive data browser.

> [!IMPORTANT]
> **Before upgrading**, review the breaking changes (☢️), particularly if you use `sq` in scripts or
> other tools.
>
> Existing SLQ queries may produce different results, run more slowly or require syntax changes.
> Compare generated SQL across versions with [`--render-sql`](https://sq.io/docs/cmd/sq#render-sql)
> and test representative queries against your own data.
>
> If you query files, check inferred column types and converted values. If you use
> [`sq inspect`](https://sq.io/docs/inspect), [`sq diff`](https://sq.io/docs/diff) or
> [`sq config`](https://sq.io/docs/config) programmatically, review the changes to column metadata,
> row matching, exit statuses and configuration output. For `sq inspect`, follow the
> [upgrade guide](https://sq.io/docs/inspect/changelog/#v0-58-1).

### Added

- 🐥 **[Databricks](https://sq.io/docs/drivers/databricks) driver** ([#1747], [#2166]). Connect to
  a SQL warehouse with a personal access token. Join tables across sources or run native SQL with
  [`sq sql`](https://sq.io/docs/cmd/sql).
  - 🫡: [@arturbordignon](https://github.com/arturbordignon),
    [@zerafachris](https://github.com/zerafachris), [@dodoshell](https://github.com/dodoshell)
- ☢️ **[UUID detection](https://sq.io/docs/detect#uuid-detection)** ([#1488]). `sq` recognizes
  UUIDs in CSV, TSV, JSON and Excel, stores them in lowercase and creates native UUID columns on
  Postgres, SQL Server, DuckDB and ClickHouse.
  - Check scripts for `kind: uuid` where they expected `text` or `unknown`. Copying invalid UUIDs
    from SQLite or rqlite to a native UUID column can fail.
- **CSV and TSV text columns** ([#1916]). Use
  [`--driver.csv.text-columns=ExternalID`](https://sq.io/docs/config#drivercsvtext-columns) to
  keep IDs such as `001` and `1` distinct. Separate column names with commas. `sq` still detects
  types for the other columns. (🫡: [@hackandtoss](https://github.com/hackandtoss))
- **[Color themes](https://sq.io/docs/config/themes)** ([#2129]). Preview nine built-in themes with
  [`sq config theme browse`](https://sq.io/docs/cmd/config-theme-browse) or write your own in YAML.
  Themes adapt to light and dark terminals. Use `--theme` for a single command.
- **Markdown and HTML output** ([#1981]). Query results show `NULL` as an empty cell by default.
  To distinguish it from an empty string, set
  [`format.markdown.null`](https://sq.io/docs/config#formatmarkdownnull) or
  [`format.html.null`](https://sq.io/docs/config#formathtmlnull). For a single query, use the
  matching flag, such as `--format.markdown.null=NULL`.
  (🫡: [@JuanMCanchala](https://github.com/JuanMCanchala))
- **[`sq skill`](https://sq.io/docs/cmd/skill)** ([#2120], [#2043]). Install the
  [agent skill](https://sq.io/docs/agent-skills/) that matches your `sq` version with
  [`sq skill install`](https://sq.io/docs/cmd/skill-install), and check installed copies with
  [`sq skill status`](https://sq.io/docs/cmd/skill-status). Agents can also read the skill directly:
  `sq skill` prints it, and `sq skill postgres` prints a single topic. It all works offline. If you
  used `gh skill install`, reinstall to pick up the new path.
- **[JSON Schemas](https://sq.io/docs/jsonschema)** ([#2156]). Preview config and theme output with
  `--jsonschema`. Use [`sq jsonschema theme`](https://sq.io/docs/cmd/jsonschema-theme) to validate
  YAML themes in your editor.
- **ClickHouse table layout** ([#1645]). `sq inspect` reports sorting and partition keys under
  [`layout`](https://sq.io/docs/inspect#layout) in JSON and YAML.
- **Release verification** ([#2031]). GitHub releases include a Sigstore signature for
  `checksums.txt` and build provenance attestations for the listed archives and packages.
- 🐥 **[`sq explore`](https://sq.io/docs/cmd/explore) (early beta)** ([#626], [#2169]). Browse
  sources, filter tables and inspect columns in the terminal without changing the active source.
  Preview rows, then freeze columns, search and sort the fetched rows, or copy values as CSV or TSV.

### Changed

- ☢️ **[SLQ pipeline order](https://sq.io/docs/query#segment-order)** ([#1606]). `unique` and row
  ranges now run before later steps. On Sakila, `.actor | .first_name | unique | count` counts 128
  distinct names instead of 200 actors.
  - Before a range or `unique`, join any other sources and select the columns you'll need later.
    Qualify columns in joins after a subquery. Subqueries can [slow down large queries][#1977].
  - Ranges also apply before native aggregates ([#1620]). On SQLite,
    `.actor | order_by(.actor_id) | .[0:3] | _group_concat(.first_name)` now returns three names
    instead of all 200.
  - As [work on SLQ translation][#1622] continues, the SQL that `sq` generates for the same query
    may change again in future releases.
- ☢️ **[Joins](https://sq.io/docs/query#cross-source-joins) and schemas** ([#1707], [#1946]).
  Unqualified tables in a join use the leftmost table's source. Name other sources explicitly,
  including `@stdin.data` for piped data.
  - [`--src.schema`](https://sq.io/docs/source#source-override) applies to the source the query
    reads and rejects ambiguous overrides. Use `catalog.schema` without spaces. DuckDB also sets the
    current schema for native SQL.
  - 🫡: [@dirtyvanity](https://github.com/dirtyvanity),
    [@JuanMCanchala](https://github.com/JuanMCanchala),
    [@arturbordignon](https://github.com/arturbordignon)
- ☢️ **SLQ syntax** ([#1531], [#1584]). `sq` rejects extra tokens and second statements. Omit spaces
  around dots and alias colons and before sort suffixes, as in `.actor.first_name:name` and
  `order_by(.actor_id-)`.
  - SLQ accepts `-sum(.amount)`, `3e4` and trailing `#` comments after whitespace.
    [`count(*)`](https://sq.io/docs/query#count) is the only built-in that accepts `*`.
  - You can now use any SLQ keyword as an unquoted alias, as in `sum(.amount):sum` or
    `.first_name:where` ([#1945]). (🫡: [@arturbordignon](https://github.com/arturbordignon))
- ☢️ **File ingestion** ([#2137], [#2059]). After upgrading, `sq` re-ingests cached files on first
  use, reusing cached downloads. CSV, TSV, JSON, JSONL and JSONA imports can store numeric columns
  as text to [preserve precision](https://sq.io/docs/detect#number-precision). In a text column,
  `10` sorts before `2`.
  - CSV, TSV and Excel now share a [header detection rule](https://sq.io/docs/detect#header-row).
    Override it with `--ingest.header`. JSON and JSONL convert dates, times and booleans.
    [JSONA](https://sq.io/docs/drivers/json#json-array) keeps nested arrays and objects as compact
    JSON text.
  - 🫡: [@lee3Q](https://github.com/lee3Q), [@emreocell](https://github.com/emreocell),
    [@JuanMCanchala](https://github.com/JuanMCanchala), [@stan270](https://github.com/stan270),
    [@SMAbbasHussain](https://github.com/SMAbbasHussain)
- ☢️ **`sq inspect` [column metadata](https://sq.io/docs/inspect/table#column)** ([#1884], [#1936]).
  `base_type` gives the bare type, `column_type` the full declaration and `default_value` the SQL
  default. Column `position` starts at 1 across drivers. The
  [upgrade guide](https://sq.io/docs/inspect/changelog/#v0-58-1) shows how to update scripts.
  - Read precision, scale and [`time_zone`](https://sq.io/docs/inspect/table#time-zone) (`clause` or
    `name`) from `type_params`. For domains and aliases, check `type_schema` and `underlying_type`.
  - MySQL and MariaDB now return signed `TINYINT(1)` as `bool`. Set
    [`driver.mysql.tinyint1-as`](https://sq.io/docs/config#drivermysqltinyint1-as) to `int` to keep
    integer values ([#1888]).
  - 🫡: [@Gorkem-Taha](https://github.com/Gorkem-Taha),
    [@vivanpoddar](https://github.com/vivanpoddar)
- ☢️ **`sq diff` exit status and row matching** ([#1899], [#1002]). Check for `0` on a match, `1` on
  differences and `2` on usage or runtime errors. (🫡: [@PohpeDJH](https://github.com/PohpeDJH))
  - [`sq diff --data`](https://sq.io/docs/diff#row-matching) matches rows by key when both primary
    keys have the same column names and consist of non-nullable integers. An inserted row then
    appears as one addition. Otherwise, `sq` compares by position.
- ☢️ **Document sources and inserts** ([#2038], [#2046]). Documents are read-only. `sq sql` accepts
  one read query. Both query commands reject documents as
  [`--insert`](https://sq.io/docs/output#insert) destinations. SLQ option flags apply only to
  sources the query reads. Set destination options with
  [`sq config set --src`](https://sq.io/docs/cmd/config-set). (🫡:
  [@raahikodes](https://github.com/raahikodes))
- **Partial inserts** ([#1948]). ClickHouse, rqlite and Databricks can retain rows after a failed or
  canceled `--insert`. Check the reported row count and any unconfirmed batch before retrying. (🫡:
  [@arturbordignon](https://github.com/arturbordignon))
- ☢️ **Config output** ([#2117], [#2156]). With `--src`,
  [`sq config get`](https://sq.io/docs/cmd/config-get) and
  [`sq config ls`](https://sq.io/docs/cmd/config-ls) include inherited values. Filter verbose JSON
  or YAML by `is_set: true` for overrides. An empty `sq config ls` now prints `{}` in these formats.
- ☢️ **Source options** ([#2146], [#2155]). [`sq add`](https://sq.io/docs/cmd/add),
  `sq config set --src` and [`sq config edit`](https://sq.io/docs/cmd/config-edit) reject options
  for other drivers. Remove an old setting with `sq config set --src @handle KEY -D`.
- ☢️ **Command names and output** ([#2120], [#1980]). Replace `sq config keyring list` with
  [`sq config keyring ls`](https://sq.io/docs/cmd/config-keyring-ls). Use
  [`sq driver ls --verbose`](https://sq.io/docs/cmd/driver-ls) for the full table.
  [`sq help`](https://sq.io/docs/cmd/help) now shows a short overview. Use `sq help --all` for the
  full reference ([#2160]).
- ☢️ **Config, cache and SQLite files** ([#1688], [#1609]). Keep the config and ingest cache on a
  filesystem with OS file locking. Read-only commands now fail on missing SQLite databases. Create
  the file first with `sq add`.
- **Cancellation** ([#1830]). On SIGTERM, `sq` now removes temporary files and exits with status 1,
  like Ctrl-C. (🫡: [@jmichelsen](https://github.com/jmichelsen))
- ☢️ **[Docker images](https://sq.io/docs/install#docker)** ([#1987]). `:latest` and version tags
  now pull the slim image. Switch to `:full` or `:v0.58.1-full` for Vim and database clients such as
  `psql`. Per-architecture tags are gone. The MariaDB client requires TLS and verifies certificates
  by default.
- ☢️ **SQLite builds** ([#1694]). `make build` and `make install` now omit ICU. `REGEXP` is
  unavailable and `upper()`, `lower()` and `LIKE` handle ASCII case only.
- **[Scoop](https://sq.io/docs/install#windows)** ([#1933]). To migrate from the deprecated
  `neilotoole/sq` bucket, run `scoop uninstall sq`, `scoop bucket rm sq`, then `scoop install sq`.
- ☢️ **Claude Code and Codex plugin** ([#2141]). The plugin now installs as `sq@sq` instead of
  `sq@sq-io`. If you use it in Codex,
  [remove the old plugin and marketplace, then add them again](https://sq.io/docs/agent-skills/#sq-io)
  to keep getting updates. In Claude Code, keep using your existing `sq@sq-io` installation.

### Fixed

- 🔒 **SQL injection through `--arg`** ([#1912]). On MySQL, MariaDB and ClickHouse, a backslash in
  an [`--arg`](https://sq.io/docs/query#predefined-variables) value or SLQ string could cause part
  of it to run as SQL. Upgrade if you pass untrusted input to `--arg`.
  - Known limitation: [MySQL `JSON_VALUE` paths containing backslashes][#1915] can now fail.
- 🔒 **Credentials** ([#1740], [#1951], [#1889]). Fixed password and token leaks in `sq add`,
  [`sq ls`](https://sq.io/docs/cmd/ls), `sq diff --overview`, connection errors and
  [logs](https://sq.io/docs/config#logging). `SQ_LOG_LEVEL` now takes effect. (🫡:
  [@iefken](https://github.com/iefken))
- 🔒 **Markdown output** ([#1700]). [`--markdown`](https://sq.io/docs/output#markdown) now escapes
  more of the text from your data. Previously, query results could add links and images to the
  output. In `sq inspect --markdown`, a crafted view definition or table name could add live HTML.
- **SLQ** ([#1647], [#1685], [#1490]). Fixed `null` comparisons, operator precedence and quoted
  names. Restored `count_unique`. (🫡: [@aloneangel45](https://github.com/aloneangel45))
  - A known limitation remains for [Oracle 21c aliases in `group_by` and `having`][#1913].
- **`sq diff`** ([#1847], [#1940]). Fixed missed changes in UTC offsets, fractional seconds and
  columns following times or decimals. A canceled comparison no longer masks the original error.
  (🫡: [@arturbordignon](https://github.com/arturbordignon))
- **`sq inspect`** ([#1815], [#1944]). Fixed hangs with limited connections and failures when tables
  disappear during inspection. MySQL and MariaDB now support inspection without a selected database.
  - 🫡: [@SMAbbasHussain](https://github.com/SMAbbasHussain),
    [@arturbordignon](https://github.com/arturbordignon)
- **Database rows** ([#1669], [#1696]). Fixed DuckDB hangs inserting `NULL`, incorrect affected-row
  counts on rqlite and crashes reading ClickHouse arrays. (🫡:
  [@AmmarBasha2011](https://github.com/AmmarBasha2011))
- **Output** ([#1937], [#2105]). JSON, JSONA and JSONL now write floating-point `NaN`, `+Inf` and
  `-Inf` as `null`. Fixed multiline YAML strings, and line breaks and heading links in Markdown.
  Markdown and HTML no longer repeat the preceding value in a `NULL` cell.
  - 🫡: [@pfalor](https://github.com/pfalor), [@iefken](https://github.com/iefken),
    [@dmitriybabichev](https://github.com/dmitriybabichev),
    [@hackandtoss](https://github.com/hackandtoss),
    [@arturbordignon](https://github.com/arturbordignon)
- **Remote files** ([#2079], [#2086]). Fixed hangs and duplicate downloads.
  `Cache-Control: no-store` responses work with default settings. Library callers can retry
  truncated downloads in the same process.
  - 🫡: [@khoipn21](https://github.com/khoipn21), [@jaden2dev](https://github.com/jaden2dev),
    [@hackandtoss](https://github.com/hackandtoss)
- **Piped input** ([#1927], [#1947], [#1949]). In `sq inspect`, you can now name the piped source
  (`@stdin`) or a table (`@stdin.data` or `.data`). Naming another source leaves stdin unread.
  [`--ingest.driver`](https://sq.io/docs/inspect#inspect-source) works with `sq inspect` and
  accepts only document drivers, `sqlite3` and `duckdb`. `sq sql --readonly` no longer checks an
  unused active source.
  - 🫡: [@hackandtoss](https://github.com/hackandtoss),
    [@arturbordignon](https://github.com/arturbordignon)
- **Source handles and secrets** ([#1784], [#1794]). Fixed
  [secret placeholders](https://sq.io/docs/secrets#placeholders) in source locations and scratch
  connections. Rename handles that conflict with `@stdin` using
  [`sq mv`](https://sq.io/docs/cmd/mv).
  - 🫡: [@tonycoder-hub](https://github.com/tonycoder-hub),
    [@MentalOfCrow](https://github.com/MentalOfCrow)
- **Configuration** ([#2104], [#2121], [#2164]). TSV sources keep their CSV options. The editor no
  longer saves blank catalogs or schemas. Integer options reject fractions and out-of-range values.
  Pressing Ctrl-C to quit the editor no longer cancels `sq` ([#2171]).
- **Arguments and completion** ([#1883], [#1839]). [`sq` and `sq slq`](https://sq.io/docs/cmd/sq)
  accept the same `--arg` forms. Fixed grouped flags and shell completion after global flags and on
  Windows.
  - 🫡: [@Jelly-RayTian](https://github.com/Jelly-RayTian),
    [@KoustavaRamesha](https://github.com/KoustavaRamesha)
- **Go dependencies** ([#1995]). Release binaries include security fixes from `golang.org/x/net`
  v0.64.0.

## [v0.57.0] - 2026-12-20

### Fixed

- [#1900]: [`sq add -p`](https://sq.io/docs/cmd/add), `sq config keyring create -p` and
  `sq config keyring update -p` now send password prompts to stderr. This keeps prompts
  out of piped output.
- [#1900]: `sq add`, `src`, `group`, `ls` and `rm` now honor `--error.format=json` when
  rejecting invalid arguments before the command runs.
- [#1900]: [`sq inspect`](https://sq.io/docs/inspect) skips SQLite indexes dropped while
  it reads their metadata.

### Changed

- ☢️ [#1900]: The JSON and YAML output of `sq inspect` and `sq src` has changed for empty
  results. If your script checks for empty stdout, check the parsed value instead.
  - `sq inspect --dbprops` returns `{}` when there are no properties. `--catalogs` and
    `--schemata` return `[]` for empty lists. Empty `tables` and `columns` are also `[]`.
  - [`sq src`](https://sq.io/docs/cmd/src) returns `null` when there's no active source.
    For example, `sq src --json | jq -e '. != null'` tests for an active source.
- ☢️ [#1900]: [`sq rm`](https://sq.io/docs/cmd/rm) now lists removed sources in JSON and
  YAML even without `--verbose`. Removing one source returns a one-element array.
  Removing an empty group returns `[]`. Text output remains silent by default.
- `sq` is now built with [Go 1.27.5](https://go.dev/doc/devel/release#go1.27.5), which includes
  several security fixes in the Go standard library.

### Added

- [#1900]: Laid the groundwork for JSON Schema support across `sq` commands.

## [v0.56.1] - 2026-12-10

### Fixed

- 🔒 [GHSA-5vj5-xhhw-85m6](https://github.com/neilotoole/sq/security/advisories/GHSA-5vj5-xhhw-85m6):
  [`sq --html`](https://sq.io/docs/output#html) and
  [`sq --markdown`](https://sq.io/docs/output#markdown) now escape column names. Previously a column
  name taken from the data, such as a CSV header, could carry markup into the output.
  (🫡: [@iefken](https://github.com/iefken))

## [v0.56.0] - 2026-12-02

### Added

- [#1369], [#1409], [#1421], [#1423]: More engine versions are tested:
  [Oracle](https://sq.io/docs/drivers/oracle#supported-versions) 21c as well as 26ai; MariaDB 10.11,
  11.8 and 12, via the [MySQL](https://sq.io/docs/drivers/mysql#supported-versions) driver;
  [SQL Server](https://sq.io/docs/drivers/sqlserver) 2017 as well as 2019 and 2022; and
  [ClickHouse](https://sq.io/docs/drivers/clickhouse) 25.8, 26.3, 26.8 and 26.11.
- [#1007]: The `sq` container image is now also published to Docker Hub as
  [`neilotoole/sq`](https://hub.docker.com/r/neilotoole/sq), alongside
  [`ghcr.io/neilotoole/sq`](https://github.com/neilotoole/sq/pkgs/container/sq). The image now ships
  with SLSA build provenance and an SPDX SBOM.

### Changed

- ☢️ [#1409]: The ClickHouse driver now requires ClickHouse 25.8 or later. It was documented as
  supporting v25+, but 25.3 and earlier lack the `UPDATE` statement the driver uses.
- [#1151]: Opening a [DuckDB](https://sq.io/docs/drivers/duckdb#extensions) source is much faster
  and no longer needs network access, because extensions not built into `sq` now load on first
  use.
- [#1416]: An invalid option value in the config file, such as `conn.open-timeout: 10x`, no longer
  stops every `sq` command from running. The value is ignored, a warning is logged, and the
  option's default is used. A command that saves the config, such as
  [`sq add`](https://sq.io/docs/cmd/add), still fails until the value is corrected, for example
  with [`sq config set`](https://sq.io/docs/cmd/config-set).
- [#1285]: The legacy `neilotoole/sq` Homebrew tap is retired. Anyone who installed `sq` from that
  tap is moved to the [homebrew-core formula](https://formulae.brew.sh/formula/sq)
  (`brew install sq`) on their next `brew update`. Homebrew no longer builds bottles for Intel Macs,
  so `brew install sq` builds from source there. To skip the build, download the `macos-amd64`
  binary from [GitHub releases](https://github.com/neilotoole/sq/releases).
- ☢️ [#1435]: `sq` is now built with Go 1.27, which picks up fixes for several vulnerabilities in
  the Go standard library. Go 1.27 only officially supports macOS 13 Ventura and later. `sq` might
  keep working on older macOS versions, but no promises.
- [#1235]: [`sq version -v`](https://sq.io/docs/cmd/version) makes a newer release stand out, if one
  is available. (🫡: [@drluckyspin](https://github.com/drluckyspin))

### Fixed

- ☢️ [#1422], [#1423], [#1428]: [`sq inspect`](https://sq.io/docs/inspect) output for MariaDB has
  changed, so anything that relies on the old output may need updating. A nullable column with no
  declared default now has no default value, as on MySQL. It was reported with a default of `NULL`.
  - Foreign keys and `CHECK` constraints could also be wrong or duplicated.
  - On MySQL too, inspect of a whole source failed if a table had a `UNIQUE` key and a foreign key
    of the same name.
- ☢️ [#1286], [#1287], [#1369]: `sq inspect` output for Oracle has changed, so anything that relies
  on the old output may need updating. Column types now match the declaration (`TIMESTAMP(6)`, not
  `TIMESTAMP(6)(11)`), and `base_type` is populated, where it was always empty.
  (🫡: [@mvanhorn](https://github.com/mvanhorn))
  - Multi-row [`--insert`](https://sq.io/docs/output#insert) no longer fails with `ORA-00933` on
    versions before 23ai.
- [#1409]: ClickHouse fixes. `sq inspect` missed or truncated some `CHECK` constraints, and the
  `istartswith` and `iendswith` functions failed on 25.8.
- [#1300], [#1311]: SQLite fixes. `sq inspect` resolves a table name case-insensitively, as a query
  does, and includes virtual tables such as FTS5 in the table count.
  (🫡: [@mvanhorn](https://github.com/mvanhorn))
- [#1392], [#1420]: Two ingest bugs could make every query of a source fail with a scan error: an
  Excel sheet with blank rows above its header row, and a JSON file containing an integer too large
  for 64 bits. (🫡: [@dmitriybabichev](https://github.com/dmitriybabichev))
  - A source already ingested by an earlier version of `sq` stays affected until its cached ingest
    is cleared with [`sq cache clear @handle`](https://sq.io/docs/cmd/cache-clear).
- [#1375], [#1386], [#1414], [#1434]: CSV and TSV fixes. A UTF-8 byte order mark, as written by
  Excel's "CSV UTF-8" export, no longer corrupts the first column name. An empty file reports
  `has no data` instead of panicking. A header-only file ingests as an empty table. On Windows and
  in the `sq` container image, `sq add` of a small TSV file no longer fails with
  `unable to determine driver type`. (🫡: [@dmitriybabichev](https://github.com/dmitriybabichev),
  [@56steve](https://github.com/56steve))
- [#1220]: A source location's inline password could be written to the debug log in cleartext, for
  some ClickHouse, SQLite and DuckDB sources.
- [#1416]: Edge cases of [`ingest.sample-size`](https://sq.io/docs/config#ingestsample-size) no
  longer cause mistyped columns, `no records` errors or panics. A header row and blank Excel rows
  no longer count toward the sample, and `sq config set` rejects a value below 1.
- [#1225]: A malformed selector inside `order_by()` is now reported, instead of being silently
  dropped and the query running unordered. (🫡: [@no-hup](https://github.com/no-hup))
- [#1165], [#1209]: A duration option set on a source, such as `conn.max-idle-time`, was silently
  ignored once `sq` reloaded its config. (🫡: [@no-hup](https://github.com/no-hup))

## [v0.55.0] - 2026-09-09

### Added

- [#986]: [`sq driver ls`](https://sq.io/docs/cmd/driver-ls) with `-j` / `-y` now reports an
  `is_embedded_sql` field for each driver, `true` for the in-process SQL drivers (SQLite, DuckDB)
  and `false` for the networked engines (including rqlite, which is SQLite-backed but reached over
  HTTP) and non-SQL drivers.

### Changed

- ☢️ [#1136]: In JSON output, a backspace or form feed inside a string value is now written using
  its two-character short escape instead of the six-character numeric escape. This aligns `sq` with
  the behavior of `encoding/json` since [Go 1.22](https://go.dev/doc/go1.22#encoding/json). Both
  spellings decode to the same string, so anything that parses `sq`'s JSON is unaffected, and only
  output containing one of those two characters changes at all. Stored fixtures, golden files or
  checksums that compare `sq`'s JSON byte-for-byte may need regenerating.

### Fixed

- [#975]: A join across two sources could fail with `database is locked` when large tables were
  copied into the temporary join database.
- [#1017]: A canceled or failed table copy or ingest could commit a partially-written table instead
  of rolling back.
- [#976], [#994]: The DuckDB driver now correctly quotes table, column, and schema names that
  contain a double quote (e.g. a `we"ird` table created from a CSV header), completing the
  identifier-quoting fix [#821] applied to SQLite and rqlite.
- [#968]: Aligned the SQLite and DuckDB Sakila test fixtures with the canonical schema used by the
  other drivers.

## [v0.54.1] - 2026-06-23

### Fixed

- [#866], [#868]: Ingesting document sources (CSV, JSON, Excel, etc.) is now much faster, especially
  on Windows and other slow filesystems.
- [#865]: Fixed shell-completion regressions.
- [#863]: `FORCE_COLOR` handling now follows the [force-color.org](https://force-color.org/)
  conventions.
- [#919]: [`sq inspect`](https://sq.io/docs/inspect) on an Oracle source now handles materialized
  views correctly.
- Various other bug fixes: [#859], [#902], [#911], [#915], [#916], [#918], [#920], [#923], [#926].

## [v0.54.0] - 2026-06-19

### Added

- 🐥 [#444]: New [driver](https://sq.io/docs/drivers/rqlite) for [rqlite](https://rqlite.io), the
  lightweight distributed database built on SQLite.
- [#441]: Revamped [secrets handling](https://sq.io/docs/secrets). Source credentials no longer need
  to live as plaintext in `sq.yml`: source locations accept `${scheme:path}` placeholders that are
  resolved at connect time, and secrets are consistently redacted in output unless you opt in to
  disclosure.
  - [#714]: Supported placeholder resolvers:
    - OS keychain: `${keyring:3d28xd3jcr}`
    - Environment variables: `${env:DB_PASSWORD}`
    - File contents: `${file:/run/secrets/db_pw}`
    - 1Password: `${op://Private/sakila/dsn}`
  - [#717], [#729]: New global flags:
    - [`--reveal`](https://sq.io/docs/secrets#redaction): show secret values in output; supersedes
      the now-deprecated `--no-redact`.
    - [`--expand`](https://sq.io/docs/secrets#expanding-placeholders): print resolved placeholder
      values instead of the verbatim `${scheme:path}` text.
  - [#716]: [`sq config export`](https://sq.io/docs/cmd/config-export) dumps the active config to
    YAML, primarily for backups. With `--expand`, placeholders are resolved in-line, making the
    export a self-contained (but plaintext) snapshot.
- [#660]: [`sq inspect`](https://sq.io/docs/inspect) gained
  [`svg-erd`](https://sq.io/docs/inspect#svg-erd) and
  [`png-erd`](https://sq.io/docs/inspect#png-erd) output formats that render the schema ERD directly
  to `.svg` or `.png` image files.
  - Uses an embedded [Graphviz](https://graphviz.org) engine (via
    [goccy/go-graphviz](https://github.com/goccy/go-graphviz)): the generated images are not the
    prettiest, but it's a start.
- [#846]: New [`format.decimal`](https://sq.io/docs/output#decimal) option and `--format.decimal`
  flag (`string` | `number`) controlling whether decimal values render as quoted strings or bare
  numbers in JSON and YAML output.

### Changed

- [#900]: HTTPS requests (used when downloading remote sources) now require a minimum of TLS 1.2,
  matching the Go standard library default. TLS 1.0 and 1.1, deprecated by RFC 8996, are no longer
  accepted.
- [#851]: In colored output, structural punctuation is now rendered muted rather than bold, so
  values stand out.
- [#846]: YAML now renders decimal values as quoted strings by default, matching JSON. Set
  [`format.decimal=number`](https://sq.io/docs/output#decimal) to restore bare numbers.
- ☢️ [#594]: [`avg()`](https://sq.io/docs/query/#aggregate-functions) now returns a consistent
  `float` on every SQL driver. Breaking for [Postgres](https://sq.io/docs/drivers/postgres) and
  [MySQL](https://sq.io/docs/drivers/mysql), which previously returned a lossless decimal.
- ☢️ [#839], [#853]: [`sum()`](https://sq.io/docs/query/#aggregate-functions) over an integer or
  decimal column now returns a consistent `decimal` on every SQL driver, rendered in JSON as a
  quoted string (e.g. `"20100"`).
- [#610]: The DuckDB driver now
  [opens sources read-only](https://sq.io/docs/drivers/duckdb#read-only-access-by-default) for
  non-writing commands, and [`sq sql`](https://sq.io/docs/cmd/sql) gained a `--readonly` (alias
  `--ro`) flag.
- ☢️ [#728], [#782]: The `redact` config option is renamed to
  [`secrets.reveal`](https://sq.io/docs/config#secretsreveal) with inverted polarity; existing
  configs are migrated automatically (after a [backup](https://sq.io/docs/config#upgrades)).
- [#692]: [`sq inspect -f mermaid-erd`](https://sq.io/docs/inspect#mermaid-erd) now syntax-colors
  its `erDiagram` source when writing to a terminal.
- [#758]: For SQLite (and rqlite) sources, [`sq tbl copy`](https://sq.io/docs/cmd/tbl-copy) now
  copies the source table's indexes and triggers to the destination.

### Fixed

- [#851]: Two fixes to [`yaml`](https://sq.io/docs/output#yaml) output: a numeric value from an
  untyped column is now colorized, and a `BLOB` value is now encoded as base64.
- [#844]: On [Oracle](https://sq.io/docs/drivers/oracle), a query whose result is a computed
  `NUMBER` with a fractional value no longer fails with a scan error; such numbers are now typed as
  `decimal`.
- [#594]: On [SQL Server](https://sq.io/docs/drivers/sqlserver), `avg()` over an integer column no
  longer performs integer division and truncates the result.
- [#741], [#743]: [`sq add`](https://sq.io/docs/cmd/add) shell completion now supports
  [ClickHouse](https://sq.io/docs/drivers/clickhouse) and
  [Oracle](https://sq.io/docs/drivers/oracle).
- [#699]: [`sq inspect`](https://sq.io/docs/inspect) on [SQLite](https://sq.io/docs/drivers/sqlite)
  sources no longer executes pragmas that write to the database or scan the whole file, which could
  make each inspect painfully slow.
- [#720]: Fixed [SQLite driver](https://sq.io/docs/drivers/sqlite) path handling for source
  locations with connection params (e.g. `sqlite3:///path/to/db?mode=ro`).
- [#750], [#752], [#757], [#759]: A batch of fixes to the `CREATE TABLE` DDL rewriting that backs
  table copy and column-kind alteration on the [sqlite3](https://sq.io/docs/drivers/sqlite) driver.
- [#783]: `sq db dump cluster` no longer writes the database password to the sq log file.
- [#783]: [`sq cache clear @src`](https://sq.io/docs/cmd/cache-clear) now clears every cache dir
  belonging to the source, including stale dirs left over from a changed location, schema, or ingest
  options.
- [#783]: [`sq add`](https://sq.io/docs/cmd/add) and [`sq mv`](https://sq.io/docs/cmd/mv) no longer
  permit a source handle nested below an existing source's handle.
- [#821]: On the [SQLite](https://sq.io/docs/drivers/sqlite) and
  [rqlite](https://sq.io/docs/drivers/rqlite) drivers, renaming a table, adding a column, or
  truncating it no longer fails when a table or column name contains a double quote.
- [#834]: On the [ClickHouse](https://sq.io/docs/drivers/clickhouse) driver, a result-column name
  containing a dot is no longer truncated to the segment after the last dot.

## [v0.53.0] - 2026-05-25

### Added

- [#601], [#615], [#628], [#629], [#640]: New `SLQ` string-matching functions. See
  [Query Guide](https://sq.io/docs/query) for per-driver behavior and SQLite ASCII-CI quirks.
  - Case-sensitive literal substring matchers [`contains`](https://sq.io/docs/query#contains),
    [`startswith`](https://sq.io/docs/query#startswith), and
    [`endswith`](https://sq.io/docs/query#endswith).
  - Case-insensitive variants [`icontains`](https://sq.io/docs/query#icontains),
    [`istartswith`](https://sq.io/docs/query#istartswith), and
    [`iendswith`](https://sq.io/docs/query#iendswith).
  - User-controlled wildcard matchers [`like`](https://sq.io/docs/query#like) and
    [`ilike`](https://sq.io/docs/query#ilike): `%` and `_` are wildcards.
- [#648]: [`sq inspect`](https://sq.io/docs/inspect) now has
  [`--markdown`](https://sq.io/docs/inspect#--markdown) and
  [`--html`](https://sq.io/docs/inspect#--html) output formats that generate schema documents with
  embedded entity relationship diagrams.
  - [#658]: `sq inspect` also gained a [`mermaid-erd`](https://sq.io/docs/inspect#mermaid-erd)
    output format (`--format=mermaid-erd`) that emits the bare [Mermaid](https://mermaid.js.org)
    entity-relationship diagram source for source and table schema inspection, with no surrounding
    document.

### Changed

- [#637]: Richer `SLQ` syntax-error reporting in both text and JSON
  [error formats](https://sq.io/docs/config#errorformat). You can set the new config option
  [`error.format.text.verbose`](https://sq.io/docs/config#errorformattextverbose) to `false` if you
  prefer the previous (less-verbose) `text` error format.
  ![sq text error reporting: verbose vs. summary](site/static/images/repo/sq_error_reporting_options.png)
- [#617], [#618]: `sq inspect` now omits an index whose key positions are _all_ expressions
  (previously MySQL and SQLite reported such an index with an empty `columns` list).

### Fixed

- [#617], [#618]: `sq inspect` now preserves the true key arity and position of indexes that contain
  functional/expression keys. A key like `lower(b)` in `CREATE INDEX ix ON t (a, lower(b), c)` is
  reported as an empty-string entry in the index's `columns`, so it is no longer indistinguishable
  from a real two-column `(a, c)`. Applies to SQLite, DuckDB, MySQL, and Postgres.
- [#612]: DuckDB [`INTERVAL`](https://sq.io/docs/drivers/duckdb) values now render in DuckDB's
  native, round-trippable text form (e.g. `1 year 2 months 3 days 04:05:06.789`) instead of the
  previous ad-hoc Go-style `μs` string.
- [#613]: [`sq inspect`](https://sq.io/docs/inspect) of a SQL Server source no longer returns tables
  from schemas other than the source's current schema.
- [#471]: The SQLite driver no longer fails with
  `unsupported Scan, storing
  driver.Value type string into type *time.Time` when a
  `DATETIME`/`DATE` column stores text that `mattn/go-sqlite3` doesn't natively convert — most
  commonly Rails' microsecond-precision `datetime(6)` columns. `sq` now re-runs the same timestamp
  parse and falls back to the raw text only when the value is genuinely unparseable.
- [#658]: `sq <command> --format=FORMAT` (e.g. `sq inspect --format=xlsx`) no longer fails with a
  spurious "diff does not support output format" error. The format check for
  [`sq diff`](https://sq.io/docs/diff) was being applied to every command's `--format` flag; it's
  now scoped to `sq diff` itself.
- [#652]: The [ClickHouse driver](https://sq.io/docs/drivers/clickhouse) now creates a copied table
  in its target schema (ClickHouse database) when the copy specifies one, rather than always in the
  connection's current database.
- [#484]: [`--insert`](https://sq.io/docs/tutorial#insert--modify) into a MySQL or Postgres table no
  longer fails when a same-named table exists in another schema.
- [#633]: A [query](https://sq.io/docs/query) using the single-segment `@handle.table:alias` form on
  the left of a pipeline (e.g. `@sakila.actor:a | .a.first_name`) no longer silently collapses to
  `SELECT * FROM <table>`.
- [#646]: A [query](https://sq.io/docs/query) whose alias is a reserved word (e.g.
  `.actor | .first_name:count`, `@sakila.actor:count`, or `join(.film_actor:count, ...)`) now
  applies that alias instead of silently dropping it. An alias that is an argument reference (e.g.
  `:$x`) is now rejected with a clear error rather than silently discarded.
- [#445]: Cross-source [`join`](https://sq.io/docs/query#join) no longer fails when the
  participating sources contain tables with the same name (e.g.
  `@src1.actor | join(@src2.actor, .actor_id)`).

## [v0.52.0] - 2026-05-15

### Added

- 🐥🦆 [#437]: Beta [DuckDB](https://duckdb.org) support. The `duck`
  [driver](https://sq.io/docs/drivers/duckdb) supports most of the DuckDB type system; and includes
  a standard set of in-tree extensions (`json`, `parquet`, `icu`, `fts`, `httpfs`, `excel`, `inet`,
  `autocomplete`, `tpch`, `tpcds`). See the [driver docs](https://sq.io/docs/drivers/duckdb).
- [#498]: [`sq inspect`](https://sq.io/docs/cmd/inspect) now reports foreign keys (`fk.outgoing` /
  `fk.incoming` per table), unique constraints, and indexes for every SQL driver (ClickHouse skipped
  — no foreign-key concept). Composite and cross-schema references are supported; see the
  driver-specific caveats in the [inspect docs](https://sq.io/docs/cmd/inspect).
- [#602]: [`sq`](https://sq.io/docs/cmd/sq) now features a
  [`--render-sql`](https://sq.io/docs/cmd/sq/#render-sql) flag, which prints the SQL (derived from
  `SLQ` input) that would be executed against the target database, _instead_ of running it. Honors
  `--format` with:
  - `text` or `raw`: the rendered SQL is printed.
  - `json` or `yaml`: a structured payload is printed containing the original SLQ, the rendered SQL,
    any [`--arg`](https://sq.io/docs/cmd/sq/#predefined-variables), the dialect and information
    about the sources that the query touches.

    ```yaml
    # $ sq --render-sql --yaml '@sakila/pg.actor | join(@sakila/my.film_actor, .actor_id) | .first_name, .last_name, .film_id | .[0:5]'
    slq: "@sakila/pg.actor | join(@sakila/my.film_actor, .actor_id) | .first_name, .last_name, .film_id | .[0:5]"
    sql: SELECT "first_name", "last_name", "film_id" FROM "actor" INNER JOIN "film_actor" ON "actor"."actor_id" = "film_actor"."actor_id" LIMIT 5 OFFSET 0
    dialect: sqlite3
    sources:
      target: "@join_xukcx3ye"
      inputs:
        - "@sakila/pg"
        - "@sakila/my"
    ```

### Changed

- ☢️ [#499]: `libsq.SLQ2SQL` now returns a structured `*libsq.RenderResult` type instead of
  `string`. Any `libsq` library consumers must update call sites; the `sq` CLI is unaffected.

## [v0.51.0] - 2026-05-10

### Added

- 🐥 [#501]: Beta [Oracle](https://sq.io/docs/drivers/oracle) support, built on the pure-Go
  [go-ora](https://github.com/sijms/go-ora) driver. No
  [Instant Client](https://www.oracle.com/database/technologies/instant-client.html) required. Kudos
  to [@drluckyspin](https://github.com/drluckyspin) for indulging enterprise Larry habits.

## [v0.50.2] - 2026-04-24

### Added

- [#552]: Agent-focused skill content under `skills/sq/` (prompts and references) to help AI
  assistants use `sq`, plus related nfpm/AUR packaging metadata. Kudos to
  [@drluckyspin](https://github.com/drluckyspin).

### Changed

- The [sq.io](https://sq.io) website is now hosted in the `./site/` dir instead of in a separate
  repo.

### Fixed

- [#555], [#556]: ClickHouse driver now populates `md.Catalog` correctly.

## [v0.50.0] - 2026-02-16

### Added

- 🐥 [#503]: Initial [ClickHouse](https://clickhouse.com) support. This is a beta release of the
  ClickHouse functionality; please
  [open an issue](https://github.com/neilotoole/sq/issues/new/choose) if you find problems.
  - See [docs](https://sq.io/docs/drivers/clickhouse/) for usage.
  - Note that the docs are still WIP, see the [ClickHouse README.md](drivers/clickhouse/README.md)
    for additional info.
  - Kudos to [@drluckyspin](https://github.com/drluckyspin) for the ClickHouse work.

## [v0.49.0] - 2026-02-14

### Changed

- [#470]: Previously, the `--src.schema=[CATALOG.]SCHEMA` flag did not allow the schema or catalog
  name to begin with a digit. This is now permitted. Kudos to
  [@majiayu000](https://github.com/majiayu000).

  ```shell
  # Inspect schema "123schema" via the @pg1 source
  $ sq inspect @pg1 --src.schema=123schema

  # Inspect schema "789schema" in catalog "456catalog" via the @pg1 source
  $ sq inspect @pg1 --src.schema=456catalog.789schema
  ```

- [#542]: Upgrade codebase to Go 1.26.

## [v0.48.12] - 2026-01-30

🫡: This patch release addresses issues reported by [@Dialga](https://github.com/Dialga).

### Fixed

- [#532]: [`sq sql`](https://sq.io/docs/cmd/sql) now uses the [`usql`](https://github.com/xo/usql)
  lib for SQL input mode determination (does the SQL input execute a query or a statement?)
  replacing the custom implementation introduced in `v0.48.11`. The `usql` impl is battle-tested:
  there's no point reinventing that wheel.

### Changed

- [#531]: Several changes to `sq` version handling.
  - [`sq version`](https://sq.io/docs/cmd/version) now returns faster by reducing the update-check
    timeout from 2s to 500ms. Additionally, the version check now uses the official
    [homebrew-core formula][homebrew-core-formula] instead of the [legacy tap][legacy-tap-formula].
    There's still future work to be done here to make it possible to configure or disable this
    update-check behavior.
  - Relatedly, `sq` now warns instead of erroring when the config file's `config.version` is newer
    than the `sq` build version. This allows users to downgrade to older `sq` versions for testing
    or debugging, at the small risk of config schema incompatibilities (which will likely error
    out). There's future work to be done to improve how `sq` stamps the config schema version in
    `sq.yml` (currently it uses the build version rather than tracking actual config schema
    changes).

## [v0.48.11] - 2026-01-18

### Fixed

- [#502]: [`sq sql`](https://sq.io/docs/cmd/sql) now properly executes single SQL statements
  (`INSERT`, `UPDATE`, `DROP`, etc.) instead of incorrectly running them as queries.
  - This fixes broken behavior with strict database drivers and ensures affected row counts are
    correctly reported. Note that `sq sql` is designed to accept only a single SQL statement/query
    in the SQL input string; behavior is undefined for multiple statements in the input.
  - Thanks to [@drluckyspin](https://github.com/drluckyspin) for the fix.

- [#520]: [`sq add`](https://sq.io/docs/cmd/add) and [`sq ls`](https://sq.io/docs/cmd/ls)
  erroneously printed source password for SQL Server URLs in some circumstances.

- [#469]: Column widths were too wide when using `--no-header` flag. Header text is now excluded
  from column width calculation when headers are disabled. Thanks to
  [@majiayu000](https://github.com/majiayu000) for the fix.

## [v0.48.10] - 2025-12-28

### Fixed

- [#506]: Fixed two XLSX-related issues (sadly, both are regression fixes):
  - **Stdin detection**: Fixed type detection failing for XLSX files created by various tools (e.g.,
    the [`excelize`](https://github.com/qax-os/excelize) library). These files have varying internal
    ZIP structures that the previous detection couldn't handle. Detection now scans ZIP local file
    headers instead of relying on fragile magic number heuristics.
  - **Output colorization**: Fixed XLSX binary output ([`--xlsx`](https://sq.io/docs/output#xlsx))
    being corrupted when written to `stdout`. The colorization decorator was modifying the binary
    data. XLSX format now bypasses colorization, like [`--raw`](https://sq.io/docs/output#raw)
    output already does.

### Changed

- [#504]: Updated `golangci-lint` to `v2.7.2`, along with Go dependencies and GitHub Actions
  workflow versions. Other tool versions have been updated too.

  Note that Go tool dependencies are now located in the [`tools/`](./tools) directory, each with its
  own `go.mod`. Tools are invoked via `go tool -modfile`, e.g.
  `go tool -modfile=tools/golangci-lint/go.mod golangci-lint`. See the [Makefile](Makefile) and
  [`tools/README.md`](./tools/README.md) for more detail.

## [v0.48.5] - 2025-01-19

### Fixed

- [#446]: A [`bufio.ErrTooLong`](https://pkg.go.dev/bufio#ErrTooLong) was being returned by
  [`bufio.Scanner`](https://pkg.go.dev/bufio#Scanner), when splitting lines from input that was too
  long (larger than [`bufio.MaxScanTokenSize`](https://pkg.go.dev/bufio#MaxScanTokenSize), i.e.
  `64KB`). This meant that `sq` wasn't able to parse large JSON files, amongst other problems. The
  maximum buffer size is now configurable via the new
  [`tuning.scan-buffer-limit`](https://sq.io/docs/config/#tuningscan-buffer-limit) option. Note that
  the buffer will start small and grow as needed, up to the limit.

  ```plaintext
  $ sq config set tuning.scan-buffer-limit 64MB   # or 1024B, 64KB, 1GB, etc.
  ```

  A more useful error message is also now returned when the buffer limit is exceeded (the error
  suggests adjusting `tuning.scan-buffer-limit`).

### Changed

- Renamed config option `tuning.buffer-mem-limit` to
  [`tuning.buffer-spill-limit`](https://sq.io/docs/config/#tuningbuffer-spill-limit). The new name
  better reflects the purpose of the option.

## [v0.48.4] - 2024-11-24

### Changed

- Updated Go dependencies (was failing some security vulnerability scans).

## [v0.48.3] - 2024-03-11

Small bugfix release.

### Fixed

- [#415]: The JSON ingester could fail due to a bug when a JSON blob landed on the edge of a buffer.
- The JSON ingester wasn't able to handle the case where a
  post-[sampling](https://sq.io/docs/config#ingestsample-size) JSON field had a different kind from
  the kind determined by the sampling process. For example, let's say the sample size was 1000, and
  the field `zip` was determined to be of kind `int`, because values 0-1000 were all parseable as
  integers. But then the 1001st value was `BX123`, which obviously is not an integer. `sq` will now
  see the non-integer value, and alter the ingest DB schema to a compatible kind, e.g. `text`. This
  flexibility is powerful, but it does come at the cost of slower ingest speed. But that's a topic
  for another release.

## [v0.48.1] - 2024-03-07

This release features significant improvements to [`sq diff`](https://sq.io/docs/diff).

### Added

- Previously `sq diff --data` diffed every row, which could get crazy with a large table. Now the
  command stops after N differences, where N is controlled by the `--stop` (`-n`) flag, or the new
  config option [`diff.stop`](https://sq.io/docs/config#diffstop). The default stop-after value is
  `3`; set to `0` to show all differences.

  ```shell
  # Stop on first difference
  $ sq diff @prod.actor @staging.actor --data --stop 1

  # Stop after 5 differences, using the -n shorthand flag
  $ sq diff @prod.actor @staging.actor --data -n5
  ```

- [#353]: The performance of `sq diff` has been significantly improved. There's still more to do.

- Previously, `sq diff --data` compared the rendered (text) representation of each value. This could
  lead to inaccurate results, for example with two timestamp values in different time zones, but the
  text rendering omitted the time zone. Now, `sq diff --data` compares the raw values, not the
  rendered text. Note in particular with time values that both time and location components are
  compared.

- `sq` can now handle a SQLite DB on `stdin`. This is useful for testing, or for working with SQLite
  DBs in a pipeline.

  ```shell
  $ cat sakila.db | sq '.actor | .first_name, .last_name'
  ```

  It's also surprisingly handy in daily life, because there are sneaky SQLite DBs all around us.
  Let's see how many text messages I've sent and received over the years:

  ```shell
  $ cat ~/Library/Messages/chat.db | sq '.message | count'
  count
  215439
  ```

  I'm sure that number makes me an amateur with these millenials 👴🏻.

  > Note that you'll need to enable macOS
  > [Full Disk Access](https://spin.atomicobject.com/search-imessage-sql/) to read the `chat.db`
  > file.

- `sq` now allows you to use `true` and `false` literals in queries. Which, in hindsight, does seem
  like a bit of an oversight 😳. (Although previously you could usually get away with using `1` and
  `0`).

  ```shell
  $ sq '.people | where(.is_alive == false)'
  name        is_alive
  Kubla Khan  false

  $ sq '.people | where(.is_alive == true)'
  name         is_alive
  Kaiser Soze  true
  ```

### Changed

- ☢️ Previously, `sq diff` only exited non-zero on an error. Now, `sq diff` exits `0` when no
  differences, exits `1` if differences are found, and exits `2` on any error. This aligns with the
  behavior of [GNU diff](https://www.gnu.org/software/diffutils/manual/):

  ```text
  Exit status is 0 if inputs are the same, 1 if different, 2 if trouble.
  ```

- Minor fiddling with the color scheme for some command output.

## [v0.47.4] - 2024-02-09

Patch release with changes to flags. See the earlier
[`v0.47.0`](https://github.com/neilotoole/sq/releases/tag/v0.47.0) release for recent headline
features.

### Added

- By default, `sq` prints source locations with the password redacted. This is a sensible default,
  but there are legitimate reasons to access the unredacted connection string. Thus a new global
  flag `--no-redact` (and a corresponding [`redact`](https://sq.io/docs/config#redact) config
  option).

  ```shell
  # Default behavior: password is redacted
  $ sq src -v
  @sakila/pg12  postgres  postgres://sakila:xxxxx@192.168.50.132/sakila

  # Unredacted
  $ sq src -v --no-redact
  @sakila/pg12  postgres  postgres://sakila:p_ssW0rd@192.168.50.132/sakila
  ```

- Previously, if an error occurred when [`verbose`](https://sq.io/docs/config#verbose) was true, and
  [`error.format`](https://sq.io/docs/config#errorformat) was `text`, `sq` would print a stack trace
  to `stderr`. This was poor default behavior, flooding the user terminal, so the default is now no
  stack trace. To restore the previous behavior, use the new `-E` (`--error.stack`) flag, or set the
  [`error.stack`](https://sq.io/docs/config#errorstack) config option.

### Changed

- The [`--src.schema`](https://sq.io/docs/source#source-override) flag (as used in
  [`sq inspect`](https://sq.io/docs/cmd/inspect), [`sq sql`](https://sq.io/docs/cmd/sql), and the
  root [`sq`](https://sq.io/docs/cmd/sq#override-active-schema) cmd) now accepts
  `--src.schema=CATALOG.`. Note the `.` suffix on `CATALOG.`. This is in addition to the existing
  allowed forms `SCHEMA` and `CATALOG.SCHEMA`. This new `CATALOG.` form is effectively equivalent to
  `CATALOG.CURRENT_SCHEMA`.

  ```shell
  # Inspect using the default schema in the "sales" catalog
  $ sq inspect --src.schema=sales.
  ```

- The [`--src.schema`](https://sq.io/docs/source#source-override) flag is now validated. Previously,
  if you provided a non-existing catalog or schema value, `sq` would silently ignore it and use the
  defaults. This could mislead the user into thinking that they were getting valid results from the
  non-existent catalog or schema. Now an error is returned.

## [v0.47.3] - 2024-02-03

Minor bug fix release. See the earlier
[`v0.47.0`](https://github.com/neilotoole/sq/releases/tag/v0.47.0) release for recent headline
features.

### Fixed

- Shell completion for `bash` only worked for top-level commands, not for subcommands, flags, args,
  etc. This bug was due to an unnoticed behavior change in an imported library 🤦‍♂️. It's now fixed,
  and tests have been added.

### Changed

- Shell completion now initially suggests only sources within the
  [active group](https://sq.io/docs/source#groups). Previously, all sources were suggested,
  potentially flooding the user with irrelevant suggestions. However, if the user continues to input
  a source handle that is outside the active group, completion will suggest all matching sources.
  This behavior is controlled via the new config option
  [`shell-completion.group-filter`](https://sq.io/docs/config#shell-completiongroup-filter).

## [v0.47.2] - 2024-01-29

Yet another morning-after-the-big-release issue, a nasty little one this time. See the earlier
[`v0.47.0`](https://github.com/neilotoole/sq/releases/tag/v0.47.0) release for recent headline
features.

### Fixed

- `sq` was failing to write config when there was no pre-existing config file. This was due to a bug
  in the newly-introduced (as of `v0.47.0`) config locking mechanism. Fixed.

## [v0.47.1] - 2024-01-29

This is a tiny bugfix release for a runtime issue on some Linux distros. See the previous
[`v0.47.0`](https://github.com/neilotoole/sq/releases/tag/v0.47.0) release for recent headline
features.

### Fixed

- `sq`
  [panicked](https://github.com/neilotoole/sq/actions/runs/7701355729/job/20987599862#step:3:383) on
  some Linux distros that don't include timezone data (`tzdata`). It's now explicitly
  [imported](https://wawand.co/blog/posts/go-timezonedata-go115/).

## [v0.47.0] - 2024-01-29

This is a significant release, focused on improving i/o, responsiveness, and performance. The
headline features are [caching](https://sq.io/docs/source#cache) of
[ingested](https://sq.io/docs/source#ingest) data for
[document sources](https://sq.io/docs/source#document-source) such as CSV or Excel, and
[download](https://sq.io/docs/source#download) caching for remote document sources. There are a lot
of under-the-hood changes, so please
[open an issue](https://github.com/neilotoole/sq/issues/new/choose) if you encounter any weirdness.

### Added

- Long-running operations (such as data [ingestion](https://sq.io/docs/source#ingest), or file
  [download](https://sq.io/docs/source#download)) now result in a progress bar being displayed.
  Display of the progress bar is controlled by the new config options
  [`progress`](https://sq.io/docs/config#progress) and
  [`progress.delay`](https://sq.io/docs/config#progressdelay). You can also use the `--no-progress`
  flag to disable the progress bar.
  - 👉 The progress bar is rendered on `stderr` and is always zapped from the terminal when command
    output begins. It won't corrupt the output.
- [#307]: Ingested [document sources](https://sq.io/docs/source#document-source) (such as
  [CSV](https://sq.io/docs/drivers/csv) or [Excel](https://sq.io/docs/drivers/xlsx)) now make use of
  an [ingest](https://sq.io/docs/source#ingest) cache DB. Previously, ingestion of document source
  data occurred on each `sq` command. It is now a one-time cost; subsequent use of the document
  source utilizes the cache DB. Until, that is, the source document changes: then the ingest cache
  DB is invalidated and ingested again. This is a significantly improved experience for large
  document sources.
- There are several new commands to interact with the cache (although you shouldn't need to):
  - [`sq cache enable`](https://sq.io/docs/cmd/cache-enable) and
    [`sq cache disable`](https://sq.io/docs/cmd/cache-disable) control cache usage. You can also
    instead use the new [`ingest.cache`](https://sq.io/docs/config#ingestcache) config option.
  - [`sq cache clear`](https://sq.io/docs/cmd/cache-clear) clears the cache.
  - [`sq cache location`](https://sq.io/docs/cmd/cache-location) prints the cache location on disk.
  - [`sq cache stat`](https://sq.io/docs/cmd/cache-stat) shows stats about the cache.
  - [`sq cache tree`](https://sq.io/docs/cmd/cache-location) shows a tree view of the cache.
- [#24]: The [download](https://sq.io/docs/source#download) mechanism for remote document sources
  (e.g. a CSV file at [`https://sq.io/testdata/actor.csv`](https://sq.io/testdata/actor.csv)) has
  been completely overhauled. Previously, `sq` would re-download the remote file on every command.
  Now, the remote file is downloaded and [cached](https://sq.io/docs/source#cache) locally.
  Subsequent `sq` invocations check for staleness of the cached download, and re-download if
  necessary.
- As part of the download revamp, new config options have been introduced:
  - [`http.request.timeout`](https://sq.io/docs/config#httprequesttimeout) is the timeout for the
    initial response from the server, and
    [`http.response.timeout`](https://sq.io/docs/config#httpresponsetimeout) is the timeout for
    reading the entire response body. We separate these two timeouts because it's possible that the
    server responds quickly, but then for a large file, the download takes too long.
  - [`https.insecure-skip-verify`](https://sq.io/docs/config#httpsinsecure-skip-verify) controls
    whether HTTPS connections verify the server's certificate. This is useful for remote files
    served with a self-signed certificate.
  - [`download.cache`](https://sq.io/docs/config#downloadcache) controls whether remote files are
    cached locally.
  - [`download.refresh.ok-on-err`](https://sq.io/docs/config#downloadrefreshok-on-err) controls
    whether `sq` should continue with a stale cached download if an error occurred while trying to
    refresh the download. This is a sort of "Airplane Mode" for remote document sources: `sq`
    continues with the cached download when the network is unavailable.
- There are two more new config options introduced as part of the above work.
  - [`cache.lock.timeout`](https://sq.io/docs/config#cachelocktimeout) controls the time that `sq`
    will wait for a lock on the cache DB. The cache lock is introduced for when you have multiple
    `sq` commands running concurrently, and you want to avoid them stepping on each other.
  - Similarly, [`config.lock.timeout`](https://sq.io/docs/config#configlocktimeout) controls the
    timeout for acquiring the (newly-introduced) lock on `sq`'s config file. This helps prevent
    issues with multiple `sq` processes mutating the config concurrently.
- `sq`'s own [logs](https://sq.io/docs/config#logging) previously outputted in JSON format. Now
  there's a new [`log.format`](https://sq.io/docs/config#logformat) config option that permits
  setting the log format to `json` or `text`. The `text` format is more human-friendly, and is now
  the default.

### Changed

- Ingestion performance for [`json`](https://sq.io/docs/drivers/json#json) and
  [`jsonl`](https://sq.io/docs/drivers/json#jsonl) sources has been significantly improved.

### Fixed

- Opening a DB connection now correctly honors
  [`conn.open-timeout`](https://sq.io/docs/config#connopen-timeout).

## [v0.46.1] - 2023-12-06

### Fixed

- `sq` sometimes failed to read from stdin if piped input was slow to arrive. This is now fixed.

## [v0.46.0] - 2023-11-22

### Added

- [#338]: While `sq` has had [`group_by`](https://sq.io/docs/query#group_by) for some time, somehow
  the [`having`](https://sq.io/docs/query#having) mechanism was never implemented. That's fixed.

  ```shell
  $ sq '.payment | .customer_id, sum(.amount) | group_by(.customer_id) | having(sum(.amount) > 200)'
  customer_id  sum(.amount)
  526          221.55
  148          216.54
  ```

- [#340]: The [`group_by`](https://sq.io/docs/query#group_by) function now has a synonym `gb`, and
  [`order_by`](https://sq.io/docs/query#order_by) now has synonym `ob`. These synonyms are
  experimental 🧪. The motivation is to reduce typing, especially the underscore (`_`) in both
  function names, but it's not clear that the loss of clarity is worth it. Maybe synonyms `group`
  and `order` might be better? Feedback welcome.

  ```shell
  # Previously
  $ sq '.payment | .customer_id, sum(.amount) | group_by(.customer_id) | order_by(.customer_id)'

  # Now
  $ sq '.payment | .customer_id, sum(.amount) | gb(.customer_id) | ob(.customer_id)'
  ```

- [#340]: [`sq inspect`](https://sq.io/docs/cmd/inspect): added flag shorthand `-C` for `--catalogs`
  and `-S` for `--schemata`. These were the only `inspect` flags without shorthand.

## [v0.45.0] - 2023-11-21

### Changed

- [#335]: Previously, `sq` didn't handle decimal values correctly. It basically shoved a decimal
  value into a `float` or `string` and hoped for the best.
  [As is known](https://medium.com/@mayuribudake999/difference-between-decimal-and-float-eede050f6c9a),
  floats are imprecise, and so we saw
  [unwanted behavior](https://github.com/neilotoole/sq/actions/runs/6932116521/job/18855333269#step:6:2345),
  e.g.

  ```shell
  db_type_test.go:194:
        Error Trace:	D:/a/sq/sq/drivers/sqlite3/db_type_test.go:194
        Error:      	Not equal:
                      expected: "77.77"
                      actual  : "77.77000000000001"
  ```

  Now, `sq` uses a dedicated [`Decimal`](https://github.com/shopspring/decimal) type end-to-end. No
  precision is lost, and at the output end, the value is rendered with the correct precision.

  There is a [proposal](https://github.com/golang/go/issues/30870) to add decimal support to the Go
  [`database/sql`](https://pkg.go.dev/database/sql) package. If that happens, `sq` will happily
  switch to that mechanism.
  - 👉 A side effect of decimal support is that some output formats may now render decimal values
    differently (i.e. correctly). In particular, Excel output should now render decimals as a number
    (as opposed to a string), and with the precision defined in the database. Previously, a database
    `NUMERIC(10,5)` value might have been rendered as `100.00`, but will now accurately render
    `100.00000`.

## [v0.44.0] - 2023-11-20

### Added

- New [SLQ](https://sq.io/docs/concepts#slq) function [`rownum()`](https://sq.io/docs/query#rownum)
  that returns the one-indexed row number of the current record.

  ```shell
  $ sq '.actor | rownum(), .actor_id, .first_name | order_by(.first_name)'
  rownum()  actor_id  first_name
  1         71        ADAM
  2         132       ADAM
  3         165       AL
  ```

- [`sq inspect`](https://sq.io/docs/inspect) has two new flags:
  - [`--schemata`](https://sq.io/docs/inspect#schemata): list the source's schemas

    ```shell
    $ sq inspect @sakila/pg12 --schemata -y
    - schema: information_schema
      catalog: sakila
      owner: sakila
    - schema: public
      catalog: sakila
      owner: sakila
      active: true
    ```

  - [`--catalogs`](https://sq.io/docs/inspect#catalogs): list the source's catalogs

    ```shell
    $ sq inspect @sakila/pg12 --catalogs
    CATALOG
    postgres
    sakila
    ```

### Fixed

- [`sq version`](https://sq.io/docs/cmd/version) now honors option
  [`format.datetime`](https://sq.io/docs/config#formatdatetime) when outputting build timestamp.
- Fixed a fairly nasty bug that prevented correct rendering of SLQ functions nested inside an
  expression.

### Changed

- The `--exec` and `--query` flags for [`sq sql`](https://sq.io/docs/cmd/sql) were removed in the
  preceding release ([v0.43.1]). That was probably a bit hasty, especially because it's possible
  those flags _could_ be reintroduced when the _query vs exec_ situation is figured out. So, those
  two flags are now restored, in that their use won't cause an error, but they've been hidden from
  command help, and remain no-op.

## [v0.43.1] - 2023-11-19

### Added

- Related to [#270], the output of [`sq inspect`](https://sq.io/docs/inspect) now includes the
  source's catalog (in JSON and YAML output formats).

### Fixed

- MySQL driver didn't populate all expected values for
  [`sq inspect --overview`](https://sq.io/docs/inspect#source-overview).

### Changed

- ☢️ Removed unused `--exec` and `--query` flags from [`sq sql`](https://sq.io/docs/cmd/sql)
  command.

## [v0.43.0] - 2023-11-18

### Added

- [#270]: Flag [`--src.schema`](https://sq.io/docs/cmd/sq/#override-active-schema) permits switching
  the source's schema (and catalog) for the duration of the command. The flag is supported for the
  [`sq`](https://sq.io/docs/cmd/sq#override-active-schema),
  [`sql`](https://sq.io/docs/cmd/sql/#active-source--schema) and
  [`inspect`](https://sq.io/docs/inspect#override-active-schema) commands.
- New SLQ functions [`catalog()`](https://sq.io/docs/query#catalog) and
  [`schema()`](https://sq.io/docs/query#schema) return the catalog and schema of the DB connection.
- The SLQ [`unique`](https://sq.io/docs/query#unique) function now has a synonym `uniq`.

### Changed

- `sq src --text` now outputs only the handle of the active source. Previously it also printed the
  driver type and short location. Instead use `sq src --text --verbose` to see those details.

## [v0.42.1] - 2023-09-10

### Fixed

- [#308]: Fix to allow build on
  [32-bit systems](https://github.com/void-linux/void-packages/pull/45023). Thanks
  [@icp](https://github.com/icp1994).

## [v0.42.0] - 2023-08-22

### Added

- 🐥 [#279]: The SQLite [driver](https://sq.io/docs/drivers/sqlite) now has initial support for
  several SQLite [extensions](https://sq.io/docs/drivers/sqlite#extensions) baked in, including
  [Virtual Table](https://www.sqlite.org/vtab.html) and [FTS5](https://www.sqlite.org/fts5.html).
  Note that this is an early access release of extensions support. Please
  [open an issue](https://github.com/neilotoole/sq/issues/new/choose) if you discover something bad.

## [v0.41.1] - 2023-08-20

### Fixed

- `sq version` was missing a newline in its output.

## [v0.41.0] - 2023-08-20

This release is heavily focused on improvements to Microsoft Excel support. The underlying Excel
library has been changed from [`tealeg/xlsx`](https://github.com/tealeg/xlsx) to
[`qax-os/excelize`](https://github.com/qax-os/excelize), largely because `tealeg/xlsx` is no longer
actively maintained. Thus, both the [XLSX output writer](https://sq.io/docs/output/#xlsx) and the
[XLSX driver](https://sq.io/docs/drivers/xlsx) have been rewritten. There should be some performance
improvements, but it's also possible that the rewrite introduced bugs. If you discover anything
strange, please [open an issue](https://github.com/neilotoole/sq/issues/new/choose).

### Added

- [#99]: The [CSV](https://sq.io/docs/drivers/csv) and [XLSX](https://sq.io/docs/drivers/xlsx)
  drivers can now handle duplicate header column names in the ingest data. For example, given a CSV
  file:

  ```csv
  actor_id,first_name,actor_id
  1,PENELOPE,1
  2,NICK,2
  ```

  The columns will be renamed to:

  ```csv
  actor_id,first_name,actor_id_1
  ```

  The renaming behavior is controlled by a new option
  [`ingest.column.rename`](https://sq.io/docs/config#ingestcolumnrename) This new option is
  effectively the ingest counterpart of the existing output option
  [`result.column.rename`](https://sq.io/docs/config#resultcolumnrename).

- [#191]: The [XLSX](https://sq.io/docs/drivers/xlsx) driver now
  [detects](https://sq.io/docs/drivers/xlsx#header-row) header rows, like the CSV driver already
  does. Thus, you now typically don't need to specify the `--ingest.header` flag for Excel files.
  However, the option remains available in case `sq` can't figure it out for a particular file.

- The Excel writer has three new config options for controlling date/time output. Note that these
  format strings are distinct from [`format.datetime`](https://sq.io/docs/config#formatdatetime) and
  friends, because Excel has its own format string mechanism.
  - [`format.excel.datetime`](https://sq.io/docs/config#formatexceldatetime): Controls datetime
    format, e.g. `2023-08-03 16:07:01`.
  - [`format.excel.date`](https://sq.io/docs/config#formatexceldatetime): Controls date-only format,
    e.g. `2023-08-03`.
  - [`format.excel.time`](https://sq.io/docs/config#formatexceldatetime): Controls time-only format,
    e.g. `4:07 pm`.

- The ingest [kind detectors](https://sq.io/docs/detect#kinds) (e.g. for `CSV` or `XLSX`) now detect
  more [date & time formats](https://sq.io/docs/detect#datetime-formats) as `kind.Datetime`,
  `kind.Date`, and `kind.Time`.

- If an error occurs when the output format is `text`, a stack trace is printed to `stderr` when the
  command is executed with `--verbose` (`-v`).

- There's a new option [`error.format`](https://sq.io/docs/config#errorformat) that controls error
  output format independent of the main [`format`](https://sq.io/docs/config#format) option . The
  `error.format` value must be one of `text` or `json`.

### Changed

- ☢️ The default Excel date format has changed. Previously the format was `11/9/89`, and now it is
  `1989-11-09`. The same applies to datetimes, e.g. `11/9/1989  00:00:00` becomes
  `1989-11-09 00:00`.

  This change is made to reduce ambiguity and confusion. `sq` uses a
  [library](https://github.com/qax-os/excelize) to interact with Excel files, and it seems that the
  library chooses a particular format by default (`11/9/89`). There are several paths we could take
  here:

  1. Interrogate the OS, and use the OS locale date format.
  2. Stick with the library default `11/9/89`.
  3. Pick a default other than `11/9/89`.

  We pick the third option. The first option (locale-dependent) is excluded because, as a general
  rule, we want `sq` to produce the same output regardless of locale/system settings. We exclude the
  second option because month/day confuses most of the world. Thus, we're left with picking a
  default, and `1989-11-09` is the format used in
  [RFC3339](https://datatracker.ietf.org/doc/html/rfc3339) and friends.

  Whether this is the correct (standard?) approach is still unclear, and feedback is welcome.
  However, the user can make use of the new config options
  ([`format.excel.datetime`](https://sq.io/docs/config#formatexceldatetime) etc.) to customize the
  format as they see fit.

- The XLSX writer now outputs header rows in **bold text**.

- ☢️ The XLSX writer now outputs blob (`bytes`) cell data as a base64-encoded string, instead of raw
  bytes.

### Fixed

- Fixed bug where source-specific config wasn't being propagated.

## [v0.40.0] - 2023-07-03

This release features a complete overhaul of the [`join`](https://sq.io/docs/query#joins) mechanism.

### Added

- [#277]: A table selector can now have an alias. This in and of itself is not particularly useful,
  but it's a building block for [multiple joins](https://github.com/neilotoole/sq/issues/12).

  ```shell
  $ sq '@sakila | .actor:a | .a.first_name'
  ```

- New option `result.column.rename` that exposes a template used to rename result set column names
  before display. The primary use case is to de-duplicate columns names on a
  `SELECT * FROM tbl1 JOIN tbl2`, where `tbl1` and `tbl2` have clashing column names
  ([docs](https://sq.io/docs/config#resultcolumnrename)).

- [#157]: Previously only `join` (`INNER JOIN`) was available: now the rest of the join types such
  as `left_outer_join`, `cross_join`, etc. are implemented
  ([docs](https://sq.io/docs/query#join-types)).

### Changed

- ☢️ [#12]: The table [join](https://sq.io/docs/query#joins) mechanism has been completely
  overhauled. Now there's support for multiple joins. See [docs](https://sq.io/docs/query#joins).

  ```shell
  # Previously, only a single join was possible
  $ sq '.actor, .film_actor | join(.actor_id)'

  # Now, an arbitrary number of joins
  $ sq '.actor | join(.film_actor, .actor_id) | join(.film, .film_id)'
  ```

- ☢️ The alias for `--jsonl` (JSON Lines) has been changed to `-J`.

### Fixed

- Config options weren't being propagated correctly to all parts of the code.

## [v0.39.1] - 2023-06-22

### Fixed

- Bug with `sq version` output on Windows.

## [v0.39.0] - 2023-06-22

### Added

- [#263]: `sq version` now supports `--yaml` output.
- [#263]: `sq version` now outputs host OS details with `--verbose`, `--json` and `--yaml` flags.
  The motivation behind this is bug submission: we want to know which OS/arch the user is on. E.g.
  for `sq version -j`:

```json
{
  "version": "v0.38.1",
  "commit": "eedc11ec46d1f0e78628158cc6fd58850601d701",
  "timestamp": "2023-06-21T11:41:34Z",
  "latest_version": "v0.39.0",
  "host": {
    "platform": "darwin",
    "arch": "arm64",
    "kernel": "Darwin",
    "kernel_version": "22.5.0",
    "variant": "macOS",
    "variant_version": "13.4"
  }
}
```

- [#263]: The output of `sq inspect` and `sq inspect -v` has been refactored significantly, and
  should now be easier to work with ([docs](https://sq.io/docs/inspect)).

## [v0.38.1] - 2023-06-19

### Fixed

- [#261]: The JSON writer (`--json`) could get deadlocked when a record contained a large amount of
  data, triggering an internal `Flush()` (which is mutex-guarded) from within the mutex-guarded
  `WriteRecords()` method.

## [v0.38.0] - 2023-06-18

This release has significant improvements (and breaking changes) to SLQ (`sq`'s query language).

### Changed

- ☢️ [#254]: The formerly-implicit "WHERE" mechanism now requires an explicit `where()` function.
  This, alas, is a fairly big breaking change. But it's necessary to remove an ambiguity roadblock.
  See discussion in the [issue](https://github.com/neilotoole/sq/issues/254).

  ```shell
  # Previously
  $ sq '.actor | .actor_id <= 2'

  # Now
  $ sq '.actor | where(.actor_id <= 2)'
  ```

- [#256]: Column-only queries are now possible. This has the neat side effect that `sq` can now be
  used as a calculator.

  ```shell
  $ sq 1+2
  1+2
  3
  ```

  You may want to use `--no-header` (`-H`) when using `sq` as a calculator.

  ```shell
  $ sq -H 1+2
  3
  $ sq -H '(1+2)*3'
  9
  ```

### Fixed

- Literals can now be selected ([docs](https://sq.io/docs/query#select-literal)).

  ```shell
  $ sq '.actor | .first_name, "X":middle_name, .last_name | .[0:2]'
  first_name  middle_name  last_name
  PENELOPE    X            GUINESS
  NICK        X            WAHLBERG
  ```

- Lots of expressions that previously failed badly, now work.

  ```shell
  $ sq '.actor | .first_name, (1+2):addition | .[0:2]'
  first_name  addition
  PENELOPE    3
  NICK        3
  ```

- [#258]: Column aliases can now be arbitrary strings, instead of only a valid identifier.

  ```shell
  # Previously only valid identifier allowed
  $ sq '.actor | .first_name:given_name | .[0:2]'
  given_name
  PENELOPE
  NICK

  # Now, any arbitrary string can be used
  $ sq '.actor | .first_name:"Given Name" | .[0:2]'
  Given Name
  PENELOPE
  NICK
  ```

## [v0.37.1] - 2023-06-15

### Fixed

- [#252]: Handle `*uint64` returned from DB.

## [v0.37.0] - 2023-06-13

### Added

- [#244]: Shell completion for `sq add LOCATION`. See
  [docs](https://sq.io/docs/source#location-completion).

## [v0.36.2] - 2023-05-27

### Changed

- ☢️ [Proprietary database functions](https://sq.io/docs/query#proprietary-functions) are now
  invoked by prefixing the function name with an underscore. For example:

  ```shell
  # mysql "date_format" func
  $ sq '@sakila/mysql | .payment | _date_format(.payment_date, "%m")'

  # Postgres "date_trunc" func
  $ sq '@sakila/postgres | .payment | _date_trunc("month", .payment_date)'
  ```

## [v0.36.1] - 2023-05-26

### Fixed

- `sq diff`: Renamed `--count` flag to `--counts` as intended.

## [v0.36.0] - 2023-05-25

The major feature is the long-gestating [`sq diff`](https://sq.io/docs/diff).

### Added

- [#229]: `sq diff` compares two sources, or tables.
- `sq inspect --dbprops` is a new mode that returns only the DB properties. Relatedly, the
  properties mechanism is now implemented for all four supported DB types (previously, it was only
  implemented for Postgres and MySQL).
- [CSV](https://sq.io/docs/output#csv-tsv) format now colorizes output.

### Changed

- `sq inspect -v` previously returned DB properties in a field named `db_variables`. This field has
  been renamed to `db_properties`. The renaming reflects the fact that some of those properties
  aren't really variables in the sense that they can be modified (e.g. DB server version or such).
- The structure of the former `db_variables` (now `db_properties`) field has changed. Previously it
  was an array of `{"name": "XX", "value": "YY"}` values, but now is a map, where the keys are
  strings, and the values can be either a scalar (`bool`, `int`, `string`, etc.), or a nested value
  such as an array or map. This change is made because some databases (e.g. SQLite) feature complex
  data in some property values.
- CSV format now renders byte sequences as `[777 bytes]` instead of dumping the raw bytes.
- ☢️ TSV format (`--tsv`) no longer has a shorthand form `-T`. Apparently that shorthand wasn't used
  much, and `-T` is needed elsewhere.
- ☢️ Likewise, `--xml` no longer has shorthand `-X`. And `--markdown` has lost alias `--md`.
- In addition to the format flags `--text`, `--json`, etc., there is now a `--format=FORMAT` flag,
  e.g. `--format=json`. This will allow `sq` to continue to expand the number of output formats,
  without needing to have a dedicated flag for each format.

### Fixed

- `sq config edit @source` was failing to save any edits.

## [v0.35.0] - 2023-05-10

### Added

- [#8]: Results can now be output in [YAML](https://sq.io/docs/output#yaml).

### Fixed

- `sq config get OPT --text` now prints only the value, not `KEY VALUE`. If you want to see key and
  value, consider using `--yaml`, or `--text --verbose`.

## [v0.34.2] - 2023-05-08

### Fixed

- Both `--markdown` and the alias `--md` are now supported.

## [v0.34.1] - 2023-05-07

### Fixed

- Fixed a minor issue where `sq ls -jv` and `sq ls -yv` produced no output if config contained no
  explicitly set options.

## [v0.34.0] - 2023-05-07

This release significantly overhauls `sq`'s config mechanism ([#199]). For an overview, see the new
[config docs](https://sq.io/docs/config).

Alas, this release has several minor breaking changes ☢️.

### Added

- `sq config ls` shows config.
- `sq config get` gets individual config option.
- `sq config set` sets config values.
- `sq config edit` edits config.
  - Editor can be specified via `$EDITOR` or `$SQ_EDITOR`.
- `sq config location` prints the location of the config dir.
- `--config` flag is now honored globally.
- Many more knobs are exposed in config.
- Logging is much more configurable. There are new knobs:

  ```shell
  $ sq config set log true
  $ sq config set log.level INFO
  $ sq config set log.file /var/log/sq.log
  ```

  There are also equivalent flags (`--log`, `--log.file` and `--log.level`) and envars (`SQ_LOG`,
  `SQ_LOG_FILE` and `SQ_LOG_LEVEL`).
- Several more commands support YAML output:
  - [`sq group`](https://sq.io/docs/cmd/group)
  - [`sq ls`](https://sq.io/docs/cmd/ls)
  - [`sq mv`](https://sq.io/docs/cmd/mv)
  - [`sq rm`](https://sq.io/docs/cmd/rm)
  - [`sq src`](https://sq.io/docs/cmd/src)

### Changed

- The structure of `sq`'s config file (`sq.yml`) has changed. The config file is automatically
  upgraded when using the new version.
- The default location of the `sq` log file has changed. The new location is platform-dependent. Use
  `sq config get log.file -v` to view the location, or `sq config set log.file /path/to/sq.log` to
  set it.
- ☢️ Envar `SQ_CONFIG` replaces `SQ_CONFIGDIR`.
- ☢️ Envar `SQ_LOG_FILE` replaces `SQ_LOGFILE`.
- ☢️ Format flag `--table` is renamed to `--text`. This is changed because while the output is
  mostly in table format, sometimes it's just plain text. Thus `table` was not quite accurate.
- ☢️ The flag to explicitly specify a driver when piping input to `sq` has been renamed from
  `--driver` to `--ingest.driver`. This change aligns the naming of the ingest options and reduces
  ambiguity.

  ```shell
  # previously
  $ cat mystery.data | sq --driver=csv '.data'

  # now
  $ cat mystery.data | sq --ingest.driver=csv '.data'
  ```

- ☢️ `sq add` no longer has the generic `--opts x=y` mechanism. This flag was ambiguous and
  confusing. Instead, use explicit option flags.

  ```shell
  # previously
  $ sq add ./actor.csv --opts=header=false

  # now
  $ sq add ./actor.csv --ingest.header=false
  ```

- ☢️ The short form of the `sq add --handle` flag has been changed from `-h` to `-n`. While this is
  not ideal, the `-h` shorthand is already in use everywhere else as the short form of `--header`.

  ```shell
  # previously
  $ sq add ./actor.csv -h @actor

  # now
  $ sq add ./actor.csv -n @actor
  ```

- ☢️ The `--pretty` flag has been removed. Its only previous use was with the `json` format, where
  if `--pretty=false` would output the JSON in compact form. To better align with jq, there is now a
  `--compact` / `-c` flag that behaves identically to jq.
- ☢️ Because of the above `--compact` / `-c` flag, the short form of the `--csv` flag is changing
  from `-c` to `-C`. It's an unfortunate situation, but alignment with jq's behavior is an
  overarching principle that justifies the change.

## [v0.33.0] - 2023-04-15

The headline feature is [source groups](https://sq.io/docs/source#groups). This is the biggest
change to the `sq` CLI in some time, and should make working with lots of sources much easier.

### Added

- [#192]: `sq` now has a mechanism to group sources. A source handle can now be scoped. For example,
  instead of `@sakila_prod`, `@sakila_staging`, etc, you can use `@prod/sakila`, `@staging/sakila`.
  Use `sq group prod` to set the active group (which `sq ls` respects). See
  [docs](https://sq.io/docs/source#groups).
- `sq group GROUP` sets the active group to `GROUP`.
- `sq group` returns the active group (default is `/`, the root group).
- `sq ls GROUP` lists the sources in `GROUP`.
- `sq ls --group` (or `sq ls -g`) lists all groups.
- `sq mv` moves/renames sources and groups.

### Changed

- `sq ls` now shows the active item in a distinct color. It no longer adds an asterisk to the active
  item.
- `sq ls` now sorts alphabetically when using `--table` format.
- `sq ls` now shows the sources in the active group only. But note that the default active group is
  `/` (the root group), so the default behavior of `sq ls` is the same as before.
- `sq add hello.csv` will now generate the handle `@hello` instead of `@hello_csv`. On a second
  invocation, it will return `@hello1` instead of `@hello_csv_1`. Why this change? Well, with the
  availability of the source group mechanism, the `_` character in the handle somehow looked ugly.
  And more importantly, `_` is a relative pain to type.
- `sq ping` has changed to support groups. Instead of `sq ping --all`, you can do `sq ping GROUP`,
  e.g. `sq ping /`.

## [v0.32.0] - 2023-04-09

### Added

- [#187]: For `csv` sources, `sq` will now try to auto-detect if the CSV file has a header row or
  not. Previously, this needed to be explicitly specified via an awkward syntax:

  ```shell
  $ sq add ./actor.csv --opts=header=true
  ```

  This change makes working with CSV files significantly lower friction. A command like the below
  now almost always works as expected:

  ```shell
  $ cat ./actor.csv | sq .data
  ```

  Support for Excel/XLSX header detection is in [#191].

### Fixed

- `sq` is now better at detecting the (data) kind of CSV fields. It now more accurately
  distinguishes between `Decimal` and `Int`, and knows how to handle `Datetime`.

- [#189]: `sq` now treats CSV empty fields as `NULL`.

## [v0.31.0] - 2023-03-08

### Added

- [#173]: Predefined variables via `--arg` flag
  ([docs](https://sq.io/docs/query#predefined-variables)):

  ```shell
  $ sq --arg first TOM '.actor | .first_name == $first'
  ```

### Changed

- Use `--md` instead of `--markdown` for outputting Markdown.

### Fixed

- [#185]: `sq inspect` now better handles "too many connections" situations.
- `go.mod`: Moved to `jackc/pgx` `v5`.
- Refactor: switched to [`slog`](https://pkg.go.dev/golang.org/x/exp/slog) logging library.

## [v0.30.0] - 2023-03-27

### Added

- [#164]: Implemented `unique` function ([docs](https://sq.io/docs/query#unique)):

  ```shell
  $ sq '.actor | .first_name | unique'
  ```

  This is equivalent to:

  ```sql
  SELECT DISTINCT first_name FROM actor
  ```

- Implemented `count_unique` function ([docs](https://sq.io/docs/query#count_unique)).

  ```shell
  $ sq '.actor | count_unique(.first_name)'
  ```

### Changed

- The `count` function has been changed ([docs](https://sq.io/docs/query#count))
  - Added no-args version: `.actor | count` equivalent to `SELECT COUNT(*) AS "count" FROM "actor"`.
  - ☢️ The "star" version (`.actor | count(*)`) is no longer supported; use the naked version
    instead.
- Function columns are now named according to the `sq` token, not the SQL token.

  ```shell
  # previous behavior
  $ sq '.actor | max(.actor_id)'
  max("actor_id")
  200

  # now
  $ sq '.actor | max(.actor_id)'
  max(.actor_id)
  200
  ```

## [v0.29.0] - 2023-03-26

### Added

- [#162]: `group_by` now accepts [function arguments](https://sq.io/docs/query#group_by).

### Changed

- Renamed `groupby` to `group_by` to match jq.
- Renamed `orderby` to `order_by` to match jq.

## [v0.28.0] - 2023-03-26

### Added

- [#160]: Use `groupby()` to group results. See [query guide](https://sq.io/docs/query#group_by).

## [v0.27.0] - 2023-03-25

### Added

- [#158]: Use `orderby()` to order results. See [query guide](https://sq.io/docs/query#order_by).

## [v0.26.0] - 2023-03-22

### Added

- [#98]: Whitespace is now allowed in SLQ selector names. You can do
  `@sakila | ."film actor" | ."actor id"`.

### Fixed

- [#155]: `sq inspect` now populates `schema` field in JSON for MySQL, SQLite, and SQL Server
  (Postgres already worked).

## [v0.25.1] - 2023-03-19

### Fixed

- [#153]: Improved formatting of text table with long lines.

## [v0.25.0] - 2023-03-19

### Added

- [#15]: Column Aliases. You can now specify an alias for a column (or column expression such as a
  function). For example: `sq '.actor | .first_name:given_name`, or `sq .actor | count(*):quantity`.
- [#151]: `sq add` now has a `--active` flag, which immediately sets the new source as the active
  source.

## [v0.24.4] - 2023-03-15

### Fixed

- Fixed typos in `sq sql` command help.

## [v0.24.3] - 2023-03-14

### Added

- When a CSV source has explicit column names (via `--opts cols=A,B,C`), `sq` now verifies that the
  CSV data record field count matches the number of explicit columns.

## [v0.24.2] - 2023-03-13

### Fixed

- [#142]: Improved error handling when Postgres `current_schema()` is unavailable.

## [v0.24.1] - 2023-03-11

### Fixed

- [#144]: Handle corrupted config active source.

## [v0.24.0] - 2022-12-31

### Added

- `sq ping` now respects `--json` flag.

### Fixed

- Improved handling of file paths on Windows.

## [v0.23.0] - 2022-12-31

### Added

- `sq ls` now respects `--json` flag.
- `sq rm` now respects `--json` flag.
- `sq add` now respects `--json` flag.\`
- CI pipeline now verifies install packages after publish.

### Changed

- `sq rm` can delete multiple sources.
- `sq rm` doesn't print output unless `--verbose`.
- Redacted snipped is now `xxxxx` instead of `****`, to match stdlib `url.URL.Redacted()`.

### Fixed

- Fixed crash on Fedora systems (needed `--tags=netgo`).

## [v0.21.3] - 2022-12-30

### Added

- `sq version` respects `--json` flag.
- `sq version` respects `--verbose` flag.
- `sq version` shows `latest_version` info when `--verbose` and there's a newer version available.

### Changed

- `sq version` shows less info when `--verbose` is not set.

## [v0.20.0] - 2022-12-29

### Added

- `sq` now generates manpages (and installs them).

## [v0.19.0] - 2022-12-29

### Added

- Installer for [Arch Linux](https://archlinux.org), via
  [Arch User Repository](https://aur.archlinux.org).

## [v0.18.2] - 2022-12-25

### Added

- The build pipeline now produces `.apk` packages for [Alpine Linux](https://www.alpinelinux.org),
  and `install.sh` has been updated accordingly. However, the `.apk` files are not yet published to
  a repository, so it's necessary to run `apk` against the downloaded `.apk` file (`install.sh` does
  this for you).

## [v0.18.0] - 2022-12-24

### Added

- [#95]: `sq add` now has a `--password` (`-p`) flag that prompts the user for the data source
  password, instead of putting it in the location string. It will also read from stdin if there's
  input there.

## [v0.17.0] - 2022-12-23

### Changed

- More or less every `go.mod` dependency has been updated to latest. This includes drivers for
  `sqlite` and `sqlserver`. The driver updates led to some broken things, which have been fixed.

## [v0.16.1] - 2022-12-23

### Fixed

- [#123]: Shell completion is better behaved when a source is offline.

## [v0.16.0] - 2022-12-16

### Added

- `--verbose` flag is now global
- `install.sh` install script.

### Changed

- Improved GH workflow
- `sq inspect` shows less output by default (use `-v` to restore previous behavior)

### Fixed

- `sq inspect` can now deal with Postgres sources that have null values for constraint fields

## [v0.15.11] - 2022-11-06

### Changed

- Yet more changes to GitHub workflow.

## [v0.15.4] - 2021-09-18

### Changed

- Bug fixes

## [v0.15.3] - 2021-03-13

### Changed

- [#91]: MySQL driver options no longer stripped

## [v0.15.2] - 2021-03-08

### Changed

- [#89]: Bug with SQL generated for joins.

[#8]: https://github.com/neilotoole/sq/issues/8
[#12]: https://github.com/neilotoole/sq/issues/12
[#15]: https://github.com/neilotoole/sq/issues/15
[#24]: https://github.com/neilotoole/sq/issues/24
[#89]: https://github.com/neilotoole/sq/pull/89
[#91]: https://github.com/neilotoole/sq/pull/91
[#95]: https://github.com/neilotoole/sq/issues/93
[#98]: https://github.com/neilotoole/sq/issues/98
[#99]: https://github.com/neilotoole/sq/issues/99
[#123]: https://github.com/neilotoole/sq/issues/123
[#142]: https://github.com/neilotoole/sq/issues/142
[#144]: https://github.com/neilotoole/sq/issues/144
[#151]: https://github.com/neilotoole/sq/issues/151
[#153]: https://github.com/neilotoole/sq/issues/153
[#155]: https://github.com/neilotoole/sq/issues/155
[#157]: https://github.com/neilotoole/sq/issues/157
[#158]: https://github.com/neilotoole/sq/issues/158
[#160]: https://github.com/neilotoole/sq/issues/160
[#162]: https://github.com/neilotoole/sq/issues/162
[#164]: https://github.com/neilotoole/sq/issues/164
[#173]: https://github.com/neilotoole/sq/issues/173
[#185]: https://github.com/neilotoole/sq/issues/185
[#187]: https://github.com/neilotoole/sq/issues/187
[#189]: https://github.com/neilotoole/sq/issues/189
[#191]: https://github.com/neilotoole/sq/issues/191
[#192]: https://github.com/neilotoole/sq/issues/192
[#199]: https://github.com/neilotoole/sq/issues/199
[#229]: https://github.com/neilotoole/sq/issues/229
[#244]: https://github.com/neilotoole/sq/issues/244
[#252]: https://github.com/neilotoole/sq/issues/252
[#254]: https://github.com/neilotoole/sq/issues/254
[#256]: https://github.com/neilotoole/sq/issues/256
[#258]: https://github.com/neilotoole/sq/issues/258
[#261]: https://github.com/neilotoole/sq/issues/261
[#263]: https://github.com/neilotoole/sq/issues/263
[#270]: https://github.com/neilotoole/sq/issues/270
[#277]: https://github.com/neilotoole/sq/issues/277
[#279]: https://github.com/neilotoole/sq/issues/279
[#307]: https://github.com/neilotoole/sq/issues/307
[#308]: https://github.com/neilotoole/sq/pull/308
[#335]: https://github.com/neilotoole/sq/issues/335
[#338]: https://github.com/neilotoole/sq/issues/338
[#340]: https://github.com/neilotoole/sq/pull/340
[#353]: https://github.com/neilotoole/sq/issues/353
[#415]: https://github.com/neilotoole/sq/issues/415
[#437]: https://github.com/neilotoole/sq/issues/437
[#445]: https://github.com/neilotoole/sq/issues/445
[#446]: https://github.com/neilotoole/sq/issues/446
[#484]: https://github.com/neilotoole/sq/issues/484
[#498]: https://github.com/neilotoole/sq/issues/498
[#469]: https://github.com/neilotoole/sq/issues/469
[#470]: https://github.com/neilotoole/sq/issues/470
[#471]: https://github.com/neilotoole/sq/issues/471
[#499]: https://github.com/neilotoole/sq/issues/499
[#501]: https://github.com/neilotoole/sq/pull/501
[#502]: https://github.com/neilotoole/sq/pull/502
[#503]: https://github.com/neilotoole/sq/pull/503
[#504]: https://github.com/neilotoole/sq/issues/504
[#506]: https://github.com/neilotoole/sq/issues/506
[#520]: https://github.com/neilotoole/sq/issues/520
[#531]: https://github.com/neilotoole/sq/issues/531
[#532]: https://github.com/neilotoole/sq/issues/532
[#542]: https://github.com/neilotoole/sq/issues/542
[#527]: https://github.com/neilotoole/sq/issues/527
[#546]: https://github.com/neilotoole/sq/pull/546
[#552]: https://github.com/neilotoole/sq/pull/552
[#555]: https://github.com/neilotoole/sq/issues/555
[#556]: https://github.com/neilotoole/sq/pull/556
[#557]: https://github.com/neilotoole/sq/pull/557
[#558]: https://github.com/neilotoole/sq/pull/558
[#559]: https://github.com/neilotoole/sq/pull/559
[#560]: https://github.com/neilotoole/sq/pull/560
[#561]: https://github.com/neilotoole/sq/pull/561
[#562]: https://github.com/neilotoole/sq/pull/562
[#569]: https://github.com/neilotoole/sq/pull/569
[#570]: https://github.com/neilotoole/sq/pull/570
[#571]: https://github.com/neilotoole/sq/pull/571
[#572]: https://github.com/neilotoole/sq/pull/572
[#594]: https://github.com/neilotoole/sq/issues/594
[#601]: https://github.com/neilotoole/sq/issues/601
[#602]: https://github.com/neilotoole/sq/pull/602
[#610]: https://github.com/neilotoole/sq/issues/610
[#612]: https://github.com/neilotoole/sq/issues/612
[#613]: https://github.com/neilotoole/sq/issues/613
[#615]: https://github.com/neilotoole/sq/issues/615
[#616]: https://github.com/neilotoole/sq/issues/616
[#617]: https://github.com/neilotoole/sq/issues/617
[#618]: https://github.com/neilotoole/sq/issues/618
[#626]: https://github.com/neilotoole/sq/pull/626
[#628]: https://github.com/neilotoole/sq/issues/628
[#629]: https://github.com/neilotoole/sq/issues/629
[#630]: https://github.com/neilotoole/sq/issues/630
[#633]: https://github.com/neilotoole/sq/issues/633
[#637]: https://github.com/neilotoole/sq/pull/637
[#640]: https://github.com/neilotoole/sq/issues/640
[#646]: https://github.com/neilotoole/sq/issues/646
[#648]: https://github.com/neilotoole/sq/pull/648
[#652]: https://github.com/neilotoole/sq/issues/652
[#658]: https://github.com/neilotoole/sq/pull/658
[#441]: https://github.com/neilotoole/sq/issues/441
[#444]: https://github.com/neilotoole/sq/issues/444
[#660]: https://github.com/neilotoole/sq/issues/660
[#692]: https://github.com/neilotoole/sq/issues/692
[#699]: https://github.com/neilotoole/sq/issues/699
[#716]: https://github.com/neilotoole/sq/issues/716
[#717]: https://github.com/neilotoole/sq/issues/717
[#714]: https://github.com/neilotoole/sq/issues/714
[#720]: https://github.com/neilotoole/sq/issues/720
[#728]: https://github.com/neilotoole/sq/issues/728
[#729]: https://github.com/neilotoole/sq/issues/729
[#741]: https://github.com/neilotoole/sq/issues/741
[#743]: https://github.com/neilotoole/sq/issues/743
[#750]: https://github.com/neilotoole/sq/issues/750
[#752]: https://github.com/neilotoole/sq/issues/752
[#757]: https://github.com/neilotoole/sq/issues/757
[#758]: https://github.com/neilotoole/sq/issues/758
[#759]: https://github.com/neilotoole/sq/issues/759
[#782]: https://github.com/neilotoole/sq/issues/782
[#783]: https://github.com/neilotoole/sq/issues/783
[#821]: https://github.com/neilotoole/sq/issues/821
[#834]: https://github.com/neilotoole/sq/issues/834
[#839]: https://github.com/neilotoole/sq/issues/839
[#844]: https://github.com/neilotoole/sq/issues/844
[#846]: https://github.com/neilotoole/sq/issues/846
[#851]: https://github.com/neilotoole/sq/issues/851
[#853]: https://github.com/neilotoole/sq/issues/853
[#859]: https://github.com/neilotoole/sq/issues/859
[#863]: https://github.com/neilotoole/sq/pull/863
[#865]: https://github.com/neilotoole/sq/pull/865
[#866]: https://github.com/neilotoole/sq/issues/866
[#868]: https://github.com/neilotoole/sq/issues/868
[#900]: https://github.com/neilotoole/sq/pull/900
[#902]: https://github.com/neilotoole/sq/pull/902
[#911]: https://github.com/neilotoole/sq/pull/911
[#915]: https://github.com/neilotoole/sq/pull/915
[#916]: https://github.com/neilotoole/sq/pull/916
[#918]: https://github.com/neilotoole/sq/pull/918
[#919]: https://github.com/neilotoole/sq/pull/919
[#920]: https://github.com/neilotoole/sq/pull/920
[#923]: https://github.com/neilotoole/sq/pull/923
[#926]: https://github.com/neilotoole/sq/pull/926
[#968]: https://github.com/neilotoole/sq/issues/968
[#975]: https://github.com/neilotoole/sq/issues/975
[#976]: https://github.com/neilotoole/sq/pull/976
[#986]: https://github.com/neilotoole/sq/issues/986
[#994]: https://github.com/neilotoole/sq/pull/994
[#1002]: https://github.com/neilotoole/sq/pull/1002
[#1007]: https://github.com/neilotoole/sq/issues/1007
[#1017]: https://github.com/neilotoole/sq/issues/1017
[#1136]: https://github.com/neilotoole/sq/issues/1136
[#1151]: https://github.com/neilotoole/sq/issues/1151
[#1165]: https://github.com/neilotoole/sq/issues/1165
[#1209]: https://github.com/neilotoole/sq/issues/1209
[#1225]: https://github.com/neilotoole/sq/issues/1225
[#1220]: https://github.com/neilotoole/sq/issues/1220
[#1235]: https://github.com/neilotoole/sq/pull/1235
[#1285]: https://github.com/neilotoole/sq/issues/1285
[#1286]: https://github.com/neilotoole/sq/issues/1286
[#1287]: https://github.com/neilotoole/sq/issues/1287
[#1369]: https://github.com/neilotoole/sq/issues/1369
[#1300]: https://github.com/neilotoole/sq/issues/1300
[#1311]: https://github.com/neilotoole/sq/issues/1311
[#1375]: https://github.com/neilotoole/sq/pull/1375
[#1386]: https://github.com/neilotoole/sq/issues/1386
[#1409]: https://github.com/neilotoole/sq/pull/1409
[#1392]: https://github.com/neilotoole/sq/pull/1392
[#1414]: https://github.com/neilotoole/sq/issues/1414
[#1416]: https://github.com/neilotoole/sq/pull/1416
[#1420]: https://github.com/neilotoole/sq/issues/1420
[#1421]: https://github.com/neilotoole/sq/pull/1421
[#1422]: https://github.com/neilotoole/sq/issues/1422
[#1423]: https://github.com/neilotoole/sq/issues/1423
[#1428]: https://github.com/neilotoole/sq/pull/1428
[#1432]: https://github.com/neilotoole/sq/pull/1432
[#1434]: https://github.com/neilotoole/sq/pull/1434
[#1435]: https://github.com/neilotoole/sq/issues/1435
[#1488]: https://github.com/neilotoole/sq/pull/1488
[#1490]: https://github.com/neilotoole/sq/pull/1490
[#1531]: https://github.com/neilotoole/sq/pull/1531
[#1539]: https://github.com/neilotoole/sq/issues/1539
[#1561]: https://github.com/neilotoole/sq/issues/1561
[#1606]: https://github.com/neilotoole/sq/pull/1606
[#1584]: https://github.com/neilotoole/sq/pull/1584
[#1609]: https://github.com/neilotoole/sq/pull/1609
[#1620]: https://github.com/neilotoole/sq/issues/1620
[#1622]: https://github.com/neilotoole/sq/issues/1622
[#1645]: https://github.com/neilotoole/sq/pull/1645
[#1647]: https://github.com/neilotoole/sq/pull/1647
[#1669]: https://github.com/neilotoole/sq/pull/1669
[#1685]: https://github.com/neilotoole/sq/pull/1685
[#1688]: https://github.com/neilotoole/sq/pull/1688
[#1694]: https://github.com/neilotoole/sq/pull/1694
[#1696]: https://github.com/neilotoole/sq/pull/1696
[#1700]: https://github.com/neilotoole/sq/pull/1700
[#1707]: https://github.com/neilotoole/sq/pull/1707
[#1728]: https://github.com/neilotoole/sq/issues/1728
[#1730]: https://github.com/neilotoole/sq/issues/1730
[#1734]: https://github.com/neilotoole/sq/issues/1734
[#1740]: https://github.com/neilotoole/sq/pull/1740
[#1747]: https://github.com/neilotoole/sq/pull/1747
[#1762]: https://github.com/neilotoole/sq/issues/1762
[#1784]: https://github.com/neilotoole/sq/pull/1784
[#1794]: https://github.com/neilotoole/sq/pull/1794
[#1815]: https://github.com/neilotoole/sq/pull/1815
[#1830]: https://github.com/neilotoole/sq/pull/1830
[#1839]: https://github.com/neilotoole/sq/pull/1839
[#1847]: https://github.com/neilotoole/sq/pull/1847
[#1866]: https://github.com/neilotoole/sq/pull/1866
[#1883]: https://github.com/neilotoole/sq/pull/1883
[#1884]: https://github.com/neilotoole/sq/pull/1884
[#1888]: https://github.com/neilotoole/sq/pull/1888
[#1889]: https://github.com/neilotoole/sq/pull/1889
[#1899]: https://github.com/neilotoole/sq/pull/1899
[#1900]: https://github.com/neilotoole/sq/issues/1900
[#1912]: https://github.com/neilotoole/sq/pull/1912
[#1913]: https://github.com/neilotoole/sq/issues/1913
[#1915]: https://github.com/neilotoole/sq/issues/1915
[#1916]: https://github.com/neilotoole/sq/pull/1916
[#1927]: https://github.com/neilotoole/sq/pull/1927
[#1933]: https://github.com/neilotoole/sq/pull/1933
[#1936]: https://github.com/neilotoole/sq/pull/1936
[#1937]: https://github.com/neilotoole/sq/pull/1937
[#1940]: https://github.com/neilotoole/sq/pull/1940
[#1944]: https://github.com/neilotoole/sq/pull/1944
[#1945]: https://github.com/neilotoole/sq/pull/1945
[#1946]: https://github.com/neilotoole/sq/pull/1946
[#1947]: https://github.com/neilotoole/sq/pull/1947
[#1948]: https://github.com/neilotoole/sq/pull/1948
[#1949]: https://github.com/neilotoole/sq/pull/1949
[#1951]: https://github.com/neilotoole/sq/pull/1951
[#1973]: https://github.com/neilotoole/sq/pull/1973
[#1977]: https://github.com/neilotoole/sq/issues/1977
[#1980]: https://github.com/neilotoole/sq/pull/1980
[#1981]: https://github.com/neilotoole/sq/pull/1981
[#1987]: https://github.com/neilotoole/sq/pull/1987
[#1995]: https://github.com/neilotoole/sq/pull/1995
[#2031]: https://github.com/neilotoole/sq/pull/2031
[#2038]: https://github.com/neilotoole/sq/pull/2038
[#2043]: https://github.com/neilotoole/sq/pull/2043
[#2046]: https://github.com/neilotoole/sq/pull/2046
[#2059]: https://github.com/neilotoole/sq/pull/2059
[#2058]: https://github.com/neilotoole/sq/pull/2058
[#2067]: https://github.com/neilotoole/sq/pull/2067
[#2079]: https://github.com/neilotoole/sq/pull/2079
[#2086]: https://github.com/neilotoole/sq/pull/2086
[#2099]: https://github.com/neilotoole/sq/pull/2099
[#2104]: https://github.com/neilotoole/sq/pull/2104
[#2105]: https://github.com/neilotoole/sq/pull/2105
[#2117]: https://github.com/neilotoole/sq/pull/2117
[#2120]: https://github.com/neilotoole/sq/pull/2120
[#2121]: https://github.com/neilotoole/sq/pull/2121
[#2125]: https://github.com/neilotoole/sq/pull/2125
[#2129]: https://github.com/neilotoole/sq/pull/2129
[#2137]: https://github.com/neilotoole/sq/pull/2137
[#2141]: https://github.com/neilotoole/sq/pull/2141
[#2146]: https://github.com/neilotoole/sq/pull/2146
[#2155]: https://github.com/neilotoole/sq/pull/2155
[#2156]: https://github.com/neilotoole/sq/pull/2156
[#2160]: https://github.com/neilotoole/sq/pull/2160
[#2164]: https://github.com/neilotoole/sq/pull/2164
[#2166]: https://github.com/neilotoole/sq/pull/2166
[#2169]: https://github.com/neilotoole/sq/pull/2169
[#2171]: https://github.com/neilotoole/sq/pull/2171
[#2173]: https://github.com/neilotoole/sq/pull/2173
[#2182]: https://github.com/neilotoole/sq/pull/2182
[#2192]: https://github.com/neilotoole/sq/pull/2192
[#2195]: https://github.com/neilotoole/sq/pull/2195
[#2198]: https://github.com/neilotoole/sq/pull/2198
[#2199]: https://github.com/neilotoole/sq/pull/2199
[#2203]: https://github.com/neilotoole/sq/pull/2203
[#2204]: https://github.com/neilotoole/sq/pull/2204
[#2205]: https://github.com/neilotoole/sq/pull/2205
[#2207]: https://github.com/neilotoole/sq/pull/2207
[#2208]: https://github.com/neilotoole/sq/pull/2208
[#2210]: https://github.com/neilotoole/sq/pull/2210
[#2213]: https://github.com/neilotoole/sq/pull/2213
[#2214]: https://github.com/neilotoole/sq/pull/2214
[#2215]: https://github.com/neilotoole/sq/pull/2215
[#2216]: https://github.com/neilotoole/sq/pull/2216
[#2219]: https://github.com/neilotoole/sq/pull/2219
[#2233]: https://github.com/neilotoole/sq/pull/2233
[#2235]: https://github.com/neilotoole/sq/pull/2235
[#2236]: https://github.com/neilotoole/sq/pull/2236
[#2237]: https://github.com/neilotoole/sq/pull/2237
[#2238]: https://github.com/neilotoole/sq/pull/2238
[#2241]: https://github.com/neilotoole/sq/pull/2241
[#2242]: https://github.com/neilotoole/sq/pull/2242
[#2243]: https://github.com/neilotoole/sq/pull/2243
[#2251]: https://github.com/neilotoole/sq/pull/2251
[#2255]: https://github.com/neilotoole/sq/pull/2255
[#2265]: https://github.com/neilotoole/sq/pull/2265
[#2266]: https://github.com/neilotoole/sq/pull/2266
[#2271]: https://github.com/neilotoole/sq/pull/2271
[#2272]: https://github.com/neilotoole/sq/pull/2272
[#2273]: https://github.com/neilotoole/sq/pull/2273
[#2278]: https://github.com/neilotoole/sq/pull/2278
[#2281]: https://github.com/neilotoole/sq/pull/2281
[#2283]: https://github.com/neilotoole/sq/pull/2283
[#2284]: https://github.com/neilotoole/sq/pull/2284
[#85]: https://github.com/neilotoole/sq/issues/85
[#430]: https://github.com/neilotoole/sq/issues/430
[#1632]: https://github.com/neilotoole/sq/pull/1632
[#2227]: https://github.com/neilotoole/sq/pull/2227
[#2295]: https://github.com/neilotoole/sq/pull/2295
[#2313]: https://github.com/neilotoole/sq/pull/2313
[#2315]: https://github.com/neilotoole/sq/pull/2315
[#2316]: https://github.com/neilotoole/sq/pull/2316
[#2318]: https://github.com/neilotoole/sq/pull/2318
[#2328]: https://github.com/neilotoole/sq/pull/2328
[#2358]: https://github.com/neilotoole/sq/pull/2358
[#2361]: https://github.com/neilotoole/sq/pull/2361
[#2390]: https://github.com/neilotoole/sq/pull/2390
[#2412]: https://github.com/neilotoole/sq/pull/2412
[#2424]: https://github.com/neilotoole/sq/pull/2424
[#2426]: https://github.com/neilotoole/sq/pull/2426
[#2429]: https://github.com/neilotoole/sq/pull/2429
[#2432]: https://github.com/neilotoole/sq/pull/2432
[#2436]: https://github.com/neilotoole/sq/pull/2436
[#2443]: https://github.com/neilotoole/sq/issues/2443
[#2452]: https://github.com/neilotoole/sq/pull/2452
[#2467]: https://github.com/neilotoole/sq/pull/2467
[#2471]: https://github.com/neilotoole/sq/pull/2471
[#2473]: https://github.com/neilotoole/sq/pull/2473
[#2498]: https://github.com/neilotoole/sq/pull/2498
[#2506]: https://github.com/neilotoole/sq/pull/2506
[#1679]: https://github.com/neilotoole/sq/issues/1679
[#2200]: https://github.com/neilotoole/sq/pull/2200
[#2062]: https://github.com/neilotoole/sq/issues/2062
[#2317]: https://github.com/neilotoole/sq/pull/2317
[#2375]: https://github.com/neilotoole/sq/issues/2375
[#2380]: https://github.com/neilotoole/sq/issues/2380
[#2384]: https://github.com/neilotoole/sq/issues/2384
[#2453]: https://github.com/neilotoole/sq/issues/2453
[#2481]: https://github.com/neilotoole/sq/issues/2481
[#2510]: https://github.com/neilotoole/sq/pull/2510
[#2514]: https://github.com/neilotoole/sq/pull/2514
[#2525]: https://github.com/neilotoole/sq/pull/2525
[#2526]: https://github.com/neilotoole/sq/issues/2526
[#2527]: https://github.com/neilotoole/sq/pull/2527
[#2532]: https://github.com/neilotoole/sq/pull/2532
[#2533]: https://github.com/neilotoole/sq/pull/2533
[#2537]: https://github.com/neilotoole/sq/pull/2537
[#2541]: https://github.com/neilotoole/sq/pull/2541
[#2542]: https://github.com/neilotoole/sq/pull/2542
[#2543]: https://github.com/neilotoole/sq/pull/2543
[#2548]: https://github.com/neilotoole/sq/pull/2548
[#2549]: https://github.com/neilotoole/sq/pull/2549
[#2552]: https://github.com/neilotoole/sq/issues/2552
[#2556]: https://github.com/neilotoole/sq/pull/2556
[#2557]: https://github.com/neilotoole/sq/pull/2557
[#1194]: https://github.com/neilotoole/sq/issues/1194
[#1634]: https://github.com/neilotoole/sq/issues/1634
[#1783]: https://github.com/neilotoole/sq/issues/1783
[#1813]: https://github.com/neilotoole/sq/issues/1813
[#1855]: https://github.com/neilotoole/sq/issues/1855
[#2020]: https://github.com/neilotoole/sq/issues/2020
[#2023]: https://github.com/neilotoole/sq/issues/2023
[#2089]: https://github.com/neilotoole/sq/issues/2089
[#2490]: https://github.com/neilotoole/sq/pull/2490
[#2558]: https://github.com/neilotoole/sq/pull/2558
[#2561]: https://github.com/neilotoole/sq/pull/2561
[#2568]: https://github.com/neilotoole/sq/pull/2568
[#2569]: https://github.com/neilotoole/sq/issues/2569
[#2571]: https://github.com/neilotoole/sq/pull/2571
[#2572]: https://github.com/neilotoole/sq/pull/2572
[#2574]: https://github.com/neilotoole/sq/issues/2574
[#2580]: https://github.com/neilotoole/sq/pull/2580
[#2582]: https://github.com/neilotoole/sq/pull/2582
[#2583]: https://github.com/neilotoole/sq/pull/2583
[#2584]: https://github.com/neilotoole/sq/pull/2584
[#2585]: https://github.com/neilotoole/sq/pull/2585
[#2586]: https://github.com/neilotoole/sq/pull/2586
[#2588]: https://github.com/neilotoole/sq/pull/2588
[#2589]: https://github.com/neilotoole/sq/pull/2589
[#2590]: https://github.com/neilotoole/sq/pull/2590
[#2592]: https://github.com/neilotoole/sq/pull/2592
[#2594]: https://github.com/neilotoole/sq/pull/2594
[#2595]: https://github.com/neilotoole/sq/pull/2595
[#2599]: https://github.com/neilotoole/sq/pull/2599
[#2600]: https://github.com/neilotoole/sq/pull/2600
[#2601]: https://github.com/neilotoole/sq/pull/2601
[#2602]: https://github.com/neilotoole/sq/pull/2602
[#2603]: https://github.com/neilotoole/sq/pull/2603
[#2604]: https://github.com/neilotoole/sq/pull/2604
[#2606]: https://github.com/neilotoole/sq/pull/2606
[#2607]: https://github.com/neilotoole/sq/pull/2607
[#2609]: https://github.com/neilotoole/sq/pull/2609
[#2611]: https://github.com/neilotoole/sq/pull/2611
[#2613]: https://github.com/neilotoole/sq/pull/2613
[#2615]: https://github.com/neilotoole/sq/pull/2615
[#2619]: https://github.com/neilotoole/sq/pull/2619
[#2621]: https://github.com/neilotoole/sq/pull/2621
[#2622]: https://github.com/neilotoole/sq/pull/2622
[#2623]: https://github.com/neilotoole/sq/pull/2623
[#2629]: https://github.com/neilotoole/sq/pull/2629
[#2630]: https://github.com/neilotoole/sq/issues/2630
[#2634]: https://github.com/neilotoole/sq/pull/2634
[#2651]: https://github.com/neilotoole/sq/pull/2651
[#2515]: https://github.com/neilotoole/sq/pull/2515
[homebrew-core-formula]: https://raw.githubusercontent.com/Homebrew/homebrew-core/HEAD/Formula/s/sq.rb
[legacy-tap-formula]: https://raw.githubusercontent.com/neilotoole/homebrew-sq/master/sq.rb
[v0.15.2]: https://github.com/neilotoole/sq/releases/tag/v0.15.2
[v0.15.3]: https://github.com/neilotoole/sq/compare/v0.15.2...v0.15.3
[v0.15.4]: https://github.com/neilotoole/sq/compare/v0.15.3...v0.15.4
[v0.15.11]: https://github.com/neilotoole/sq/compare/v0.15.4...v0.15.11
[v0.16.0]: https://github.com/neilotoole/sq/compare/v0.15.11...v0.16.0
[v0.16.1]: https://github.com/neilotoole/sq/compare/v0.16.0...v0.16.1
[v0.17.0]: https://github.com/neilotoole/sq/compare/v0.16.1...v0.17.0
[v0.18.0]: https://github.com/neilotoole/sq/compare/v0.17.0...v0.18.0
[v0.18.2]: https://github.com/neilotoole/sq/compare/v0.18.0...v0.18.2
[v0.19.0]: https://github.com/neilotoole/sq/compare/v0.18.2...v0.19.0
[v0.20.0]: https://github.com/neilotoole/sq/compare/v0.19.0...v0.20.0
[v0.21.3]: https://github.com/neilotoole/sq/compare/v0.20.0...v0.21.3
[v0.23.0]: https://github.com/neilotoole/sq/compare/v0.21.3...v0.23.0
[v0.24.0]: https://github.com/neilotoole/sq/compare/v0.23.0...v0.24.0
[v0.24.1]: https://github.com/neilotoole/sq/compare/v0.24.0...v0.24.1
[v0.24.2]: https://github.com/neilotoole/sq/compare/v0.24.1...v0.24.2
[v0.24.3]: https://github.com/neilotoole/sq/compare/v0.24.2...v0.24.3
[v0.24.4]: https://github.com/neilotoole/sq/compare/v0.24.3...v0.24.4
[v0.25.0]: https://github.com/neilotoole/sq/compare/v0.24.4...v0.25.0
[v0.25.1]: https://github.com/neilotoole/sq/compare/v0.25.0...v0.25.1
[v0.26.0]: https://github.com/neilotoole/sq/compare/v0.25.1...v0.26.0
[v0.27.0]: https://github.com/neilotoole/sq/compare/v0.26.0...v0.27.0
[v0.28.0]: https://github.com/neilotoole/sq/compare/v0.27.0...v0.28.0
[v0.29.0]: https://github.com/neilotoole/sq/compare/v0.28.0...v0.29.0
[v0.30.0]: https://github.com/neilotoole/sq/compare/v0.29.0...v0.30.0
[v0.31.0]: https://github.com/neilotoole/sq/compare/v0.30.0...v0.31.0
[v0.32.0]: https://github.com/neilotoole/sq/compare/v0.31.0...v0.32.0
[v0.33.0]: https://github.com/neilotoole/sq/compare/v0.32.0...v0.33.0
[v0.34.0]: https://github.com/neilotoole/sq/compare/v0.33.0...v0.34.0
[v0.34.1]: https://github.com/neilotoole/sq/compare/v0.34.0...v0.34.1
[v0.34.2]: https://github.com/neilotoole/sq/compare/v0.34.1...v0.34.2
[v0.35.0]: https://github.com/neilotoole/sq/compare/v0.34.2...v0.35.0
[v0.36.0]: https://github.com/neilotoole/sq/compare/v0.35.0...v0.36.0
[v0.36.1]: https://github.com/neilotoole/sq/compare/v0.36.0...v0.36.1
[v0.36.2]: https://github.com/neilotoole/sq/compare/v0.36.1...v0.36.2
[v0.37.0]: https://github.com/neilotoole/sq/compare/v0.36.2...v0.37.0
[v0.37.1]: https://github.com/neilotoole/sq/compare/v0.37.0...v0.37.1
[v0.38.0]: https://github.com/neilotoole/sq/compare/v0.37.1...v0.38.0
[v0.38.1]: https://github.com/neilotoole/sq/compare/v0.38.0...v0.38.1
[v0.39.0]: https://github.com/neilotoole/sq/compare/v0.38.1...v0.39.0
[v0.39.1]: https://github.com/neilotoole/sq/compare/v0.39.0...v0.39.1
[v0.40.0]: https://github.com/neilotoole/sq/compare/v0.39.1...v0.40.0
[v0.41.0]: https://github.com/neilotoole/sq/compare/v0.40.0...v0.41.0
[v0.41.1]: https://github.com/neilotoole/sq/compare/v0.41.0...v0.41.1
[v0.42.0]: https://github.com/neilotoole/sq/compare/v0.41.1...v0.42.0
[v0.42.1]: https://github.com/neilotoole/sq/compare/v0.42.0...v0.42.1
[v0.43.0]: https://github.com/neilotoole/sq/compare/v0.42.1...v0.43.0
[v0.43.1]: https://github.com/neilotoole/sq/compare/v0.43.0...v0.43.1
[v0.44.0]: https://github.com/neilotoole/sq/compare/v0.43.1...v0.44.0
[v0.45.0]: https://github.com/neilotoole/sq/compare/v0.44.0...v0.45.0
[v0.46.0]: https://github.com/neilotoole/sq/compare/v0.45.0...v0.46.0
[v0.46.1]: https://github.com/neilotoole/sq/compare/v0.46.0...v0.46.1
[v0.47.0]: https://github.com/neilotoole/sq/compare/v0.46.1...v0.47.0
[v0.47.1]: https://github.com/neilotoole/sq/compare/v0.47.0...v0.47.1
[v0.47.2]: https://github.com/neilotoole/sq/compare/v0.47.1...v0.47.2
[v0.47.3]: https://github.com/neilotoole/sq/compare/v0.47.2...v0.47.3
[v0.47.4]: https://github.com/neilotoole/sq/compare/v0.47.3...v0.47.4
[v0.48.1]: https://github.com/neilotoole/sq/compare/v0.47.4...v0.48.1
[v0.48.3]: https://github.com/neilotoole/sq/compare/v0.48.1...v0.48.3
[v0.48.4]: https://github.com/neilotoole/sq/compare/v0.48.3...v0.48.4
[v0.48.5]: https://github.com/neilotoole/sq/compare/v0.48.4...v0.48.5
[v0.48.10]: https://github.com/neilotoole/sq/compare/v0.48.5...v0.48.10
[v0.48.11]: https://github.com/neilotoole/sq/compare/v0.48.10...v0.48.11
[v0.48.12]: https://github.com/neilotoole/sq/compare/v0.48.11...v0.48.12
[v0.49.0]: https://github.com/neilotoole/sq/compare/v0.48.12...v0.49.0
[v0.50.0]: https://github.com/neilotoole/sq/compare/v0.49.0...v0.50.0
[v0.50.2]: https://github.com/neilotoole/sq/compare/v0.50.0...v0.50.2
[v0.51.0]: https://github.com/neilotoole/sq/compare/v0.50.2...v0.51.0
[v0.52.0]: https://github.com/neilotoole/sq/compare/v0.51.0...v0.52.0
[v0.53.0]: https://github.com/neilotoole/sq/compare/v0.52.0...v0.53.0
[v0.54.0]: https://github.com/neilotoole/sq/compare/v0.53.0...v0.54.0
[v0.54.1]: https://github.com/neilotoole/sq/compare/v0.54.0...v0.54.1
[v0.55.0]: https://github.com/neilotoole/sq/compare/v0.54.1...v0.55.0
[v0.56.0]: https://github.com/neilotoole/sq/compare/v0.55.0...v0.56.0
[v0.56.1]: https://github.com/neilotoole/sq/compare/v0.56.0...v0.56.1
[v0.57.0]: https://github.com/neilotoole/sq/compare/v0.56.1...v0.57.0
[v0.63.0]: https://github.com/neilotoole/sq/compare/v0.62.0...v0.63.0
[v0.63.1]: https://github.com/neilotoole/sq/compare/v0.63.0...v0.63.1
[v0.62.0]: https://github.com/neilotoole/sq/compare/v0.61.0...v0.62.0
[v0.61.0]: https://github.com/neilotoole/sq/compare/v0.60.1...v0.61.0
[v0.60.1]: https://github.com/neilotoole/sq/compare/v0.60.0...v0.60.1
[v0.60.0]: https://github.com/neilotoole/sq/compare/v0.59.0...v0.60.0
[v0.59.0]: https://github.com/neilotoole/sq/compare/v0.58.2...v0.59.0
[v0.58.2]: https://github.com/neilotoole/sq/compare/v0.58.1...v0.58.2
[v0.58.1]: https://github.com/neilotoole/sq/compare/v0.57.0...v0.58.1
