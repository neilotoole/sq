# Parquet (`parquet` driver)

[Apache Parquet](https://parquet.apache.org) columnar binary files. **Read-only** document source.
Backed by DuckDB, with column- and predicate-pushdown for local and remote files. DuckDB's
`parquet` extension is statically linked; remote reads use `httpfs`, which DuckDB downloads on
first use (needs network once per DuckDB version; cached in `~/.duckdb`).

**Canonical docs:** [Parquet driver](https://sq.io/docs/drivers/parquet/)

## Add a source

```shell
sq add ./actor.parquet
sq add https://example.com/actor.parquet
sq add --driver=parquet ./ambiguous.bin
```

Detection uses the extension (`.parquet`, `.pq`), then the `PAR1` magic bytes at both ends of the
file. Use `--driver=parquet` when the extension is missing or ambiguous. An object-store URL
(`s3://`, `gs://`, ...) can't be sniffed, so without a parquet extension it needs
`--driver=parquet`.

Piping works too (`cat actor.parquet | sq '.data'`); stdin is buffered to a temp file since
Parquet isn't streamable.

## Monotable

Data is accessed via the synthetic **`.data`** table, e.g. `@handle.data`.

Unlike other document sources, Parquet isn't ingested, downloaded or cached, so the `ingest.*` and
`download.*` options have no effect.

`sq sql` takes DuckDB SQL, but only queries. Statements such as `COPY`, `ATTACH`, `CREATE` and `SET`
are rejected.

## Remote files

HTTP/HTTPS URLs are handled by DuckDB's `httpfs` extension. S3 presigned URLs work too (quote
them; the source stops working when the signature expires). AWS envars
(`AWS_ACCESS_KEY_ID`, `AWS_SECRET_ACCESS_KEY`, `AWS_REGION`) configure S3 access; explicit
per-source S3 options are not yet supported. DuckDB makes the HTTP requests itself, so `sq`'s
HTTP options (`http.request.timeout`, `http.response.timeout`, `https.insecure-skip-verify`) and
`conn.open-timeout` don't apply to them.

## Limitations

- Read-only.
- Single file per source. Partitioned (directory-based) datasets are not yet supported, and `sq`
  rejects a local directory.
- DuckDB would treat some characters as wildcards, so `sq` rejects a location that contains
  them: `*`, `?` or `[` in a local file path; `*`, `[` or `\` after the bucket in an
  object-store URL; `*` anywhere in an HTTP or HTTPS URL (encode it as `%2A`).
