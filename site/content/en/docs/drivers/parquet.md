---
title: "Parquet"
description: "Apache Parquet driver"
draft: false
images: []
weight: 4065
toc: true
url: /docs/drivers/parquet
---

The `sq` Parquet driver reads [Apache Parquet](https://parquet.apache.org) files.
Parquet is a columnar binary format widely used in analytics pipelines.

Under the hood, the driver delegates to the [DuckDB driver](/docs/drivers/duckdb).
DuckDB's `parquet` extension is statically linked, so local files work offline with
no setup. Remote files need DuckDB's `httpfs` extension, which is downloaded the
first time it's used (see [Remote files](#remote-files)).

{{< alert icon="👉" >}}
A Parquet source is read-only; you can't [insert](/docs/output#insert) values into it.
{{< /alert >}}

Unlike for other [document sources](/docs/source#document-source), `sq` doesn't
[ingest](/docs/source#ingest), [download](/docs/source#download) or [cache](/docs/source#cache) the
file. DuckDB reads what it needs from it for each query. So the `ingest.*` and `download.*`
[options](/docs/config) have no effect on a Parquet source.

## Add source

When adding a Parquet source via [`sq add`](/docs/cmd/add), the location string is the filepath:

```shell
$ sq add ./actor.parquet
@actor  parquet  actor.parquet
```

You can also pass an absolute filepath, or an HTTPS URL (see [Remote files](#remote-files)).

`sq` detects Parquet by the file extension (`.parquet` or `.pq`), or failing that, by the
`PAR1` magic bytes at the start and end of the file. To force the driver type explicitly:

```shell
$ sq add --driver=parquet ./actor.parquet
```

## Stdin

You can also pipe a Parquet file to `sq`:

```shell
$ cat actor.parquet | sq '.data'
```

Parquet isn't a streamable format (readers start from the file footer), so `sq` buffers
stdin to a temp file before reading it.

## Monotable

`sq` treats a Parquet source as a monotable source, similar to CSV or JSON.
The data is accessed via the synthetic `.data` table. For example:

```shell
$ sq @actor.data
actor_id  first_name  last_name  last_update
1         PENELOPE    GUINESS    2006-02-15T04:34:33Z
2         NICK        WAHLBERG   2006-02-15T04:34:33Z
3         ED          CHASE      2006-02-15T04:34:33Z
```

## SQL

With [`sq sql`](/docs/cmd/sql), you can query a Parquet source using DuckDB's SQL dialect:

```shell
$ sq sql --src @actor 'SUMMARIZE data'
```

`sq` accepts only queries, because other statements could write files. For example, it rejects
`COPY` and `ATTACH`. To use them, query the file from a [DuckDB](/docs/drivers/duckdb) source
instead.

## Remote files

`sq` accepts HTTPS URLs directly:

```shell
$ sq add https://example.com/actor.parquet
@actor  parquet  actor.parquet
```

DuckDB's `httpfs` extension handles remote reads. It isn't statically linked: the first
remote read downloads it into DuckDB's extension directory (`~/.duckdb` by default), so it
needs network access once per DuckDB version; after that it is cached.

A `SELECT count(*)` only fetches the Parquet footer, so it returns quickly. Column
projection limits the bytes pulled across the wire.

DuckDB makes these requests itself, with its own HTTP settings. The `sq`
[options](/docs/config) for HTTP (`http.request.timeout`, `http.response.timeout` and
`https.insecure-skip-verify`) don't apply to them, and neither does `conn.open-timeout`.

An S3 presigned URL works the same way, which is one way to read an object in a private
bucket. Quote the URL so the shell doesn't interpret the `&` characters:

```shell
$ sq add 'https://my-bucket.s3.us-east-1.amazonaws.com/events.parquet?X-Amz-Algorithm=AWS4-HMAC-SHA256&X-Amz-Signature=...'
```

The URL stops working when its signature expires, so the source does too.

## S3 and other remotes

AWS credentials are read from the environment (`AWS_ACCESS_KEY_ID`,
`AWS_SECRET_ACCESS_KEY`, `AWS_REGION`) by `httpfs`. For example:

```shell
$ sq add 's3://my-bucket/events.parquet'
```

`sq` can't read the content of an object-store URL to detect its type, so it goes by the
extension. For an object without a `.parquet` or `.pq` extension, pass the driver:

```shell
$ sq add --driver=parquet 's3://my-bucket/events'
```

Explicit per-source S3 options are planned for a future release.

## Limitations

- Read-only. Writing back to Parquet is not yet supported.
- Single file per source. Partitioned datasets (e.g. `./events/year=2024/`) are not yet
  supported as a single logical source. As a workaround, use `sq sql` against a DuckDB source
  with DuckDB's glob syntax (see the
  [DuckDB Parquet docs](https://duckdb.org/docs/data/parquet/overview.html)), for example
  `read_parquet('events/*.parquet')` for a single directory.
  `sq` rejects a local directory.
- DuckDB treats some characters in a location as wildcards, so it could read a different file, or
  several. `sq` rejects a location that contains them:
  - A local file path can't contain `*`, `?` or `[`. So you also can't add DuckDB options to the
    path, such as `?threads=1`.
  - An object-store URL, such as `s3://`, can't contain `*`, `[` or `\` after the bucket name.
  - An HTTP or HTTPS URL can't contain `*`. Encode it as `%2A` instead.
