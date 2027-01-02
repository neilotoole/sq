# Databricks (`databricks` driver)

Connects to [SQL warehouses](https://www.databricks.com/product/databricks-sql) on Databricks to
query Unity Catalog data. Driver type in `sq driver ls`: **`databricks`**.

**Canonical docs:** [Databricks driver](https://sq.io/docs/drivers/databricks/)

Tested in CI against a serverless SQL warehouse on AWS running version 2026.48, with
`databricks-sql-go` v2.1.0. Real-Time warehouses aren't supported.

## Beta

The Databricks driver is **beta**. Queries, joins, `sq inspect`, `sq diff`, every output format,
`--insert` into a Databricks table, and `sq tbl copy`, `truncate` and `drop` all work. `sq sql`
sends the statement to the warehouse as is, DDL and DML included.

## Writes

- **No transactions.** `--insert` writes in batches; a failed batch leaves the earlier batches in
  the table. The error says what was written:
  `insert into <tbl>: N rows written[; M rows in an unconfirmed batch][; the table may have been created by this command]: <cause>`.
  An unconfirmed batch may or may not be in the table: the connection failed, or the batch failed
  on a table that isn't a Delta table. `sq` deletes nothing after a failure.
- **Batches:** up to 10,000 values (rows times columns), split further to stay under the
  warehouse's 1,048,576-character limit on a statement's parameters. A single row too large for
  one statement fails before `sq` sends it, with `row <n> exceeds the server's parameter size
  limit`.
- **Tables `--insert` creates** are typed by kind: `text`, `uuid`, `null` and `unknown` as `STRING`;
  `int` `BIGINT`; `float` `DOUBLE`; `decimal` `DECIMAL(38,9)`; `bool` `BOOLEAN`; `datetime`
  `TIMESTAMP_NTZ`; `date` `DATE`; `time` `TIME` (beta on Databricks, needs a SQL warehouse or
  Databricks Runtime 18 LTS or later); `bytes` `BINARY`. No constraints, defaults, table properties
  or column mapping, so the warehouse won't rename their columns. To keep native types, create the
  table first (e.g. `sq tbl copy --data=false`).
- **Values:** writes into `ARRAY`, `MAP`, `STRUCT` and `VARIANT` columns are refused (write JSON
  text to a `STRING` column instead), and so are writes into `GEOMETRY` and `GEOGRAPHY` columns. A
  `DECIMAL` that doesn't fit after rounding half up to the column's scale is refused. `BINARY` takes
  bytes or text. NULL stays NULL (never a zero value), so a NULL in a `NOT NULL` column is the
  warehouse's error. A date-time into a `STRING` column is written as UTC RFC 3339 text, whatever
  the session `timezone`. `ansi_mode` is on by default, so a failed cast is an error. Turn it off
  with the `driver.databricks.ansi-mode` option (which overrides the location) or `ansi_mode=false`
  in the location. Then an invalid cast gives NULL and an integer overflow wraps, though sq still
  refuses a `DECIMAL` that doesn't fit. Option flags don't reach an `--insert` destination (in `sq`
  or `sq sql`) that the query doesn't read; set the option in the config instead.
- **`sq tbl copy`** uses `CREATE TABLE ... LIKE` (types, `NOT NULL`, comments, constraints,
  defaults, table properties, column mapping, identity columns with their counter), then
  `INSERT ... SELECT`; if the `INSERT` fails, it drops the copy. Copying rows into a
  `GENERATED ALWAYS AS IDENTITY` column fails. Views can't be copied.
- **`sq tbl truncate`** prints no count: Databricks doesn't report one.
- `sq` never enables table features: adding a `TIME` column needs the table to have the `timeType`
  feature already, and adding a `TIMESTAMP_NTZ` column the `timestampNtz` feature.

## SQL scripts

Run a script with `sq sql --src @dbx --script schema.sql`. It runs in one session. A `BEGIN ... END`
block, or a `CREATE PROCEDURE` with one, is one statement. A block returns only its last result, and
its changed rows aren't counted. If one fails, its earlier changes stay, unless it's `BEGIN ATOMIC`. For a transaction, use `BEGIN TRANSACTION;` and `COMMIT;` (`BEGIN;`
is a syntax error). It can't have DDL, and the tables that it writes to must have the
`catalogManaged` table feature. One left open is an error, and its changes are undone. Each write
takes a second or more, so put many rows in each `INSERT`. `PUT`, `GET` and `REMOVE` are an error.

## Add a source

Use [`sq add`](https://sq.io/docs/cmd/add). Get the server hostname and HTTP path from the
warehouse's connection details, and a personal access token (PAT). The user is always `token`:

```shell
sq add 'databricks://token:<PAT>@<host>:443/sql/1.0/warehouses/<id>?catalog=main&schema=sakila' --handle @dbx
```

Use `-p` to supply the PAT from stdin or a prompt instead of the URL:

```shell
sq add 'databricks://<host>:443/sql/1.0/warehouses/<id>?catalog=main' --handle @dbx -p
```

`sq add` also accepts, and stores as `databricks://`:

- the Go driver DSN, with or without `https://`: `token:<PAT>@<host>:443/sql/1.0/warehouses/<id>`;
- a JDBC URL (`jdbc:databricks://` or `jdbc:spark://`) with `UID=token` and `PWD=<PAT>`, and
  `AuthMech=3` or no `AuthMech` (any other `AuthMech` is refused). `ConnCatalog` becomes `catalog`;
  `ConnSchema` or the `/<schema>` segment becomes `schema`.

Without `--handle`, the handle comes from the catalog, else the hostname's first label. `sq add`
connects to verify the source (starting a stopped warehouse); `--skip-verify` skips that.

## Auth and parameters

- **PAT only.** OAuth and `~/.databrickscfg` profiles aren't supported, and the `authType`,
  `clientId` (or `clientID`), `clientSecret` and `accessToken` parameters are refused.
  `--store keyring` keeps the PAT in the OS keyring.
- **Strict parameter allowlist** (exact spelling, except `timezone`, which matches in any case).
  Driver: `catalog`, `schema`, `timeout`,
  `maxRows`, `useCloudFetch`, `maxDownloadThreads`, `userAgentEntry`, `enableTelemetry`,
  `telemetry_flush_interval`, `useArrowNativeDecimal`, `enableMetricViewMetadata`. Session
  settings: `timezone`, `ansi_mode`, `statement_timeout`, `use_cached_result`,
  `query_tags`. An unknown key fails with `databricks: unknown parameter`; the driver's kernel
  keys (`useKernel`, `warehouseId`, `tokenCache`, `enableGeoSpatialSupport`) fail with
  `databricks: parameter <key> isn't supported`. A `?o=<workspace-id>` routing key is accepted:
  `sq add` moves it into the HTTP path.

## Notes

- **Catalogs and schemas:** three-level `catalog.schema.table`. `catalog()` and `schema()` work;
  `--src.schema catalog.schema` overrides for one command. `sq inspect --catalogs` and
  `--schemata` list them. Table names are stored lowercase.
- **`hive_metastore`:** listing and queries work; inspecting a table or schema fails.
- **Types:** `ARRAY`, `MAP`, `STRUCT` and `VARIANT` read as JSON text; `GEOMETRY` and `GEOGRAPHY` as
  WKT or EWKT text; `INTERVAL` and collated `STRING` as text; `DECIMAL` as `decimal`; `TIME` as
  `time`; `TIMESTAMP` and `TIMESTAMP_NTZ` as `datetime`.
- **`timezone`** (default UTC) sets how `TIMESTAMP` values are returned. `DATE` and
  `TIMESTAMP_NTZ` read back as stored.
- **Row counts:** Delta tables only. Views and other tables show an empty `ROWS` cell (`null` in JSON
  and YAML). No source size and no column defaults. `CHECK` constraints only in single-table
  inspect (`sq inspect @dbx.tbl`). PK/FK constraints are informational in Databricks.
- **`sq diff`** loads each table's metadata separately: a few statements per table, including a
  count for a Delta table.
- **Cost and cold starts:** any connecting command (including completion) starts a stopped
  warehouse, which bills until it auto-stops. A slow-starting warehouse can exceed
  `conn.open-timeout` (10s); the error then says `warehouse <id> is starting`. Raise it with
  `sq config set --src @dbx conn.open-timeout 5m`.
- **Cloud Fetch:** large results download from cloud storage, not the workspace host. Behind a
  restrictive firewall, add `useCloudFetch=false`.
- **Telemetry** is off (`enableTelemetry=false`). Driver logs go only to `sq`'s log, IDs only.
  `DATABRICKS_LOG_LEVEL` set to `info` or more verbose (or invalid) prints one line to stderr at
  startup.
