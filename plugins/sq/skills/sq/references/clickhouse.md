# ClickHouse (`clickhouse` driver)

[ClickHouse](https://clickhouse.com/) columnar database. Requires **ClickHouse 25.8+**.

## Supported versions

25.8, 26.3, 26.8 and 26.11 are tested in CI, using the
[sakiladb/clickhouse](https://github.com/sakiladb/clickhouse) images.

**Canonical docs:** [ClickHouse driver](https://sq.io/docs/drivers/clickhouse/)

## Beta

The ClickHouse driver is **beta**; behavior may change. Prefer reporting issues via [sq issues](https://github.com/neilotoole/sq/issues/new/choose).

## Add a source

Location string should start with **`clickhouse://`**. Use [`sq add`](https://sq.io/docs/cmd/add)
with **`-p`** so the password is prompted rather than embedded in the URL:

```shell
sq add 'clickhouse://default@localhost:9000/default'   # default user, often no password
sq add -p 'clickhouse://user@host:9000/database' --handle @ch
```

**Connection pattern:** `clickhouse://username@hostname:port/database` with optional `?param=value`; use `-p` for the password.

Default ports: native **9000** (non-TLS), **9440** (TLS when `secure=true`). If the port is omitted, `sq` applies the default for the security mode.

## Behavior notes (summary)

- **Schema/catalog:** a ClickHouse "database" maps to `sq`'s [schema/catalog](https://sq.io/docs/concepts/#schema--catalog); use `--src.schema` when needed. It becomes the connection's current database, so native SQL and `schema()` follow it.
- **New tables:** `sq` creates tables with the **MergeTree** engine. A table created by `--insert` has all columns `Nullable` and `ORDER BY tuple()` (no sorting key); `sq tbl copy` orders by the first `NOT NULL` column, else `tuple()`.
- **Mutations:** `sq` maps updates to ClickHouse-style mutations; see docs.
- **Rows affected:** often reported as unsupported / `-1` for DML.
- **Types:** rich ClickHouse types may be coarsened to `sq`'s [kind system](https://sq.io/docs/concepts); see the mapping table on [sq.io](https://sq.io/docs/drivers/clickhouse/).
