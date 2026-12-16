# CHANGELOG

All notable changes to this project will be documented in this file.

The format is based on [Keep a Changelog](https://keepachangelog.com/en/1.0.0/), and this project
adheres to [Semantic Versioning](https://semver.org/spec/v2.0.0.html).

Breaking changes are annotated with ☢️, and alpha/beta features with 🐥.

Use 🫡 to thank contributors and issue reporters. Add the acknowledgment to the relevant entry
using a linked GitHub handle, in the form `(🫡: [@username](https://github.com/username))`.

> [!NOTE]
> Sometimes this `CHANGELOG.md` has gaps between versions, e.g. `v0.18.0` to `v0.18.2`. This
> typically means that there was some CI/tooling mishap. Ignore those gaps.

## Unreleased

### Added

- [#1497]: SLQ supports unary minus and plus on any expression, such as `-.amount`, `-(1 + 2)` or
  `-sum(.amount)`. Previously only a number, such as `-1`, could be negated; other uses failed with
  `unknown node type`. The `~` and `!` unary operators are not supported, and now fail with
  `unsupported operator`.
- [#1483]: A new `uuid` column kind. `sq` now detects a column of UUIDs when ingesting CSV, TSV,
  JSON and XLSX data, and reads native UUID columns as `uuid`. When it creates a table, e.g. on
  `--insert` into a new table, it uses `UUID` on Postgres, DuckDB and ClickHouse,
  `UNIQUEIDENTIFIER` on SQL Server, `UUID TEXT COLLATE NOCASE` on SQLite and rqlite, `CHAR(36)` on
  MySQL and MariaDB (MariaDB's own `UUID` type isn't used yet), and `VARCHAR2(36)` on Oracle. A
  column is detected as `uuid` only if every non-empty sampled value is in the `8-4-4-4-12` hex
  form, in either case. In SQLite, a `UUID TEXT COLLATE NOCASE` column compared with a plain `TEXT`
  column uses the collation of the left operand: `uuid_col = text_col` ignores case, but
  `text_col = uuid_col` does not. See [column kinds](https://sq.io/docs/detect#kinds).
- [#1540]: The SLQ [`count`](https://sq.io/docs/query#count) function accepts `count(*)`, as in SQL.
  It's the same as `count` and `count()`.
- [#1637]: [`sq inspect`](https://sq.io/docs/inspect#layout) reports how a ClickHouse table's rows
  are arranged, in a new `layout` field of the JSON and YAML output. `layout.sort_order` lists the
  columns and expressions of the table's sorting key, with the direction of each, and
  `layout.partitioning` lists those of its partition key.
- [#1701]: [`sq inspect`](https://sq.io/docs/inspect) accepts `--ingest.driver`, which sets the
  format of data piped on stdin when `sq` can't detect it, or detects the wrong format. The query
  command and [`sq sql`](https://sq.io/docs/cmd/sql) already had this flag.
- 🐥 [#698]: New [driver](https://sq.io/docs/drivers/databricks) for
  [Databricks SQL](https://www.databricks.com/product/databricks-sql) warehouses. The driver is in
  beta. You can query, join, inspect, diff and export Databricks data,
  [`--insert`](https://sq.io/docs/output#insert) into a Databricks table, and use
  [`sq tbl copy`](https://sq.io/docs/cmd/tbl-copy), `truncate` and `drop` on one.
  [`sq sql`](https://sq.io/docs/cmd/sql) runs any statement. Databricks has no transactions for
  `sq` to use, so a failed `--insert` keeps the rows written before the failure, and the error says
  how many. Writes into `ARRAY`, `MAP`, `STRUCT`, `VARIANT`, `GEOMETRY` and `GEOGRAPHY` columns
  aren't supported. It connects with a personal access token. [`sq add`](https://sq.io/docs/cmd/add) also accepts a
  warehouse's connection details as Databricks shows them: the Go driver's DSN, or a JDBC URL.

### Changed

- [#698]: A failed `--insert` into ClickHouse or rqlite, which have no real transactions, now says
  how many rows were written before the failure, as
  `insert into <table>: N rows written: <cause>`. Neither database rolls those rows back, and the
  error didn't mention them before. When `sq` can't tell whether the server wrote the failed batch,
  its rows are reported as `in an unconfirmed batch`: on rqlite always, and on ClickHouse when the
  send fails without an error from the server. When the
  `--insert` created the destination table, the error also says that the table may have been
  created by this command.
- ☢️ [#1701]: In an SLQ join, a table without a handle, such as `.film_actor` in
  `@sakila_pg.actor | join(.film_actor, .actor_id)`, now comes from the source of the leftmost
  table, as [documented](https://sq.io/docs/query#cross-source-joins). It came from the active
  source instead. When the active source was a different source, the query failed, or read a table
  of the same name from the wrong source. A query that relied on the old behavior needs the handle
  written out. For example, in a join whose leftmost table comes from another source, piped data
  needs the `@stdin` handle, as in `@stdin.data`.
- [#1636]: When an SLQ query has more than one syntax error, the text error format shows only the
  first (by default, with the line of the query it starts on and a caret), instead of each one in
  turn. Later errors were often consequences of the first. The JSON error format still lists every
  one in `parse_error.issues`, and with `--error.stack`, the message above each stack trace still
  lists every one.
- ☢️ [#1483]: [`sq inspect`](https://sq.io/docs/cmd/inspect) and the JSON `kind` field report
  `uuid` instead of `text` for a UUID column on Postgres, SQL Server, DuckDB and ClickHouse, and
  `uuid` instead of `unknown` for a SQLite or rqlite column declared `UUID` (or instead of `text`,
  for one declared `UUID TEXT`), so anything that relies on the old output may need updating. On
  MariaDB, a `UUID` column is `uuid` in `sq inspect` but still `text` in query results. MySQL and
  Oracle have no UUID type, so those columns stay `text`. UUIDs detected on ingest are stored in
  lowercase. Text read from a database is not changed. A SQLite or rqlite column declared `UUID`
  is read as `uuid` whatever it holds, so copying it with `--insert` to a new table on a database
  with a native UUID type now fails on a value that isn't a UUID (see
  [SQLite UUID](https://sq.io/docs/drivers/sqlite#uuid) for a workaround).
- [#1483]: An empty value inserted with `--insert` into an existing SQLite or rqlite column
  declared `UUID` is now kept as an empty string. It was previously stored as NULL.
- [#1483]: A CSV, TSV, JSON or XLSX source ingested by an older version of `sq` is ingested again
  by the first query after you upgrade. A downloaded HTTP file is not fetched again.

- [#947]: [`sq diff --data`](https://sq.io/docs/diff#row-matching) now matches rows by primary key
  when both tables have a non-nullable integer primary key, so an inserted or deleted row is
  reported as a single added or removed row. Previously rows were compared by position, and one
  inserted row made every row after it show as changed. Tables without a usable key are still
  compared by position, and the output now says so. When
  [`--stop`](https://sq.io/docs/diff#--stop) cuts the diff short, the output now ends with a note
  saying so.
- [#1847]: `sq diff --data` prints datetime and time values with fractional seconds, such as
  `2024-01-01T12:00:00.1Z`, unless the `format.datetime` or `format.time` option is set. A change
  of less than a second now shows in the diff. A value without fractional seconds prints as
  before.

- [#947]: [`sq inspect`](https://sq.io/docs/inspect) now reports a SQLite or rqlite rowid alias
  column, such as `id INTEGER PRIMARY KEY`, as not nullable, even without an explicit `NOT NULL`.
  SQLite never allows NULL in that column.

- [#1457]: The `sq` [container image](https://github.com/neilotoole/sq/pkgs/container/sq) is no
  longer published under per-architecture tags (`:vX.Y.Z-amd64` and `:vX.Y.Z-arm64`). Pull
  `:vX.Y.Z` or `:latest`, which are multi-arch and select the platform automatically. `:latest`
  now moves only after the image's signature and attestations verify, and never to an older
  release.

- [#1459]: The `sq` [container image](https://github.com/neilotoole/sq/pkgs/container/sq) is now
  built on Alpine Linux 3.24, up from 3.19, which no longer receives security fixes. The database
  client tools in the image are newer as a result: `psql` 16.11 to 18.7, the MariaDB `mysql`
  client 10.11 to 11.8, `sqlite3` 3.44 to 3.53, and `sqlcmd` and `bcp` 18.3 to 18.7. MariaDB 11.8
  deprecates the `mysql` command name in favor of `mariadb`: `mysql` still works, but prints a
  warning.

  👉 The MariaDB client now requires TLS and verifies the server's certificate by default. A
  connection to a server without TLS fails with `SSL is required, but the server does not support
  it`, and one to a server with a self-signed certificate, such as MySQL's auto-generated one,
  fails with `self-signed certificate in certificate chain`. Pass `--skip-ssl` to connect without
  TLS, or `--disable-ssl-verify-server-cert` to skip certificate verification.
- [#1520]: `sq inspect` is several times faster on a SQLite or rqlite database with many tables. On
  a 512-table database, it took about a tenth as long as before.

- [#1446]: On Windows, install `sq` from Scoop's default `main` bucket with `scoop install sq`. The
  `neilotoole/sq` Scoop bucket is deprecated and will stop receiving updates. If `scoop list sq`
  shows `sq` in the Source column, you installed from that bucket. To switch, run
  `scoop uninstall sq`, then `scoop bucket rm sq`, then `scoop install sq`. See
  [install](https://sq.io/docs/install#windows).
- ☢️ [#1497]: SLQ no longer accepts whitespace inside a selector, so `.actor .first_name`, which ran
  as `.actor.first_name`, now fails with `unexpected whitespace before '.first_name'`. A missing `,`
  no longer goes unnoticed. The same applies to a handle and its table, such as `@sakila .actor`; to
  an `order_by` direction suffix, such as `order_by(.actor_id -)`; and to the value of
  [`--src.schema`](https://sq.io/docs/source#source-override), where `sakila .public` was accepted
  as `sakila.public`. Write these without the whitespace: `.actor.first_name`, `@sakila.actor`,
  `order_by(.actor_id-)` and `sakila.public`. Conversely, a `#` comment must now start a line or
  follow whitespace. `.actor#note` at the end of a line in a multi-line query ran as `.actor`
  followed by a comment, and `@sakila.actor;#note` ran because everything after the `;` was ignored.
  Both now fail with `unexpected '#'`. Write `.actor #note`. Likewise, a `--src.schema` value with a
  trailing `;`, an alias or a second element, such as `sakila;`, `sakila:x` or `sakila, .x`, ran as
  `sakila`, and now fails with `unexpected ';'`, `unexpected ':x'` or `unexpected ','`.
- ☢️ [#1540]: A `*` argument to an SLQ function other than `count`, such as `sum(*)`, is now a
  syntax error. Previously it was either sent to the database as invalid SQL, as for `sum(*)` and
  `max(*)`, or ignored, as for `rownum(*)`, `schema(*)` and `catalog(*)`: write those as
  `rownum()`, `schema()` and `catalog()`. A database-native function, such as `_count(*)`, still
  accepts `*`.
- ☢️ [#1584]: An SLQ alias no longer accepts whitespace around its colon, so
  `.first_name : given_name`, which ran as `.first_name:given_name`, now fails with
  `unexpected whitespace before ':'`. This applies to every alias, such as on a table
  (`.actor:a`), a join table or a function (`count:n`). Write the alias without the whitespace.
  Whitespace inside a row range, such as `.[ 0 : 1 ]`, is still allowed.
- ☢️ [#1570]: [`sq inspect`](https://sq.io/docs/cmd/inspect) reports a column's `position`
  counting from 1 on SQLite and rqlite, and on document sources such as CSV and XLSX, as it already
  did on every other driver. It counted from 0 there, so `sq diff --schema` between SQLite and
  another engine showed every column's position as changed. Anything that relies on the old output
  may need updating.
- ☢️ [#1606]: After a row range, a second column selection can now read an alias from the
  first. On SQLite and DuckDB,
  `.actor | order_by(.actor_id) | .[0:3] | .first_name:last_name | .last_name`
  returned surnames in `v0.56.1`. It now returns first names. Moving the range to the end
  still gives surnames. To avoid this ambiguity, use one column list after the range.
  Select `.last_name` for surnames or `.first_name:last_name` for first names. See
  [consecutive column selections](https://sq.io/docs/query#consecutive-column-selections).
- ☢️ [#1606]: An SLQ `order_by` that precedes a projection sorts on the table's column, where the
  projection reads that column and gives its name to another result column. For example,
  `.actor | order_by(.actor_id) | 1000-.actor_id:actor_id` sorted on the computed column, and
  returned 800, 801, 802 first. It now sorts on the table's `actor_id`, and returns 999, 998, 997
  first. To sort on the computed column, write the `order_by` after the projection:
  `.actor | 1000-.actor_id:actor_id | order_by(.actor_id)`. An `order_by` on a name that only the
  projection defines, such as `order_by(.n-) | .customer_id, count:n | group_by(.customer_id)`,
  still sorts on that result column.
- ☢️ [#1606]: An SLQ `order_by` on a column that the projection reads sorts on that column, where a
  result column's name differs from the column's only in case. For example,
  `.actor | 1000-.actor_id:ACTOR_ID | order_by(.actor_id)` sorted on the computed `ACTOR_ID` column
  on SQLite, MySQL, SQL Server, Oracle and DuckDB, and returned 800, 801, 802 first. It now sorts
  on the table's `actor_id` on every database, as it did on Postgres and ClickHouse, and returns
  999, 998, 997 first. To sort on the computed column, write `order_by(.ACTOR_ID)`.
- ☢️ [#1606]: An SLQ `order_by` that precedes a grouped projection sorts on the group key that it
  names, where the projection gives the key's name to an aggregate. For example,
  `.payment | group_by(.customer_id) | order_by(.customer_id-) | count:customer_id` sorted on the
  count, and returned 46, 45, 42 first. It now sorts on `customer_id`, and returns 19, 22, 25
  first. To sort on the count, write the `order_by` after the projection.
- ☢️ [#1606]: An SLQ `order_by` on a group key sorts on the key, where an aggregate's alias differs
  from the key's name only in case, wherever the `order_by` is written. For example,
  `.payment | group_by(.customer_id) | count:CUSTOMER_ID | order_by(.customer_id-)` sorted on the
  count on SQLite, MySQL, SQL Server, Oracle and DuckDB, and returned 46, 45, 42 first. It now
  sorts on `customer_id` on every database, as it did on Postgres and ClickHouse, and returns 19,
  22, 25 first. To sort on the count, write `order_by(.CUSTOMER_ID-)`.
- [#1586]: `sq diff --data` diffs at most 16 tables at once, as `sq diff` already did for the
  schema. It used to query every table at once, so diffing two 100-table sources ran about 200
  queries at the same time. Set [`tuning.errgroup-limit`](https://sq.io/docs/config#tuningerrgroup-limit)
  to change the limit.

- [#1365]: JSON output writes an invalid UTF-8 byte in a string as the replacement character `�`
  itself, instead of the escape `\ufffd`, as Go's `encoding/json` does. Both decode to the same
  string.
- [#1442]: [`sq.io/install.sh`](https://sq.io/docs/install#quick-install) now serves the
  `install.sh` attached to the latest release, instead of the copy on the `master` branch, so
  changes to the script ship with a release.
- ☢️ [#1518]: `make build` and `make install` no longer build SQLite with ICU, matching the release
  binaries. This only affects builds from the `Makefile`, such as MacPorts: SQLite's `upper()`,
  `lower()` and `LIKE` now handle case for ASCII letters only, and `REGEXP` is not available. We
  intend to add ICU support back once it can be made to work on all of `sq`'s release platforms.
- ☢️ [#1686]: `sq` now locks its config and ingest cache with the operating system's file
  locking. On a filesystem that doesn't support it, such as an NFS mount without lock support,
  commands that take the config lock, such as [`sq add`](https://sq.io/docs/cmd/add),
  [`sq config set`](https://sq.io/docs/cmd/config-set) and
  [`sq cache clear`](https://sq.io/docs/cmd/cache-clear), and queries of document sources such
  as CSV, JSON and Excel, now fail with `file locking not supported`. They previously worked.
- [#1699]: `\`, `[`, `]` and `` ` `` are now escaped with a backslash in column names and text
  values in [`--markdown`](https://sq.io/docs/output#markdown) output, and in
  `sq inspect --markdown` text such as table comments, check constraint clauses and `--dbprops`
  values. These characters now render as themselves, so text from the data can no longer render as
  an image, as inline code, or as a link written in Markdown link syntax. Other Markdown, such as
  `*` for emphasis, is not escaped, and a renderer such as GitHub's can still show a bare URL as a
  link. The raw Markdown has the extra backslashes. For example, a DuckDB `--dbprops` value of
  `[]` is now written as `\[\]`.
- [#1830]: `sq` handles SIGTERM, as sent by `kill`, `timeout` or `docker stop`, the same as Ctrl-C:
  it cancels the command, removes its temp files, prints `sq: canceled` and exits 1. It previously
  exited at once, without a message.
- [#1956]: In [text](https://sq.io/docs/output#text) output, when table columns are lined up, a
  symbol that has an emoji form and is one column wide on its own, such as ❤ or ☺, now counts as two
  columns wide when it is followed by the emoji variation selector U+FE0F, as in ❤️ or ☺️. It
  counted as one column before. iTerm2, Ghostty and the IntelliJ terminal draw it two columns wide,
  so columns now line up there. Terminal.app, the VS Code terminal and Orca draw it one column wide,
  so in those, the columns after such a value are out of line by one column for each such emoji in
  it.

### Fixed

- [#1792]: Fixed opening a configured scratch database whose location contains a secret
  placeholder such as `${env:SCRATCH_DSN}`. (🫡: [@MentalOfCrow](https://github.com/MentalOfCrow))
- [#1507]: Fixed hostname resolution in Homebrew builds of `sq` on macOS and Linux. On macOS,
  `sq` now honors per-domain DNS settings, such as those used by VPNs. On Linux, `sq` can use
  Name Service Switch (NSS) modules that glibc can load. Homebrew removed the `netgo` build tag in
  [Homebrew/homebrew-core#332313](https://github.com/Homebrew/homebrew-core/pull/332313).
  To get the fix on an existing `0.56.1` installation, run `brew update` followed by
  `brew reinstall sq` to install the rebuilt bottle.
- [#1963]: [`sq ls`](https://sq.io/docs/cmd/ls) now keeps quoted connection fields containing
  slashes or escaped quotes and masks credentials in embedded connection strings. On Windows,
  short locations also keep the server name in SQL Server instances such as `db\SQLEXPRESS`.
- [#1846]: When Cobra cannot parse flags for the command being completed, sq now reports
  the error on stderr and in `BASH_COMP_DEBUG_FILE` without echoing the arguments.
- [#1777]: `--src.schema SCHEMA` failed when the source's config had a `catalog`, on a driver
  without catalogs (SQLite, rqlite, MySQL, MariaDB, ClickHouse and Oracle), with an error such as
  "catalog mechanism not supported" or "catalog {other} doesn't exist or not referenceable". Queries
  ignore the config catalog on those drivers, so the flag now skips the catalog check there.
- [#1913]: On Oracle before 23ai, when `sq` identifies a rejected SELECT alias in `group_by` or
  `having`, it reports the running and required versions alongside `ORA-00904`. Oracle queries
  also preserve text such as `FROM "A" AS "B"` in string literals inside subqueries. Previously,
  `sq` could remove the `AS` from the string when rendering table aliases.
- [#1918]: On MySQL and MariaDB, `rownum()` in a join condition now reports an error. Previously
  the query could crash, or silently return no matches when the join followed `unique` or a row range.
- [#1904]: [`sq inspect --yaml`](https://sq.io/docs/inspect) and `sq --render-sql --yaml` now preserve
  control characters in strings. Some strings previously changed value or contained invalid YAML
  escapes.
- [#1859]: sq now masks passwords containing slashes in MySQL DSNs. Redacting a location no
  longer reads files when given a relative path.
- [#1561]: PostgreSQL connection string parse errors no longer show part of a password
  containing an unescaped `@`.
- [#1561]: Fixed redaction of resolved connection strings in PostgreSQL and SQL Server debug
  logs and in [`sq diff --overview`](https://sq.io/docs/diff).
- [#1860]: Fixed how sq quotes backslashes in SLQ strings and `--arg` values on MySQL,
  MariaDB, and ClickHouse. The fix works with or without `NO_BACKSLASH_ESCAPES` on MySQL
  and MariaDB. On MySQL, a `JSON_VALUE()` path containing a backslash that previously
  worked with `NO_BACKSLASH_ESCAPES` can now fail with error 1064 (see [#1915]).
- [#1814]: Getting the size of a remote source could hang when the download's only reader had
  closed before the download finished. It now fails at once, since no reader is left to finish
  the download. (🫡: [@jaden2dev](https://github.com/jaden2dev))
- [#1893]: Restored source and schema suggestions after `--arg NAME VALUE`,
  including when the value began with a dash. Fixed command routing for grouped
  short flags such as `-Mo out`. [`sq help`](https://sq.io/docs/cmd/help) accepted
  command names and suggested them during completion. Completion left the file
  named by `--output` untouched and omitted query bindings from parse errors.
- [`sq slq`](https://sq.io/docs/cmd/sq) and `sq` now accept the same forms of `--arg` before
  or after a query. Previously `sq slq --arg name TOM` failed with `invalid --arg value`.
  You can also put `--arg name TOM` before `slq`. After `--`, `sq` now treats `--arg` as query
  text, as `sq slq` already did. A variable value such as `--config` could make `sq` load a
  different config and query the wrong source. It now stays a literal value.
- [#698]: `sq add` without `--handle` failed with `unable to suggest a handle` for a location whose
  password is a `${...}` placeholder, such as `postgres://alice:${env:PGPASS}@localhost/sakila`. It
  now suggests a handle, as it does for a literal password.
- [#1803]: `--src.schema` on a CSV, TSV, JSON or Excel source failed with an internal error, such
  as `driver *csv.driveri is not of type <nil>`. A document source has no schemas of its own, so
  `sq` now rejects the flag with an error that names the source, such as
  `@csv: driver {csv} does not support --src.schema`. For a query or `sq sql`, when data is
  piped on stdin and `--src` isn't given, `--src.schema` now applies to `@stdin`, the active source,
  so a query can use it on a SQLite or DuckDB database piped in. Before, it applied to the
  configured active source, or failed if there was none. And when a query doesn't read the active
  source, as in `sq --src.schema=acme '@other.orders'`, the flag now applies to the source the
  query reads. Before, it applied to the active source, and the query silently read the other
  source's default schema. If such a query reads more than one source, the flag is rejected
  as ambiguous.
- [#1828]: When a download of a remote source was canceled, a response that arrived after the
  cancellation could be reported as a success if the HTTP header timer hadn't fired yet. `sq` now
  discards such a response and returns the cancellation's cause.
- [#1834]: Shell completion failed when a global flag came before the command, as in
  `sq --config ~/.config/sq-work inspect @<TAB>`, which offered no completions. With only global
  flags before it, `sq --config ~/.config/sq-work <TAB>` now offers command names, as `sq <TAB>`
  does. And `sq --config ~/.config/sq-work completion bash` now runs instead of failing as a query.
  A query whose `--arg` value is a command name, as in `sq --arg name ls '.actor'`, failed with
  `unknown flag: --arg`, because `sq` took the value for the command. It now runs.
- [#1816]: [`sq add`](https://sq.io/docs/cmd/add) stopped exposing credentials in file detection
  errors and logs when a connection string was mistaken for a local path. `sq add` errors and
  source logs now also omit credentials in remote file URLs. `sq` recognizes HTTP and HTTPS
  schemes regardless of capitalization. If an unescaped password could become part of a
  suggested handle, `sq add` uses a name like `@source` and logs a warning if logging is enabled.
  `sq add` and [`sq ls`](https://sq.io/docs/cmd/ls) mask the entire ambiguous URL as `xxxxx` in
  redacted output, including the JSON and YAML `location` field. This also applies to existing
  sources with explicit handles. ClickHouse parse errors omit credentials, and default port
  logs show the handle and port without the connection URL.
- [#1561]: Short source locations exposed `token` and `access_token` values in keyword connection
  strings. Both values are now masked when displayed.
- [#1702]: Fixed [`sq inspect --markdown`](https://sq.io/docs/inspect#--markdown) table of
  contents links on GitHub for non-ASCII table names and headings that share an anchor.
  (🫡: [@pfalor](https://github.com/pfalor))
- [#1758], [#1805]: `sq inspect`, `sq diff`, and other commands that read metadata hung when
  [`conn.max-open`](https://sq.io/docs/config#connmax-open) was `1`: on SQLite for a table, view,
  or virtual table with an untyped column, on DuckDB for any table, and on ClickHouse when
  inspecting a source.
- [#1583], [#1604]: SLQ could count or filter rows before an earlier `unique` or row range
  took effect. On Sakila, `.actor | .first_name | unique | count` returned 200. It now
  counts the 128 distinct first names. On SQLite,
  `.actor | order_by(.actor_id) | .[0:5] | where(.actor_id > 3) | .actor_id`
  returned IDs 4 through 8. It now filters the first five actors and returns IDs 4 and 5.
  `sq` uses [subqueries](https://sq.io/docs/query#subqueries) where needed for built-in
  aggregates, filters, sorts, joins, column selections and `rownum()`.
  [`--render-sql`](https://sq.io/docs/cmd/sq#render-sql) shows the generated SQL.
  [Proprietary aggregates](https://sq.io/docs/query#proprietary-functions) can still
  ignore a range.
- [#1606]: A filter, sort or selection that reads a column dropped by a subquery now
  reports an error. For example, `.payment | .customer_id | unique | where(.amount > 10)`
  used to filter the payments before `unique`. Move the filter earlier to keep that behavior,
  as in `.payment | where(.amount > 10) | .customer_id | unique`. Likewise,
  `.actor | .actor_id | .[0:3] | .last_name` used to return surnames. Include `.last_name`
  in the selection before the range to use it afterward.
- [#1606]: A selection followed by a filter can preserve the
  [sort order](https://sq.io/docs/query#sorting) even when the output omits a sort column.
  If a sort key can't reach a later range or `rownum()`, the query reports an error. For
  example, the second `unique` drops `.length` in
  `.film | .title, .length | unique | order_by(.length) | .title | unique | .[0:3]`.
- [#1606]: In a [join after a subquery](https://sq.io/docs/query#joins-after-a-subquery),
  qualify columns from the joined table, as in
  `.payment | .customer_id | unique | join(.customer:c, .customer_id) | .customer_id, .c.first_name`.
  Select the join's columns before another `unique` or range. Cross-source joins must
  come before any step that requires a subquery. If a subquery selects every column of a
  join, only the left table's columns can be qualified outside it. MySQL, MariaDB and SQL
  Server reject such a subquery if column names repeat. Select the columns explicitly,
  as in `.actor | join(.film_actor, .actor_id) | .actor.actor_id, .film_id | .[0:5] | count`.
- [#1653]: SLQ `rownum()` didn't follow an `order_by` on a result column's alias. For example,
  `.actor | 1000-.actor_id:k, rownum():rn | order_by(.k)` numbered its rows in another order on
  SQLite, and failed on Postgres, SQL Server and Oracle. This query now numbers rows in the order of
  `k` on those databases. See the [`rownum()` limitations](https://sq.io/docs/query#rownum)
  for MySQL and MariaDB and for nondeterministic sort expressions.
- [#1606]: An SLQ `order_by` or `having`, or a `group_by` that follows its projection, on a result
  column whose name differs from another result column's only in case used the other column on
  some databases, and failed on others. For example,
  `.actor | .actor_id:x, 1000-.actor_id:X | order_by(.X)` sorted on `x` on SQLite, and failed on
  SQL Server and Oracle. Each now uses the column that it names.
- [#1606]: An SLQ `order_by` on a name that two result columns share, as in
  `.actor | .actor_id, count_unique(.first_name):actor_id | group_by(.actor_id) | order_by(.actor_id-)`,
  failed as ambiguous on Postgres, SQL Server, ClickHouse and Oracle. It now sorts on the first of
  the two.
- [#1606]: An SLQ `order_by` that sorts on a column twice, as in
  `.actor | order_by(.actor_id-, .actor_id)` or `.actor | .actor_id:z | order_by(.z-, .actor_id)`,
  failed on SQL Server with `A column has been specified more than once in the order by list`.
  The later term can't change the order of the rows, so it's now left out of the `ORDER BY`.
- [#1606]: In a join, an SLQ `order_by`, `group_by` or `having` that named a column without its
  table failed as ambiguous, if more than one of the tables has a column of that name. Where the
  projection or the `group_by` names that column with one table, as in
  `.payment | join(.customer, .payment.staff_id == .customer.customer_id) | group_by(.customer.customer_id) | order_by(.customer_id-) | .customer.customer_id:k, count:n`,
  the name now refers to that table's column.
- [#1606]: On ClickHouse, an SLQ `having` on a group key filtered on a computed column instead, if
  the projection gave that column the key's name, as in
  `.payment | group_by(.customer_id) | having(.customer_id > 590) | 1000-.customer_id:customer_id, count:n`.
  It now filters on the key, as on the other databases.
- [#1606]: On ClickHouse, an SLQ `group_by` on a column whose name the projection gives to an
  aggregate failed, as in `.payment | count:customer_id | group_by(.customer_id)`. It now groups by
  the table's column, as on the other databases.
- [#1606]: An SLQ `group_by` on a constant result column, after `unique` or a row range, failed on
  SQL Server, as in `.actor | .actor_id | unique | count:n, 1:g | group_by(.g)`. If a column had
  the constant's name, as in
  `.actor | .actor_id | unique | count:n, 1:actor_id | group_by(.actor_id)`, the query grouped by
  that column on every database but ClickHouse. A constant doesn't split the rows into groups, so
  both now return one row, with a count of 200.
- [#1568]: `sq diff`, without `--data`, failed with an error on DuckDB, SQL Server, ClickHouse and
  Oracle when a table existed in only one source, both for a table diff, such as
  `sq diff @a.actor @b.actor`, and for a diff of two sources, such as `sq diff @a @b`. The table is
  now treated as empty, as on the other databases. For a table the user has no privileges on,
  `sq diff` and `sq inspect` now report the permission error on SQL Server and ClickHouse. On
  Oracle, such a table fails as a missing table does, so `sq diff` treats it as empty. See
  [tables you can't read](https://sq.io/docs/diff#row-matching). On DuckDB and ClickHouse, with a
  schema override, `sq inspect @source.table` and a table diff now read a table in the override
  schema, as queries do, rather than a table of the same name in the default schema.
- [#1018]: On SQL Server, `sq inspect` and listing tables, schemas or catalogs could fail with
  "chosen as the deadlock victim" (error 1205) while another session was creating or dropping
  tables. These catalog reads are now retried, as the per-table metadata reads already were.
- [#1795]: On ClickHouse, `sq inspect` could list a table with no columns when another session
  dropped the table, or dropped and re-created it, while `sq` was reading the schema. A dropped
  table is now left out, and `sq inspect @source.table` reports that it wasn't found. A
  re-created table is listed with its new columns.
- [#1815]: On SQLite, `sq inspect` of a source could fail with "no such table" when another process
  or connection dropped a table with an untyped column while `sq` was reading the schema. The
  dropped table is now left out.
- [#1647]: An SLQ `== null` or `!= null` comparison followed by
  [`||`](https://sq.io/docs/query#operators), such as
  `where(.return_date == null || .rental_id == 1)`, rendered as `= NULL` or `!= NULL`, which is
  never true, so a `where` or join silently left out rows it should have returned. It now renders
  as `IS NULL` or `IS NOT NULL`. `||` now binds looser than `&&` and the comparison operators, as
  `OR` does in SQL.
- [#1647]: An SLQ comparison with a parenthesized null, such as `where(.return_date == (null))`,
  rendered as `IS (NULL)`, and a comparison with a one-argument function of null, such as
  `.x != _abs(null)`, rendered as `IS NOT abs(NULL)`. Every database but SQLite and rqlite rejected
  that SQL. These now render as `IS NULL` and `!= abs(NULL)`. On SQLite and rqlite, which ran the
  old SQL, such a function comparison now uses `=` or `!=` instead of `IS` or `IS NOT`, so it can
  return different rows: `.x != _abs(null)` used to match every row where `x` isn't null, and now
  matches none. Use `== null` or `!= null` to test for null.
- [#1654]: An SLQ comparison with `null` on the left, such as `where(null == .return_date)`,
  rendered as `NULL = "return_date"`, which is never true, so the query returned no rows. It now
  renders as `"return_date" IS NULL`, the same as `.return_date == null`. Likewise, `null != .x`
  renders as `"x" IS NOT NULL`.
- [#1659]: An SLQ comparison whose operand is itself a comparison, such as
  `where(.actor_id < 5 == .actor_id < 3)`, rendered flat, as `"actor_id" < 5 = "actor_id" < 3`.
  MySQL, MariaDB and ClickHouse grouped that differently from SQLite and returned different rows,
  and DuckDB, Postgres, SQL Server and Oracle rejected it. The inner comparisons now render in
  parentheses: `("actor_id" < 5) = ("actor_id" < 3)`. SQL Server still rejects it, since it has no
  boolean values. Comparing a number with a comparison, as in `.actor_id == 1 < 2`, now keeps that
  grouping too, but its result still depends on the database: Oracle 23ai and later treat any
  non-zero number as true and return every row, and Postgres and SQL Server reject it. Oracle before
  23ai has no boolean values in SQL.
- [#1685]: SLQ bitwise operators mixed with each other or with arithmetic, such as
  `.actor_id & 6 << 1` or `.actor_id & 1 + 2`, rendered flat. MySQL and MariaDB bind `<<` tighter
  than `&`, and SQL Server puts `<<`, `>>` and `&` at the level of `+` and `-`, so they returned
  different rows from SQLite. The inner expression now renders in parentheses:
  `("actor_id" & 6) << 1` and `"actor_id" & (1+2)`.
- [#1685]: An SLQ `*`, `/` or `%` with an operand that starts with a sign misbehaved on SQL
  Server, which binds a sign looser than `*`, `/` and `%`. `.actor_id % -100 * 10` returned
  different rows, because SQL Server read the flat `"actor_id" % -100*10` as
  `"actor_id" % -(100*10)`. For `actor_id` 2, `-.actor_id * 1073741824` failed with an arithmetic
  overflow where other databases returned `-2147483648`, because SQL Server read it as
  `-("actor_id"*1073741824)`. The operand now renders in parentheses: `"actor_id" % (-100)*10` and
  `(-"actor_id")*1073741824`.
- [#1748]: When a source's config had a `catalog`, SLQ added it to every table name, even on MySQL,
  MariaDB, ClickHouse, Oracle, SQLite and rqlite, whose SQL can't qualify a table name with a
  catalog. The query could fail, as in `` `def`.`actor` `` on MySQL, or on Oracle could read a table
  from the schema named by the catalog. On those drivers, the catalog no longer appears in table
  names. On ClickHouse, a `catalog` that named a database other than the source's no longer selects
  that database; use `--src.schema` instead.
- [#1643]: Two `sq` commands running at the same time with the same config shared a temp dir, and
  the first to exit deleted it, so the other could fail with `no such file or directory`, for
  example in a cross-source join. Each `sq` process now uses its own temp dir.
- [#1830]: When the reader of `sq`'s output exited early, as in `sq ... | head`, `sq` exited
  without removing its temp files. It now removes them, and still exits with status 141, with no
  message.
- [#1830]: A failed write of the output, such as to a full disk, could be ignored, and `sq` exited
  0: for most output formats when stdout was redirected to a file, and for `--text`, `--raw` and
  `--xlsx` output with `--output`. The command now fails.
- [#1841]: When inserting query results with `--insert`, a failed insert, such as one that violates
  a `CHECK` constraint, wasn't reported until the source query returned its next row, so `sq` hung
  if that row was slow to arrive or never arrived. The insert error is now reported at once.
- [#1579]: The SLQ [`count_unique`](https://sq.io/docs/query#count_unique) function, which counts
  the distinct values of a column, failed with `unexpected 'count_unique'`. It had been broken since
  `v0.36.2`.
- [#1601]: An SLQ query with characters that no token accepts, such as the non-ASCII bare name
  `.日本`, reported several errors: the first blamed the `.`, and the last was a spurious
  `unexpected end of input`. It now reports one error, `unexpected '日本'`, at those characters. A
  combining mark is reported with the character it's drawn on, so a decomposed `é` is reported as
  `é`, not as a lone accent.
- [#1542]: The SLQ error caret now lines up after wide characters such as CJK, and a wide token is
  underlined across all of its columns. Tabs in the query are shown as spaces, to 4-column tab
  stops, so the caret lines up after a tab, or under one, whatever the terminal's tab width. A
  control character in the echoed query, such as a carriage return inside a line, a backspace or
  an escape, is shown as a symbol, such as `␍`, instead of moving the cursor or coloring the text.
- [#1648]: The one-line summary of an SLQ syntax error shows a control character in the offending
  text as a symbol too, as the echoed query does, and so does the message above the stack trace
  with `--error.stack`. A carriage return no longer sends the cursor back to overwrite
  `sq: syntax error`, a line feed no longer splits the summary, and an escape no longer starts a
  control sequence.
- [#1592], [#1661]: On rqlite, [`sq sql`](https://sq.io/docs/cmd/sql) reported the wrong number
  of rows affected for a statement that changes no rows, such as `CREATE TABLE`, `DROP TABLE` or
  `PRAGMA`. It showed the count of the last `INSERT`, `UPDATE` or `DELETE` on the rqlite server,
  which could have been another client's. Such a statement now reports 0 rows affected.
- [#1483]: SQLite and rqlite columns declared with a space before the parenthesis, such as
  `DECIMAL (10,2)` or `DATETIME (6)`, now report their kind, instead of `unknown`.
- [#1483]: In JSON ingest, an empty string that followed a field widened from a number to text was
  stored as NULL. It is now kept as an empty string. In JSONL ingest, such a field wasn't widened
  at all, and a query of it failed. It is now widened to text, as in JSON.
- [#1388]: SQL Server and DuckDB UUID values were returned as raw bytes. They are now canonical
  lowercase text, such as `01234567-89ab-cdef-0123-456789abcdef`.
- [#1825]: Text and YAML output printed a `TIME` of midnight, `00:00:00`, as `NULL` on DuckDB and
  SQL Server. A `DATE` of `0001-01-01`, and a `DATETIME` or `TIMESTAMP` of `0001-01-01 00:00:00`,
  printed as `NULL` too, on DuckDB, SQLite, Postgres, SQL Server, MySQL, MariaDB and Oracle. These
  values now print as themselves, as they already did in JSON and CSV. Some values that aren't
  real dates are read as `0001-01-01`, and now print that way in text and YAML too, as they already
  did in JSON: a legacy zero date such as `0000-00-00` on MySQL and MariaDB ([#1826]), and text
  that isn't a valid date in a SQLite column declared `DATE`, `DATETIME` or `TIMESTAMP` ([#1832]).
- [#1775]: `sq diff --data` didn't report a change in a column that comes after a time or decimal
  column whose values match, such as `payment_date` after `amount` in Sakila's `payment` table. It
  treated the two rows as equal, so when that was the only change, it exited 0. It now compares
  every column. It also no longer reports identical rows as changed when they hold a `NaN` float
  value.
- [#1843]: `sq diff --data` didn't report a time value whose UTC offset changed but whose instant
  didn't, such as `2024-01-01T12:00:00+01:00` and `2024-01-01T13:00:00+02:00`. The two values
  print differently by default, and the change is now reported.
- [#1847]: When a changed row printed the same in both tables, such as a time that changed by less
  than `format.datetime` shows, the output and exit status of `sq diff --data` depended on the
  output format. The `text`, `csv` and `tsv` formats printed the row as removed and added, and
  exited 1. The other formats, such as `json`, didn't report the row as changed, and exited 0
  unless the diff reported something else. So did a removed row and an added row that printed the
  same, such as in `jsona`, which leaves out column names, for tables with their columns in a
  different order. Every format now exits 1, and in most cases prints such rows as removed and
  added (see [`--format`](https://sq.io/docs/diff#--format)).
- [#1847]: `sq diff --data` could drop output when a rendered line exceeded
  `tuning.scan-buffer-limit`. It now prints the complete diff, including with color enabled.
- [#1483]: `--insert` of a NULL, or of an empty value into a non-text column, into a DuckDB
  table, e.g. via [`sq sql --insert`](https://sq.io/docs/cmd/sql) or `sq --insert`, hung with no
  output. It now inserts NULL.
- [#1483]: In JSON ingest, a whole-number value such as `4.0` that followed integer values changed
  the field's kind from `int` to `float`. It now stays `int`, as in JSONL.
- [#372]: On Windows, shell completion of a file path for
  [`sq add`](https://sq.io/docs/cmd/add) stopped after the first directory: completing
  `sqlite3://data/` offered no files. The
  [PowerShell completion docs](https://sq.io/docs/cmd/completion-powershell) now explain how to
  set up completion, and why a handle must be written as `` `@sakila `` or quoted in PowerShell.
- [#947]: `sq diff --data` hung when a table existed in only one of the two sources. That table is
  now treated as empty, so its rows are shown as removed or added. This also affected diffing two
  whole sources, such as `sq diff @a @b --data`, whenever they had different tables.
- [#1459]: The `mysql` client in the `sq` container image can now connect to MySQL 8.0 and later.
  It previously failed with `Plugin caching_sha2_password could not be loaded`.
- [#1444]: [`install.sh`](https://sq.io/docs/install#quick-install) now installs `sq` when it finds
  Nix. It previously ran `nix-shell -p sq`, which opens a temporary shell with `sq` on its `PATH`
  and installs nothing, so `sq` was gone once that shell exited. It now installs with whichever of
  `nix-env` and `nix profile` manages your profile. For a new profile, it uses `nix-env` if a
  `nixpkgs` channel is set up, and `nix profile` if not.
- [#1463]: On Windows, when reading a source failed partway through a cross-source join, `sq` could
  fail to delete the join's temporary database file, because the file was still open.
- [#1506]: When ingesting an XLSX file failed partway, or was interrupted with Ctrl-C, `sq` could
  close and delete the ingest database while still writing rows to it. On Windows, the delete could
  fail because the file was still open.
- [#1478]: [`sq add`](https://sq.io/docs/cmd/add) and [`sq ls`](https://sq.io/docs/cmd/ls) showed a
  garbled location for a source whose password is a
  [placeholder](https://sq.io/docs/secrets#placeholders), such as
  `postgres://alice:${env:xxxxx@db/sakila`. They now show `alice@db/sakila`, as for any other
  source.
- [#1711]: [`sq add`](https://sq.io/docs/cmd/add) and [`sq mv`](https://sq.io/docs/cmd/mv)
  accepted a handle in a group named after a reserved handle, such as `@stdin/archive`, and
  `sq mv` also accepted a reserved handle itself, such as `@stdin`. Once such a source existed,
  every command with piped input failed, with an error such as
  `conflict: handle @stdin clashes with existing group "stdin"`. Both commands now reject these
  handles. Existing sources still load, and can be moved to another group with `sq mv`.
  (🫡: [@tonycoder-hub](https://github.com/tonycoder-hub))
- [#1415], [#1481]: More ingest bugs that stored wrong values, failed the ingest, or caused scan
  errors in queries.
  (🫡: [@lee3Q](https://github.com/lee3Q))
  - A JSON, JSONL or JSONA integer above 2^53, such as `9007199254740993`, was silently rounded,
    here to `9007199254740992`. It is now stored exactly in an integer column.
  - A value after the first [`ingest.sample-size`](https://sq.io/docs/config#ingestsample-size)
    rows that didn't fit its column, such as `1.5` in a column of integers, made every query of a
    CSV, TSV, JSONL, JSONA or Excel source fail with a scan error. The column's type now changes to
    fit the value. Other values in that column can still change. For CSV, TSV, JSONA and Excel, the
    type changes once the whole source is read, so a value before or after it, such as `0001`, can
    become `1`. For JSON and JSONL, the type changes at once, so only the values before it can
    change: `9007199254740993` after `1.5` becomes `9007199254740992.0`. A larger
    `ingest.sample-size` avoids that. A JSON file with more objects than the sample also no longer
    has its integer columns typed as `float`.
  - A CSV, TSV, JSONA or Excel column of `yes` and `no` values (or `on`/`off`, `y`/`n`) was typed as
    `bool`, but queries that returned the column failed with a scan error. The values are now stored
    as `true` and `false`.
  - A CSV, TSV or JSONA column of dates in more than one layout, such as `2025-01-01` and
    `2025/01/02`, failed the ingest. It is now typed as `text`.
  - A CSV, TSV, JSON, JSONL or JSONA column of numbers with an `Inf` value was typed as `decimal`,
    and every query of the source then failed. It is now typed as `text`, as is any column of
    numbers with an `Inf`, `Infinity` or `NaN` value. ☢️ A column such as `1e5`, `2.5e3`, `NaN` was
    typed as `float`, and is now `text`.
  - A CSV, TSV, JSON, JSONL or JSONA column with a value such as `1p2` (a base-2 exponent, which Go
    accepts as a number), or a number too large for a float, such as one of 309 digits, was typed
    as `decimal`, and every query of the source then failed. It is now typed as `text`. ☢️ So is a
    column such as `1e3`, `1_000e2`, with a Go digit separator, which was typed as `float`.
- [#1485]: JSON and JSONL ingest typed a column of dates, datetimes, times or `yes`/`no` values,
  but didn't convert its values to that type, as CSV, TSV, JSONA and Excel ingest do.
  (🫡: [@emreocell](https://github.com/emreocell))
  - A date in a layout other than `2025-01-02`, such as `Jan 2, 2025`, read back as `0001-01-01`,
    and a datetime in some other layouts, such as `Mon Jan  2 15:04:05 2006`, as
    `0001-01-01T00:00:00Z` (both `NULL` in text output). These now read back as `2025-01-02` and
    `2006-01-02T15:04:05Z`.
  - A column of `yes` and `no` values (or `on`/`off`, `y`/`n`) was typed as `bool`, but a query
    that returned the column then failed with a scan error. The values are now stored as `true` and
    `false`.
  - ☢️ A time such as `2:30 PM` is now stored as `14:30:00`, as it already was for CSV, TSV, JSONA
    and Excel.
  - ☢️ If a value after the first
    [`ingest.sample-size`](https://sq.io/docs/config#ingestsample-size) rows changes such a column
    to `text`, the values before it keep their converted form: `Jan 2, 2025` reads back as
    `2025-01-02`, and `2025-01-02T10:00:00Z` as `2025-01-02 10:00:00+00:00`. For a JSON file, these
    values previously read back as given. A larger `ingest.sample-size` avoids that.
- [#1487]: Quoted SLQ selectors and aliases (such as `."a\"b"` or `:"c\\d"`) now decode JSON-style
  backslash escapes instead of stripping only the outer quotes, so column and table names containing
  `"`, `\`, or Unicode escapes resolve and sort properly. The column header of a string literal
  such as `"_a"` also keeps its leading underscore, rather than showing `a`.
- [#1537]: [`sq add`](https://sq.io/docs/cmd/add) could show a password in its error message for
  an invalid location: for example, when the username contains a space
  (`postgres://alice smith:pw@db/sakila`), or when the port is out of range. The password is now
  shown as `xxxxx`.
- [#1561]: [`sq add`](https://sq.io/docs/cmd/add) showed a password in its error message for an
  invalid location when the password was in a query parameter such as `sslpassword` or
  `access_token`, as in `postgres://alice@db:99999999999999999999/sakila?sslpassword=pw`. The
  password is now shown as `xxxxx`. `sq add -p` could also show such a location, with its password,
  when the location wasn't a valid URL. It no longer shows the location.
- [#1498]: `sq diff --data` hung on a table whose name contains `"`. It
  now compares that table like any other, as well as tables whose names contain `\`.
- [#1498]: `sq diff --data` treated a table as empty when the source listed it but querying it
  failed as not found, such as a SQLite view of a dropped table. When the other side was also empty
  or missing, `sq diff` reported no differences and exited 0 without comparing the table. It now
  reports an error and exits 2. This affected `sq diff @a @b --data` and `sq diff @a.t @b.t --data`.
  For `sq diff @a.t @b.t` on SQLite, rqlite and DuckDB, a name that differs from a listed table
  only in case counts as listed, since those databases resolve such names to the same table.
  Likewise, diffing a table that exists in neither source, such as `sq diff @a.nope @b.nope`,
  exited 0, and now exits 2.
- [#1610]: `sq diff --data` (or `--all`) hung comparing two tables of one source whose
  `conn.max-open` is 1, such as `sq diff --data @s.a @s.b`, when the tables had more rows than
  `tuning.record-buffer`. Comparing two existing tables of one SQL database source with this limit
  now exits 2, whatever the size of the tables. This also applies when comparing a source with
  itself if it has tables to compare. A comparison with one missing table can still run with one
  connection. Diffing two whole sources, such as `sq diff @a @b --data`, could also hang when both
  sources' connection limits were lower than the number of tables compared at once. The diff
  now bounds concurrent two-sided reads using the live pool limits, or half the limit when both
  sides share one pool.
- [#1534]: A SQLite or rqlite table or view whose name starts with `sqlite`, in any case, followed
  by more characters, such as `SQLiteInfo` or `sqlite1data`, was left out of the source's table
  list. `sq diff @a @b --data` skipped it, and reported no differences when its rows differed. Shell
  completion didn't offer it, and for SQLite, [`sq inspect`](https://sq.io/docs/inspect) of a table
  didn't show a foreign key declared on it. Only SQLite's own `sqlite_` tables are now left out.
- [#1563]: Without `--data`, `sq diff` treated a table as missing when the source listed it, but
  `sq` couldn't read its metadata, such as a SQLite view whose underlying table was dropped. The
  table was shown as all added or all removed, or not at all when both sources had it, in which case
  `sq diff @a @b` exited 0. `--overview` also showed such a source as empty. It now reports an error
  and exits 2, as `sq diff --data` does. And when an error stopped `sq diff`, it sometimes printed
  only `canceled`: it now prints the error.
- [#1586]: `sq diff --data` could report no differences, and exit 0, when reading a table failed
  partway through, after the rows read so far had matched: for example, a SQLite view whose second
  row fails to compute. It now reports the error and exits 2.
- [#1598]: `sq diff --data` could report differences between identical tables, or pair unrelated
  rows, when the tables have no usable primary key and their rows are compared by position. On
  Postgres, this happened with a table larger than a quarter of `shared_buffers` (32 MB by default)
  after an earlier read of the table stopped partway, such as a `sq diff` that stopped at `--stop`,
  and on a server set up to read tables with parallel scans. On ClickHouse, it happened with any
  table stored in more than one part, or in one large part. `sq diff` now reads such tables in an
  order that repeats from one read to the next. On ClickHouse, that means sorting the table, so a
  diff of a large table can now fail with an error from ClickHouse, such as when the sort exceeds
  the server's memory limit, and two ClickHouse tables with the same columns in the same order
  now line up when they hold the same rows in a different order, apart from rows that differ only
  in a column left out of the sort, such as one whose type differs between the tables. On other
  databases, such tables are still reported as different.
- [#1602]: `sq diff --data` could report a failed table read as a stopped diff: it took the row that
  failed to read for a missing row, reported a difference, and exited 1. This could happen whenever
  the diff reached its [`--stop`](https://sq.io/docs/diff#--stop) limit, which is 3 by default. It
  now reports the error and exits 2. A read that fails beyond the row where the diff stops is not
  reported, since the diff doesn't need that row. Previously, whether it was reported depended on
  timing.
- [#1487]: ClickHouse table and column names containing `\` are now quoted correctly. ClickHouse
  read the backslash as the start of an escape sequence, so `path\name` named a table containing a
  newline.
- [#1500]: Building `sq` with `make` failed on macOS with Xcode 14 or older, with
  `ld: unknown option: -no_warn_duplicate_libraries`. This broke the MacPorts `sq` port on macOS 12
  and 13 from v0.48.11 on.
- [#1501]: [`--insert`](https://sq.io/docs/output#insert) into a ClickHouse table could fail when
  the inserted columns' names held parentheses that the ClickHouse Go client can't read back from
  the column list: ones that don't pair up, such as `col)q`, that nest, such as `f((x))`, or a `(`
  after a space, such as `f (x)`. Inserting all of the table's columns, in table order, now works.
  A partial or reordered insert of such a column list fails with an error naming a column. Names
  such as `count(x)` already worked in any insert, and still do.
- [#1503]: A `sq` binary built with `make` from a clone without tags, such as one made with
  `--no-tags` or a shallow clone that stops before the last release tag, panicked on every command
  with `panic: Invalid Info.Version value`. It now reports version `v0.0.0-dev`.
- [#1505]: When an [`--insert`](https://sq.io/docs/output#insert) failed in the database, `sq`
  printed the database's error twice, such as
  `insert @d.t failed: NOT NULL constraint failed: t.u; NOT NULL constraint failed: t.u`. It now
  prints it once.
- [#1514]: [`sq diff`](https://sq.io/docs/diff) of two SQLite or rqlite sources, such as
  `sq diff @a @b --overview`, parsed both sources' table definitions at the same time, with a
  parser that isn't safe for concurrent use. This data race could corrupt the parser's shared
  state. `sq` now parses one statement at a time.
- [#1497]: An [SLQ query](https://sq.io/docs/query) with extra tokens after a complete segment
  ran without them and exited 0. For example, `@sakila.actor .first_name`, which is missing a
  `|`, returned the whole `actor` table, and `@sakila.actor; garbage` ignored everything after the
  `;`. These queries now fail with a syntax error that names the first unexpected token. An
  expression with an extra value, such as `.first_name "x"`, also fails in the parser, rather than
  producing invalid SQL. A second statement after a `;` now fails with
  `multiple statements are not supported`. A trailing `;` is still accepted.
- [#1497]: An SLQ `#` comment at the end of a query, such as `@sakila.actor # note`, failed with
  `unexpected '#'`. A comment now runs to the end of the line or of the input. A query that is only
  a comment fails with `query string is empty`. A comment also ends at the end of its query
  argument, so in `sq '@sakila.actor # note' '| .first_name'`, the `| .first_name` still applies.
- [#1497]: A number in scientific notation without a decimal point, such as `3e4`, failed with a
  syntax error.
- [#1530]: An SLQ expression that subtracts a negative number, such as `.actor_id - -1`, rendered
  `--` in the SQL, which starts a SQL comment. The rest of the query was ignored, so `sq` could
  return wrong results with no error.
- [#1544]: An empty or whitespace-only query argument made `sq` panic. `sq ''` now fails with
  `query string is empty`, and an empty argument before the query, as in `sq '' '@src.actor'`, is
  ignored.
- [#1544]: A query that started with a source handle followed by a newline or tab, such as a
  multi-line query with `@src` alone on the first line, failed with `unknown source`. It now runs.
- [#1560]: A query that started with a source handle followed directly by `|`, such as
  `@sakila|.actor`, failed with `unknown source @sakila|`. It now runs.
- [#1560]: An unknown source handle that the query didn't use, such as `@nope` in
  `@sakila.actor | @nope`, was ignored. It's now an error, `unknown source @nope`. With
  `--render-sql`, an unknown handle is now reported as `render SQL: unknown source @nope` wherever
  it appears in the query.
- [#1560]: With `--insert`, a query with an unknown source in `join()` failed only after opening the
  destination, which created an empty database file for a SQLite destination whose file didn't
  exist. The query is now checked before the destination is opened.
- [#1560]: A malformed source handle at the start of a query, such as `@1abc` or `@my-db`, is now
  reported as a syntax error instead of `unknown source`.
- [#1599]: With `--insert`, a query that failed when it ran, such as one of a table that doesn't
  exist, created an empty database file for a SQLite or DuckDB destination whose file didn't exist.
  This affected `sq --insert` and [`sq sql --insert`](https://sq.io/docs/cmd/sql). Such a
  destination is now opened only once the query's first row has been read without error, or the
  query has returned no rows, so a query that fails before then no longer creates the file. A
  query with no rows still creates the file, with an empty table. A query that fails on a later
  row still leaves an empty file, and so does an insert into the source that's being queried,
  which creates a missing file before the query runs.
- [#1599]: A command that opens a SQLite source read-only created an empty database file when the
  source's file didn't exist. That includes an SLQ query,
  [`sq inspect`](https://sq.io/docs/cmd/inspect), [`sq ping`](https://sq.io/docs/cmd/ping), and
  `sq sql` with `--readonly` or with `--insert` into another source. It now fails with
  `@handle: database file does not exist`. [`sq add`](https://sq.io/docs/cmd/add) still creates
  the file, as does any other `sq sql`, which opens its source read-write.
  ☢️ [`--src.schema`](https://sq.io/docs/source#source-override) checks the schema read-only, so a
  command that writes to a SQLite source whose file doesn't exist now fails this way when it's given
  `--src.schema`, such as `sq sql --src @new --src.schema main 'CREATE TABLE t (x INT)'`. DuckDB
  already behaved this way.
- [#1442]: On Debian-based and RPM-based systems,
  [`install.sh`](https://sq.io/docs/install#quick-install) now installs `sq` only from the `sq`
  package repository, and on RPM-based systems `yum` now verifies the repository's signature.
  Previously, if the repository couldn't be reached, it could install the distribution's unrelated
  `sq` package (Sequoia's OpenPGP tool) instead, and `yum` didn't check signatures. Rerunning
  `install.sh` on a Debian-based system also works now: it failed when replacing the repository's
  signing key.
- [#1686]: If an `sq` process was killed or crashed while holding the config lock or an ingest
  cache lock, two `sq` processes started at the same moment could both take the lock, and then
  write the config, or ingest into or clear the same cache, at the same time. And if the crashed
  process's ID was later reused by another program, `sq` treated the lock as still held: it waited
  for [`config.lock.timeout`](https://sq.io/docs/config#configlocktimeout) or
  [`cache.lock.timeout`](https://sq.io/docs/config#cachelocktimeout) and then failed with
  `locked by other process`. The operating system now releases a lock when the process holding it
  exits.
- [#1691]: `sq cache clear` with no handle deleted the whole ingest cache even while another `sq`
  process was ingesting a source into it, and another `sq` process could then ingest the same
  source at the same time. It now waits for an ingest in progress. If an ingest doesn't finish in
  time, the rest of the cache is still cleared, and the command fails. `sq cache clear @handle` now
  does the same: it previously waited up to the full timeout for each busy cache in turn, and
  stopped at the first one that timed out. Both forms now wait up to
  [`cache.lock.timeout`](https://sq.io/docs/config#cachelocktimeout) in total.
- [#1706]: `sq cache clear` could delete a source's ingest cache while another `sq` process was
  still querying it, and delete a remote source's download while another `sq` process was still
  downloading it. Likewise, another `sq` process could re-ingest a changed source into the cache
  while the old copy was still being queried. These now wait, up to `cache.lock.timeout`, for the
  other process to finish, and fail if it doesn't finish in time. Two `sq` processes no longer
  download the same remote source at the same time: the second waits for the first. While another
  `sq` process is reading a remote source, a query of the same source uses that source's ingest
  cache, if it's valid, without checking the server for a newer version. With
  [`ingest.cache`](https://sq.io/docs/config#ingestcache) off, a query no longer deletes the
  source's existing ingest cache.
- [#1773]: With [`download.cache`](https://sq.io/docs/config#downloadcache) off, a query of a
  remote source failed with `calculate file checksum`, unless the ingest cache was off too. `sq`
  now downloads and ingests the source again each time it's used, without the ingest cache.
- [#1781]: When a remote source had no cached download, `sq` accepted the server's response
  whatever its HTTP status. A `404` page, for example, was cached and ingested as the source's
  data: a query returned the page as data, or failed with an unrelated error, such as a CSV parse
  error. Such a download now fails, naming the source, as in
  `download: @remote: unexpected HTTP status: 404 Not Found`, and nothing is cached. Only a `200`
  response is accepted now, so a `203` from a transforming proxy, for example, fails too. A
  response other than `200` that an earlier version cached is no longer used.
- [#1797]: Fixed a bug where a failed download during [`sq add`](https://sq.io/docs/cmd/add) file
  type detection could trigger concurrent downloads of the same remote file.
  (🫡: [@khoipn21](https://github.com/khoipn21))
- [#1789]: Once [`sq version`](https://sq.io/docs/cmd/version) had checked for a newer version,
  `sq` stopped removing empty dirs from its cache dir, so they piled up until the whole cache was
  cleared with `sq cache clear`. For example, after `sq cache clear @grp/data`, the empty dir of the
  `grp` group stayed. `sq` now removes them again.
- [#1699]: In `sq inspect --markdown`, a view definition with a line of three backticks, such as
  one inside a SQL comment, closed the `sql` code block early, and the rest of the definition was
  output as Markdown, including any HTML in it. The whole definition now stays inside the code
  block. Likewise, a line ending in a table or view name broke its heading and its table of
  contents link, with the same effect. The name is now shown on one line. And an index type, which
  a Postgres superuser can define, was output without escaping, so any HTML in it was output too.
- [#1699]: In `--markdown` output, a carriage return in a column name or value split the table
  row. It's now written as `<br/>`, as a newline already was. In `sq inspect --markdown`, a
  carriage return in a name, a column comment, a check clause, a column default, a trigger
  definition or a `--dbprops` value, or a `|` or line ending in an index type or foreign-key
  action, no longer splits its table row.
- [#1699]: In `--markdown` output, a backslash just before a line ending in a value showed the
  line break as the text `<br/>`.
- [#1701]: When `sq` can't detect the format of data piped on stdin, the error no longer says to use
  `--driver`. The query command, `sq sql` and `sq inspect` have no such flag.
- [#1703]: In `sq inspect --markdown` output, the source handle in the first heading, such as
  `@sakila`, is now written as inline code. When the output was pasted into a GitHub issue, pull
  request or comment, the handle could mention, and notify, a GitHub user or team with that name.
- [#1736]: On Oracle, `sq inspect --catalogs` failed with `Oracle does not support catalogs`, and
  `sq inspect --schemata` showed an empty catalog for each schema. Both now report the database
  name (`DB_NAME`, the PDB name in a multitenant database) as the catalog, as `sq inspect` of the
  source and the SLQ [`catalog()`](https://sq.io/docs/query#catalog) function already did.
- [#1684]: Querying a ClickHouse `Array(T)` column crashed `sq` with a panic for many element types
  `T`, such as `Nullable(String)`, `Date`, `UUID` or `Decimal`. The query now fails with an error
  that names the column and its type, such as
  `column "a": unsupported type Array(Nullable(String)) (scanned as []*string)`. Reading these
  element types is tracked in [#545]. Arrays of 128- and 256-bit integers, such as `Array(Int128)`,
  are now read as text like other arrays. A crash while reading or converting a row from any
  database now fails the query with an error instead. This covers a few ClickHouse types, such as
  `Map(String, Int128)`, that crash the ClickHouse Go driver itself ([#1750]).
- [#1785]: In [`--html`](https://sq.io/docs/output#html) and
  [`--markdown`](https://sq.io/docs/output#markdown) output, a NULL value showed the value of the
  cell to its left in the same row, so a row `('x', NULL, 7, NULL)` printed as `x | x | 7 | 7`. A
  NULL value is now an empty cell, as in CSV output.
- [#1561]: With [logging](https://sq.io/docs/config#logging) enabled, `sq` wrote its whole command
  line to the log file, including a password in a source location, such as in
  `sq add postgres://alice:pw@db/sakila`, and the secret value given to
  [`sq config keyring create`](https://sq.io/docs/cmd/config-keyring-create) or
  `sq config keyring update`. The log now records only the command, such as `add` or
  `config keyring create`.
- [#1561]: With logging enabled, several log entries written by `sq add` and shell completion
  recorded a source location, including any secret in it, such as one in a query parameter that
  `sq` doesn't recognize as secret. Those entries now record only the source's handle and the
  location's scheme. The query parameters `clientSecret`, `accessToken` and `OAuth2Secret` are now
  masked like a password in redacted output.
- [#1561]: With logging enabled, the log entries for a remote file source's HTTP requests and
  responses showed the file's full URL, including a password and query values such as a presigned
  URL's signature. In the default log format, they also showed every response header as is,
  including cookies. Those entries now show only the URL's scheme, host and port, and mask cookies
  and URL-valued headers. The errors shown when a download fails, or when `sq` can't determine the
  file's type, show the URL the same way.
  (🫡: [@iefken](https://github.com/iefken))
- [#1561]: [`sq tbl truncate`](https://sq.io/docs/cmd/tbl-truncate) failed for a source whose
  location holds a secret reference, such as `${keyring:pg/prod}` or `${env:PG_DSN}`. It now
  resolves the reference first, as the other commands do.
- [#1740]: The `SQ_LOG_LEVEL` envar had no effect. A valid level, such as `debug`, was reported in
  the log as invalid, and the level from config was used instead. An invalid level set the level
  to `info`, without reporting it. A valid level now applies, and an invalid one is reported in the
  log, with the level from config used instead.
- [#1790]: `sq db exec` logged connection strings and SQL when running or printing the `psql`
  command. Those log entries now show only the tool name.
- [#1791]: SLQ queries using [`--arg`](https://sq.io/docs/query#predefined-variables) wrote argument
  values to the log in rendered SQL. Log entries for these queries now omit the rendered SQL and
  command error details. If a query fails to start, sq still prints the driver error to stderr
  but no longer appends the rendered SQL. `--render-sql` still prints the complete SQL.
- [#1854]: `sq diff` reported usage errors with exit status 1, which signals a difference.
  It now exits 2 for errors, including unknown flags, invalid flag values, the wrong number of
  arguments, and conflicting flags. (🫡: [@PohpeDJH](https://github.com/PohpeDJH))
- [#1764]: Fixed intermittent CSV detection for piped TSV data containing commas, such as
  addresses. When CSV and TSV look equally likely, sq checks more rows and prefers the delimiter
  with a consistent column count. If the scores still tie, it always chooses CSV.
  (🫡: [@JuanMCanchala](https://github.com/JuanMCanchala))

## [v0.56.1] - 2026-12-10

### Fixed

- [GHSA-5vj5-xhhw-85m6](https://github.com/neilotoole/sq/security/advisories/GHSA-5vj5-xhhw-85m6):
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
[#372]: https://github.com/neilotoole/sq/issues/372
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
[#545]: https://github.com/neilotoole/sq/issues/545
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
[#698]: https://github.com/neilotoole/sq/issues/698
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
[#947]: https://github.com/neilotoole/sq/issues/947
[#968]: https://github.com/neilotoole/sq/issues/968
[#975]: https://github.com/neilotoole/sq/issues/975
[#976]: https://github.com/neilotoole/sq/pull/976
[#986]: https://github.com/neilotoole/sq/issues/986
[#994]: https://github.com/neilotoole/sq/pull/994
[#1007]: https://github.com/neilotoole/sq/issues/1007
[#1017]: https://github.com/neilotoole/sq/issues/1017
[#1018]: https://github.com/neilotoole/sq/issues/1018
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
[#1365]: https://github.com/neilotoole/sq/issues/1365
[#1369]: https://github.com/neilotoole/sq/issues/1369
[#1300]: https://github.com/neilotoole/sq/issues/1300
[#1311]: https://github.com/neilotoole/sq/issues/1311
[#1375]: https://github.com/neilotoole/sq/pull/1375
[#1386]: https://github.com/neilotoole/sq/issues/1386
[#1388]: https://github.com/neilotoole/sq/issues/1388
[#1409]: https://github.com/neilotoole/sq/pull/1409
[#1392]: https://github.com/neilotoole/sq/pull/1392
[#1414]: https://github.com/neilotoole/sq/issues/1414
[#1415]: https://github.com/neilotoole/sq/issues/1415
[#1416]: https://github.com/neilotoole/sq/pull/1416
[#1420]: https://github.com/neilotoole/sq/issues/1420
[#1421]: https://github.com/neilotoole/sq/pull/1421
[#1422]: https://github.com/neilotoole/sq/issues/1422
[#1423]: https://github.com/neilotoole/sq/issues/1423
[#1428]: https://github.com/neilotoole/sq/pull/1428
[#1434]: https://github.com/neilotoole/sq/pull/1434
[#1435]: https://github.com/neilotoole/sq/issues/1435
[#1442]: https://github.com/neilotoole/sq/issues/1442
[#1444]: https://github.com/neilotoole/sq/issues/1444
[#1446]: https://github.com/neilotoole/sq/issues/1446
[#1457]: https://github.com/neilotoole/sq/issues/1457
[#1459]: https://github.com/neilotoole/sq/issues/1459
[#1463]: https://github.com/neilotoole/sq/issues/1463
[#1478]: https://github.com/neilotoole/sq/issues/1478
[#1481]: https://github.com/neilotoole/sq/pull/1481
[#1483]: https://github.com/neilotoole/sq/issues/1483
[#1485]: https://github.com/neilotoole/sq/issues/1485
[#1487]: https://github.com/neilotoole/sq/issues/1487
[#1497]: https://github.com/neilotoole/sq/issues/1497
[#1498]: https://github.com/neilotoole/sq/issues/1498
[#1500]: https://github.com/neilotoole/sq/issues/1500
[#1501]: https://github.com/neilotoole/sq/issues/1501
[#1503]: https://github.com/neilotoole/sq/issues/1503
[#1505]: https://github.com/neilotoole/sq/issues/1505
[#1506]: https://github.com/neilotoole/sq/issues/1506
[#1507]: https://github.com/neilotoole/sq/issues/1507
[#1514]: https://github.com/neilotoole/sq/issues/1514
[#1518]: https://github.com/neilotoole/sq/issues/1518
[#1534]: https://github.com/neilotoole/sq/issues/1534
[#1520]: https://github.com/neilotoole/sq/issues/1520
[#1530]: https://github.com/neilotoole/sq/issues/1530
[#1537]: https://github.com/neilotoole/sq/issues/1537
[#1540]: https://github.com/neilotoole/sq/issues/1540
[#1542]: https://github.com/neilotoole/sq/issues/1542
[#1544]: https://github.com/neilotoole/sq/issues/1544
[#1560]: https://github.com/neilotoole/sq/issues/1560
[#1561]: https://github.com/neilotoole/sq/issues/1561
[#1563]: https://github.com/neilotoole/sq/issues/1563
[#1568]: https://github.com/neilotoole/sq/issues/1568
[#1570]: https://github.com/neilotoole/sq/issues/1570
[#1579]: https://github.com/neilotoole/sq/issues/1579
[#1583]: https://github.com/neilotoole/sq/issues/1583
[#1604]: https://github.com/neilotoole/sq/issues/1604
[#1606]: https://github.com/neilotoole/sq/pull/1606
[#1584]: https://github.com/neilotoole/sq/pull/1584
[#1586]: https://github.com/neilotoole/sq/pull/1586
[#1592]: https://github.com/neilotoole/sq/issues/1592
[#1598]: https://github.com/neilotoole/sq/issues/1598
[#1599]: https://github.com/neilotoole/sq/issues/1599
[#1601]: https://github.com/neilotoole/sq/issues/1601
[#1602]: https://github.com/neilotoole/sq/issues/1602
[#1610]: https://github.com/neilotoole/sq/issues/1610
[#1636]: https://github.com/neilotoole/sq/issues/1636
[#1637]: https://github.com/neilotoole/sq/issues/1637
[#1643]: https://github.com/neilotoole/sq/issues/1643
[#1647]: https://github.com/neilotoole/sq/pull/1647
[#1648]: https://github.com/neilotoole/sq/issues/1648
[#1653]: https://github.com/neilotoole/sq/issues/1653
[#1654]: https://github.com/neilotoole/sq/issues/1654
[#1659]: https://github.com/neilotoole/sq/issues/1659
[#1661]: https://github.com/neilotoole/sq/issues/1661
[#1684]: https://github.com/neilotoole/sq/issues/1684
[#1685]: https://github.com/neilotoole/sq/pull/1685
[#1686]: https://github.com/neilotoole/sq/issues/1686
[#1691]: https://github.com/neilotoole/sq/issues/1691
[#1699]: https://github.com/neilotoole/sq/issues/1699
[#1701]: https://github.com/neilotoole/sq/issues/1701
[#1702]: https://github.com/neilotoole/sq/issues/1702
[#1703]: https://github.com/neilotoole/sq/issues/1703
[#1706]: https://github.com/neilotoole/sq/issues/1706
[#1711]: https://github.com/neilotoole/sq/issues/1711
[#1736]: https://github.com/neilotoole/sq/issues/1736
[#1740]: https://github.com/neilotoole/sq/pull/1740
[#1748]: https://github.com/neilotoole/sq/issues/1748
[#1750]: https://github.com/neilotoole/sq/issues/1750
[#1758]: https://github.com/neilotoole/sq/issues/1758
[#1764]: https://github.com/neilotoole/sq/issues/1764
[#1773]: https://github.com/neilotoole/sq/issues/1773
[#1775]: https://github.com/neilotoole/sq/issues/1775
[#1777]: https://github.com/neilotoole/sq/issues/1777
[#1781]: https://github.com/neilotoole/sq/issues/1781
[#1785]: https://github.com/neilotoole/sq/issues/1785
[#1789]: https://github.com/neilotoole/sq/issues/1789
[#1790]: https://github.com/neilotoole/sq/issues/1790
[#1791]: https://github.com/neilotoole/sq/issues/1791
[#1792]: https://github.com/neilotoole/sq/issues/1792
[#1795]: https://github.com/neilotoole/sq/pull/1795
[#1797]: https://github.com/neilotoole/sq/issues/1797
[#1803]: https://github.com/neilotoole/sq/issues/1803
[#1805]: https://github.com/neilotoole/sq/issues/1805
[#1814]: https://github.com/neilotoole/sq/issues/1814
[#1815]: https://github.com/neilotoole/sq/pull/1815
[#1816]: https://github.com/neilotoole/sq/issues/1816
[#1825]: https://github.com/neilotoole/sq/issues/1825
[#1826]: https://github.com/neilotoole/sq/issues/1826
[#1828]: https://github.com/neilotoole/sq/issues/1828
[#1830]: https://github.com/neilotoole/sq/pull/1830
[#1832]: https://github.com/neilotoole/sq/issues/1832
[#1834]: https://github.com/neilotoole/sq/issues/1834
[#1841]: https://github.com/neilotoole/sq/issues/1841
[#1843]: https://github.com/neilotoole/sq/issues/1843
[#1846]: https://github.com/neilotoole/sq/issues/1846
[#1847]: https://github.com/neilotoole/sq/pull/1847
[#1854]: https://github.com/neilotoole/sq/issues/1854
[#1859]: https://github.com/neilotoole/sq/issues/1859
[#1860]: https://github.com/neilotoole/sq/issues/1860
[#1893]: https://github.com/neilotoole/sq/issues/1893
[#1904]: https://github.com/neilotoole/sq/issues/1904
[#1913]: https://github.com/neilotoole/sq/issues/1913
[#1915]: https://github.com/neilotoole/sq/issues/1915
[#1918]: https://github.com/neilotoole/sq/pull/1918
[#1956]: https://github.com/neilotoole/sq/issues/1956
[#1963]: https://github.com/neilotoole/sq/issues/1963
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
