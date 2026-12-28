# DuckDB (`duckdb` driver)

[DuckDB](https://duckdb.org/) analytics database (file-based or in-memory). Driver type in
`sq driver ls`: **`duckdb`**. Implements all optional `sq` driver features.

**Canonical docs:** [DuckDB driver](https://sq.io/docs/drivers/duckdb/)

## Add a source

Use [`sq add`](https://sq.io/docs/cmd/add) with the path to the `.duckdb` file (relative or
absolute). Example:

```shell
sq add ./sakila.duckdb
sq add --driver=duckdb ./sakila.duckdb
```

`sq` can usually [detect](https://sq.io/docs/detect/#driver-type) DuckDB files (`.duckdb`,
`.ddb`, or the `DUCK` magic header); use `--driver=duckdb` if needed.

**Connection string form** with prefix `duckdb://` and optional query parameters:

```shell
sq add 'duckdb:///abs/path/sakila.duckdb'
sq add 'duckdb://:memory:'
sq add 'duckdb:///path/sakila.duckdb?memory_limit=4GB&threads=4'
```

Common URI parameters: `access_mode` (`READ_ONLY` / `READ_WRITE`), `memory_limit`,
`threads`, `enable_external_access`. See [sq.io](https://sq.io/docs/drivers/duckdb/) for the
full list.

## Extensions

`json`, `parquet`, `icu`, `autocomplete`, `tpch`, `tpcds` and DuckDB's core functions are statically
linked. `httpfs`, `excel`, `fts`, `inet` and the other extensions in DuckDB's autoload list install
and load automatically on first use (needs network once per DuckDB version; cached in `~/.duckdb`).
You can query remote or local files directly, e.g. `read_parquet('file.parquet')` or
`read_csv_auto('https://example.com/data.csv')`. Extensions outside that list (`spatial`, community
extensions) need explicit `INSTALL`/`LOAD`: put those and the statements that need them in a SQL
script, and run it with `sq sql --script`. Don't pass them as the `sq sql` argument, which is for a
single statement: the rows of a query after the `LOAD` aren't printed. `COPY ... TO 'x.xlsx'` is not
autoloaded either; use `sq --xlsx` output to write Excel files. `enable_external_access=false`
disables autoload of all non-static extensions.

## SQL scripts

Run a script with `sq sql --src @local --script schema.sql`. DuckDB is slow at many small
`INSERT` statements, so prefer many rows per `INSERT`, or `COPY ... FROM`.

## Notes

- **Read-only by default:** queries, `sq inspect`, `sq diff` and `sq ping` open the file
  read-only, so several `sq` processes can read it at once. `sq tbl` commands open it
  read-write. `sq sql` opens it read-write unless you pass `--readonly` (`--ro`). Only one
  process can hold a file open read-write. See
  [Read-only access](https://sq.io/docs/drivers/duckdb/#read-only-access-by-default).
- **Schema:** the default is `main`. With **`--src.schema`**, or the source's `schema` field, SLQ,
  **`--insert`** and **`sq tbl`** use only that schema. In native SQL, an unqualified name can still
  refer to a table in `main`.
- Composite types (`LIST`, `STRUCT`, `MAP`) are stringified as text today; see driver docs
  for type-mapping detail.
