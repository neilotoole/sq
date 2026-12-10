# Databricks (`databricks` driver)

[Databricks SQL](https://www.databricks.com/product/databricks-sql) warehouses (Unity Catalog
data). Driver type in `sq driver ls`: **`databricks`**.

**Canonical docs:** [Databricks driver](https://sq.io/docs/drivers/databricks/)

Tested in CI against a serverless SQL warehouse on AWS (Databricks SQL 2026.48), with
`databricks-sql-go` v1.19.0. Real-Time warehouses aren't supported.

## Beta, and read-only

The Databricks driver is **beta** and **read-only** in this release. `sq driver ls` shows `true` in
its `READ-ONLY` column (`"read_only": true` in JSON).

- **Works:** queries, joins, `sq inspect`, `sq diff`, every output format, and reading Databricks
  into another source (`sq '@dbx.actor' --insert @pg.actor_copy`).
- **`sq sql`** sends the statement to the warehouse as is, DDL and DML included.
- **Fails** with `unsupported operation`, writing nothing: `--insert` into a Databricks table, and
  `sq tbl copy`, `truncate` and `drop` on one.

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
  `clientId`, `clientSecret` and `accessToken` parameters are refused. `--store keyring` keeps the
  PAT in the OS keyring.
- **Strict parameter allowlist** (exact spelling). Driver: `catalog`, `schema`, `timeout`,
  `maxRows`, `useCloudFetch`, `maxDownloadThreads`, `userAgentEntry`, `enableTelemetry`,
  `telemetry_flush_interval`, `useArrowNativeDecimal`, `enableMetricViewMetadata`. Session
  settings: `timezone`, `ansi_mode` (`true` only), `statement_timeout`, `use_cached_result`,
  `query_tags`. An unknown key fails with `databricks: unknown parameter`; the driver's kernel
  keys (`useKernel`, `warehouseId`, `tokenCache`, `enableGeoSpatialSupport`) fail with
  `databricks: parameter <key> isn't supported`.

## Notes

- **Catalogs and schemas:** three-level `catalog.schema.table`. `catalog()` and `schema()` work;
  `--src.schema catalog.schema` overrides for one command. `sq inspect --catalogs` and
  `--schemata` list them. Table names are stored lowercase.
- **`hive_metastore`:** listing and queries work; inspecting a table or schema fails.
- **Types:** `ARRAY`, `MAP`, `STRUCT` and `VARIANT` read as JSON text; `INTERVAL` as text;
  `DECIMAL` as `decimal`; `TIMESTAMP` and `TIMESTAMP_NTZ` as `datetime`.
- **`timezone`** (default UTC) sets how `TIMESTAMP` values are returned. `DATE` and
  `TIMESTAMP_NTZ` read back as stored.
- **Row counts:** Delta tables only. Views and other tables show an empty `ROWS` cell (`-1` in JSON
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
