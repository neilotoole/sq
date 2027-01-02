# ClickHouse (`clickhouse` driver)

[ClickHouse](https://clickhouse.com/) columnar database. Requires **ClickHouse 25.8+**.

## Supported versions

25.8, 26.3, 26.8 and 26.12 are tested in CI, using the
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

## SQL scripts

Run a script with `sq sql --src @ch --script schema.sql`. It can have the data for an `INSERT` in
another format, as in `INSERT INTO t FORMAT CSV`. That data ends at a blank line, or at the end of
the script, and not at a semicolon. `FROM INFILE`, `input()` and `INTO OUTFILE` aren't supported.
ClickHouse has no transactions by default, so if a statement fails, what ran before it stays. Many
small `INSERT` statements are slow: put many rows in each. A statement that takes over five minutes
fails, unless the source's location has a longer `read_timeout`, such as `?read_timeout=1h`.

If `sq` is interrupted during a write, it prints `canceled: the write may have been saved`. It asks the
server to stop the statement, unless the source's location starts with `http://` or `https://`: the
server can then go on with it in the background. Some of the rows can be saved, so check the table
before you run the write again. For a script, `sq` prints only which statement was interrupted, such as
`statement 2 interrupted (1 completed)`, but that statement may also have saved rows. `--insert` prints
how many rows were written.

## Behavior notes (summary)

- **Schema/catalog:** a ClickHouse "database" maps to `sq`'s [schema/catalog](https://sq.io/docs/concepts/#schema--catalog); use `--src.schema` when needed. It becomes the connection's current database, so native SQL and `schema()` follow it.
- **New tables:** `sq` creates tables with the **MergeTree** engine. A table created by `--insert` has all columns `Nullable` and `ORDER BY tuple()` (no sorting key); `sq tbl copy` orders by the first `NOT NULL` column, else `tuple()`.
- **Mutations:** `sq` maps updates to ClickHouse-style mutations; see docs.
- **Row counts:** `sq inspect` shows an empty `ROWS` cell (`null` in JSON and YAML) if ClickHouse doesn't report a count, as for most views and `Distributed` tables. To count the rows, run a query.
- **Rows affected:** often reported as unsupported for DML (`null` in JSON).
- **Types:** rich ClickHouse types may be coarsened to `sq`'s [kind system](https://sq.io/docs/concepts); see the mapping table on [sq.io](https://sq.io/docs/drivers/clickhouse/).
