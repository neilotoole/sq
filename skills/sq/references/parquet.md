# Parquet (`parquet` driver)

[Apache Parquet](https://parquet.apache.org) columnar binary files. **Read-only** document source.
Backed by DuckDB, with column- and predicate-pushdown for local and remote files. DuckDB's
`parquet` extension is statically linked; remote reads use `httpfs`, which DuckDB downloads on
first use (needs network once per DuckDB version; cached in `~/.duckdb`).

**Canonical docs:** [Parquet driver](https://sq.io/docs/drivers/parquet/)

## Add a source

```shell
sq add ./events.parquet
sq add https://example.com/data.parquet
sq add --driver=parquet ./ambiguous.bin
```

Detection uses the `PAR1` magic bytes at both ends of the file. Use `--driver=parquet` when the
extension is missing or ambiguous.

Piping works too (`cat events.parquet | sq '.data'`); stdin is buffered to a temp file since
Parquet isn't streamable.

## Monotable

Data is accessed via the synthetic **`.data`** table, e.g. `@handle.data`.

## Remote files

HTTP/HTTPS URLs are handled by DuckDB's `httpfs` extension. S3 presigned URLs work too (quote
them; the source stops working when the signature expires). AWS envars
(`AWS_ACCESS_KEY_ID`, `AWS_SECRET_ACCESS_KEY`, `AWS_REGION`) configure S3 access; explicit
per-source S3 options are not yet supported.

## Limitations

- Read-only.
- Single file per source. Partitioned (directory-based) datasets are not yet supported.
