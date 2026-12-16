# sq data wrangler

[![Latest release](https://img.shields.io/github/v/release/neilotoole/sq?label=release)](https://github.com/neilotoole/sq/releases/latest)
[![Packaging status](https://repology.org/badge/tiny-repos/sq.svg)](https://repology.org/project/sq/versions)
[![Go Reference](https://pkg.go.dev/badge/github.com/neilotoole/sq.svg)](https://pkg.go.dev/github.com/neilotoole/sq)
[![Discussions](https://img.shields.io/badge/Discussions-181717?logo=github&logoColor=white)](https://github.com/neilotoole/sq/discussions)
![Main pipeline](https://github.com/neilotoole/sq/actions/workflows/main.yml/badge.svg)
[![codecov](https://codecov.io/gh/neilotoole/sq/graph/badge.svg)](https://codecov.io/gh/neilotoole/sq)
[![OpenSSF Best Practices](https://img.shields.io/cii/percentage/6857?label=OpenSSF)](https://www.bestpractices.dev/projects/6857)
[![License](https://img.shields.io/badge/License-MIT-blue.svg)](https://github.com/neilotoole/sq/blob/master/LICENSE)

`sq` is a command line tool that provides [jq](https://jqlang.org)-style access to
structured data sources: SQL databases, or document formats like CSV or Excel.
It is the lovechild of SQL+jq.

![sq](site/static/images/repo/splash.png)

`sq` executes jq-like [queries](https://sq.io/docs/query), or database-native
[SQL](https://sq.io/docs/cmd/sql/). It can [join](https://sq.io/docs/query#cross-source-joins)
across sources: join a CSV file to a Postgres table, or MySQL with Excel.

`sq` outputs to a multitude of [formats](https://sq.io/docs/output#formats)
including [JSON](https://sq.io/docs/output#json),
[Excel](https://sq.io/docs/output#xlsx), [CSV](https://sq.io/docs/output#csv),
[HTML](https://sq.io/docs/output#html), [Markdown](https://sq.io/docs/output#markdown)
and [XML](https://sq.io/docs/output#xml), and can [insert](https://sq.io/docs/output#insert) query
results directly to a SQL database.

`sq` can also [inspect](https://sq.io/docs/inspect) sources to view metadata about the
source structure (tables, columns, size). You can use [`sq diff`](https://sq.io/docs/diff)
to compare tables, or entire databases. `sq` has commands for common database operations to
[copy](https://sq.io/docs/cmd/tbl-copy), [truncate](https://sq.io/docs/cmd/tbl-truncate),
and [drop](https://sq.io/docs/cmd/tbl-drop) tables.

Find out more at [sq.io](https://sq.io).

> [!TIP]
> The rest of this doc is mainly for `sq` end users and first-timers. Contributors
> (bug reports, feature requests, pull requests), see [CONTRIBUTING.md](./CONTRIBUTING.md).

## Drivers

`sq` knows how to deal with a data source type via a [driver](https://sq.io/docs/drivers)
implementation. To view the installed/supported drivers:

```shell
$ sq driver ls
DRIVER      DESCRIPTION                            USER-DEFINED  DOC
sqlite3     SQLite                                 false         https://github.com/mattn/go-sqlite3
rqlite      rqlite                                 false         https://rqlite.io
duckdb      DuckDB                                 false         https://duckdb.org
postgres    PostgreSQL                             false         https://github.com/jackc/pgx
sqlserver   Microsoft SQL Server                   false         https://github.com/microsoft/go-mssqldb
mysql       MySQL                                  false         https://github.com/go-sql-driver/mysql
clickhouse  ClickHouse                             false         https://github.com/ClickHouse/clickhouse-go
oracle      Oracle                                 false         https://github.com/sijms/go-ora
databricks  Databricks SQL                         false         https://github.com/databricks/databricks-sql-go
csv         Comma-Separated Values                 false         https://en.wikipedia.org/wiki/Comma-separated_values
tsv         Tab-Separated Values                   false         https://en.wikipedia.org/wiki/Tab-separated_values
json        JSON                                   false         https://en.wikipedia.org/wiki/JSON
jsona       JSON Array: LF-delimited JSON arrays   false         https://en.wikipedia.org/wiki/JSON
jsonl       JSON Lines: LF-delimited JSON objects  false         https://en.wikipedia.org/wiki/JSON_streaming#Line-delimited_JSON
xlsx        Microsoft Excel XLSX                   false         https://en.wikipedia.org/wiki/Microsoft_Excel
```

## Install

### macOS

```shell
brew install sq
```

> [!NOTE]
> `sq` is a [core brew formula](https://formulae.brew.sh/formula/sq#default). The old
> `neilotoole/sq` tap is retired. If you installed `sq` from it (`brew install neilotoole/sq/sq`),
> the next `brew update` switches that install to the core formula.
>
> Homebrew no longer builds bottles for Intel Macs, so on an Intel Mac, `brew install sq` builds
> from source. To skip the build, download the `macos-amd64` binary from
> [GitHub releases](https://github.com/neilotoole/sq/releases).

### Linux

```shell
/bin/sh -c "$(curl -fsSL https://sq.io/install.sh)"
```

### Windows

```shell
scoop install sq
```

> [!NOTE]
> `sq` is in Scoop's default
> [main bucket](https://github.com/ScoopInstaller/Main/blob/master/bucket/sq.json). The old
> `neilotoole/sq` bucket is deprecated and will stop receiving updates. If `scoop list sq` shows
> `sq` in the Source column, you installed from the old bucket. Switch to `main`:
>
> ```shell
> scoop uninstall sq
> scoop bucket rm sq
> scoop install sq
> ```

### Other packages

Other package managers carry `sq` too, maintained by others. They can lag behind the latest
release; see [Other packages](https://sq.io/docs/install#other-packages) on the install page.

### Docker

The [`ghcr.io/neilotoole/sq`](https://github.com/neilotoole/sq/pkgs/container/sq)
image is preloaded with `sq` and a handful of related tools like `jq`. The same
image is published to Docker Hub as
[`neilotoole/sq`](https://hub.docker.com/r/neilotoole/sq). Both are cosign-signed
and carry SLSA build provenance and an SPDX SBOM.

#### Local

```shell
# Shell into a one-time container.
$ docker run -it ghcr.io/neilotoole/sq zsh

# Start detached (background) container named "sq-shell".
$ docker run -d --name sq-shell ghcr.io/neilotoole/sq
# Shell into that container.
$ docker exec -it sq-shell zsh
```

#### Kubernetes

Running `sq` in a Kubernetes environment is useful for DB migrations,
as well as general data wrangling.

```shell
# Start pod named "sq-shell".
$ kubectl run sq-shell --image ghcr.io/neilotoole/sq
# Shell into the pod.
$ kubectl exec -it sq-shell -- zsh
```

See other [install options](https://sq.io/docs/install/).

<a name="source"></a>

### Build from source

Prefer a package manager above or a [release binary](https://github.com/neilotoole/sq/releases).
To build `sq` yourself, check the [platform requirements](https://sq.io/docs/install#source).

```shell
git clone https://github.com/neilotoole/sq && cd sq && make install
```

`make install` sets the SQLite build tags and stamps the version from the clone's release tags.

## Agent skills

An [Agent Skills](https://agentskills.io/) skill for this repo lives under
[`skills/sq/`](./skills/sq/) and helps coding assistants use an installed `sq`
(CLI patterns, `references/` for drivers). **User-facing install and usage** are
documented at **[sq.io/docs/agent-skills](https://sq.io/docs/agent-skills)**.

Quick install from GitHub:

```shell
npx skills add neilotoole/sq
```

## Documentation site ([sq.io](https://sq.io))

User-facing docs at [sq.io](https://sq.io) are built from the [`site/`](./site/) directory
in this repository (Hugo + Bun + Netlify). To work on the website locally, see
[`site/README.md`](./site/README.md). The standalone **`sq-web`** repository is **archived**;
open issues and pull requests here against **`neilotoole/sq`** for doc and site changes.

## Overview

Use `sq help` to see command help. Docs are over at [sq.io](https://sq.io).
Read the [overview](https://sq.io/docs/overview/), and
[tutorial](https://sq.io/docs/tutorial/). The [cookbook](https://sq.io/docs/cookbook/) has
recipes for common tasks, and the [query guide](https://sq.io/docs/query) covers `sq`'s query language.

The major concept is: `sq` operates on data sources, which are treated as SQL databases (even if the
source is really a CSV or XLSX file etc.).

In a nutshell, you [`sq add`](https://sq.io/docs/cmd/add) a source (giving it a
[`handle`](https://sq.io/docs/concepts#handle)), and then execute commands against the source.

### Sources

Initially there are no [sources](https://sq.io/docs/source).

```shell
$ sq ls
```

Let's [add](https://sq.io/docs/cmd/add) a source. First we'll add a
[SQLite](https://sq.io/docs/drivers/sqlite) database, but this could also be
[Postgres](https://sq.io/docs/drivers/postgres),
[SQL Server](https://sq.io/docs/drivers/sqlserver),
[MySQL](https://sq.io/docs/drivers/mysql), [Oracle](https://sq.io/docs/drivers/oracle) etc.,
or a document source such as [Excel](https://sq.io/docs/drivers/xlsx) or
[CSV](https://sq.io/docs/drivers/csv).

Download the sample DB, and `sq add` the source.

```shell
$ wget https://sq.io/testdata/sakila.db

$ sq add ./sakila.db
@sakila  sqlite3  sakila.db

$ sq ls -v
HANDLE   ACTIVE  DRIVER   LOCATION                         OPTIONS
@sakila  active  sqlite3  sqlite3:///Users/demo/sakila.db

$ sq ping @sakila
@sakila       1ms  pong

$ sq src
@sakila  sqlite3  sakila.db
```

The [`sq ping`](https://sq.io/docs/cmd/ping) command simply pings the source
to verify that it's available.

[`sq src`](https://sq.io/docs/cmd/src) lists the
[_active source_](https://sq.io/docs/source#active-source), which in our case is `@sakila`.
You can change the active source using `sq src @other_src`.
When there's an active source specified, you can usually omit the handle from `sq` commands.
Thus you could instead do:

```shell
$ sq ping
@sakila  1ms  pong
```

> [!TIP]
> Document sources such as CSV or Excel can be added from the local filesystem, or
> from an HTTP URL.
>
> ```shell
> $ sq add https://acme.s3.amazonaws.com/sales.csv
> ```
>
> ![sq inspect remote](site/static/images/repo/sq_inspect_remote_s3.png)
> See the [sources](https://sq.io/docs/source#download) docs for more.

### Query

Fundamentally, `sq` is for querying data. The jq-style syntax is covered in
detail in the [query guide](https://sq.io/docs/query).

![sq query where slq](site/static/images/repo/sq_query_where_slq.png)

The above query selected some rows from the `actor` table. You could also
use [native SQL](https://sq.io/docs/cmd/sql), e.g.:

![sq query where sql](site/static/images/repo/sq_query_where_sql.png)

But we're flying a bit blind here: how did we know about the `actor` table?

### Inspect

[`sq inspect`](https://sq.io/docs/inspect) is your friend.

![sq inspect](site/static/images/repo/sq_inspect_source_text.png)

Use [`sq inspect -v`](https://sq.io/docs/cmd/inspect) to see more detail.
Or use [`-j`](https://sq.io/docs/output#json) to get JSON output:

![sq inspect -j](site/static/images/repo/sq_inspect_sakila_sqlite_json.png)

Combine `sq inspect` with [jq](https://jqlang.github.io/jq/) for some useful capabilities.
Here's how to [list](https://sq.io/docs/cookbook#list-table-names)
all the table names in the active source:

```shell
$ sq inspect -j | jq -r '.tables[] | .name'
actor
address
category
city
country
customer
[...]
```

And here's how you
could [export](https://sq.io/docs/cookbook#export-all-table-data-to-csv) each table
to a CSV file:

```shell
$ sq inspect -j | jq -r '.tables[] | .name' | xargs -I % sq .% --csv --output %.csv
$ ls
actor.csv     city.csv      customer_list.csv  film_category.csv  inventory.csv  rental.csv                  staff.csv
address.csv   country.csv   film.csv           film_list.csv      language.csv   sales_by_film_category.csv  staff_list.csv
category.csv  customer.csv  film_actor.csv     film_text.csv      payment.csv    sales_by_store.csv          store.csv
```

Note that you can also inspect an individual table:

![sq inspect actor verbose](site/static/images/repo/sq_inspect_actor_verbose.png)

Read more about [`sq inspect`](https://sq.io/docs/inspect).

### Diff

Use [`sq diff`](https://sq.io/docs/diff) to compare metadata, or row data, for sources,
or individual tables.

The default behavior is to diff table schema and row counts. Table row data is not compared
in this mode.

![sq diff](site/static/images/repo/sq_diff_src_default.png)

Use [`--data`](https://sq.io/docs/diff#--data) to compare row data.

![sq diff data](site/static/images/repo/sq_diff_table_data.png)

There are many more options available. See the [diff docs](https://sq.io/docs/diff).

### Insert query results

`sq` query results can be [output](https://sq.io/docs/output) in various formats
([`text`](https://sq.io/docs/output#text),
[`json`](https://sq.io/docs/output#json),
[`csv`](https://sq.io/docs/output#csv), etc.). Those results can also be "outputted"
as an [_insert_](https://sq.io/docs/output#insert) into a database table.

That is, you can use `sq` to insert results from a Postgres query into a MySQL table,
or copy an Excel worksheet into a SQLite table, or a push a CSV file into
a SQL Server table etc.

> [!TIP]
> If you want to copy a table inside the same (database) source,
> use [`sq tbl copy`](https://sq.io/docs/cmd/tbl-copy) instead, which uses the database's
> native table copy functionality.

Here we query a CSV file, and insert the results into a Postgres table.

![sq query insert inspect](site/static/images/repo/sq_query_insert_inspect.png)

### Cross-source joins

`sq` can perform the usual [joins](https://sq.io/docs/query#joins). Here's how you would
join tables `actor`, `film_actor`, and `film`:

```shell
$ sq '.actor | join(.film_actor, .actor_id) | join(.film, .film_id) | .first_name, .last_name, .title'
```

But `sq` can also join across data sources. That is, you can join an Excel worksheet with a
Postgres table, or join a CSV file with MySQL, and so on.

This example joins a Postgres database, an Excel worksheet, and a CSV file.

![sq join multi source](site/static/images/repo/sq_join_multi_source.png)

Read more about cross-source joins in the [query guide](https://sq.io/docs/query#joins).

### Table commands

`sq` provides several handy commands for working with tables:
[`tbl copy`](https://sq.io/docs/cmd/tbl-copy), [`tbl truncate`](https://sq.io/docs/cmd/tbl-truncate)
and [`tbl drop`](https://sq.io/docs/cmd/tbl-drop).
Note that these commands work directly
against SQL database sources, using their native SQL commands.

```shell
$ sq tbl copy .actor .actor_copy
Copied table: @sakila.actor --> @sakila.actor_copy (200 rows copied)

$ sq tbl truncate .actor_copy
Truncated 200 rows from @sakila.actor_copy

$ sq tbl drop .actor_copy
Dropped table @sakila.actor_copy
```

### UNIX pipes

For file-based sources (such as CSV or XLSX), you can `sq add` the source file,
but you can also pipe it:

```shell
$ cat ./example.xlsx | sq .Sheet1
```

Similarly, you can inspect:

```shell
$ cat ./example.xlsx | sq inspect
```

## Output formats

`sq` has many [output formats](https://sq.io/docs/output):

- `--text`: [Text](https://sq.io/docs/output#text)
- `--json`: [JSON](https://sq.io/docs/output#json)
- `--jsona`: [JSON Array](https://sq.io/docs/output#jsona)
- `--jsonl`: [JSON Lines](https://sq.io/docs/output#jsonl)
- `--csv` / `--tsv` : [CSV](https://sq.io/docs/output#csv) / [TSV](https://sq.io/docs/output#tsv)
- `--xlsx`: [XLSX](https://sq.io/docs/output#xlsx) (Microsoft Excel)
- `--html`: [HTML](https://sq.io/docs/output#html)
- `--xml`: [XML](https://sq.io/docs/output#xml)
- `--yaml`: [YAML](https://sq.io/docs/output#yaml)
- `--markdown`: [Markdown](https://sq.io/docs/output#markdown)
- `--raw`: [Raw](https://sq.io/docs/output#raw) (bytes)

## Contributing

Bug reports, feature requests, and pull requests are welcome. Start with
[CONTRIBUTING.md](./CONTRIBUTING.md). Contributor and maintainer docs
(architecture, drivers, grammar, workflows) are indexed in
[`docs/README.md`](./docs/README.md), and [AGENTS.md](./AGENTS.md) covers
AI-agent conventions.

## CHANGELOG

See [CHANGELOG.md](./CHANGELOG.md).

## Acknowledgements

- Thanks to [Diego Souza](https://github.com/diegosouza) for creating
  the [Arch Linux package](https://aur.archlinux.org/packages/sq-bin), and [`@icp`](https://github.com/icp1994)
  for creating the [Void Linux package](https://github.com/void-linux/void-packages/blob/master/srcpkgs/sq/template).
- Much inspiration is owed to [jq](https://jqlang.github.io/jq/).
- See [`go.mod`](https://github.com/neilotoole/sq/blob/master/go.mod) for a list of third-party
  packages.
- `sq` imports a bunch of [`usql`](https://github.com/xo/usql) functionality.
- Additionally, `sq` incorporates a modified version of
  [`olekukonko/tablewriter`](https://github.com/olekukonko/tablewriter).
- The [_Sakila_](https://dev.mysql.com/doc/sakila/en/) example databases were lifted
  from [jOOQ](https://github.com/jooq/jooq), which in turn owe their heritage to earlier work on
  Sakila.
- Date rendering via [`ncruces/go-strftime`](https://github.com/ncruces/go-strftime).
- A modified version [`dolmen-go/contextio`](https://github.com/dolmen-go/contextio) is
  incorporated into the codebase.
- [`djherbis/buffer`](https://github.com/djherbis/buffer) is used for caching.
- The human-friendly `text` log format handler is a fork of [`lmittmann/tint`](https://github.com/lmittmann/tint).

## Similar, related, or noteworthy projects

- [`usql`](https://github.com/xo/usql)
- [`textql`](https://github.com/dinedal/textql)
- [`golang-migrate`](https://github.com/golang-migrate/migrate)
- [`octosql`](https://github.com/cube2222/octosql)
- [`rq`](https://github.com/dflemstr/rq)
- [`miller`](https://github.com/johnkerl/miller)
- [`jsoncolor`](https://github.com/neilotoole/jsoncolor) is a JSON colorizer created for `sq`.
- [`streamcache`](https://github.com/neilotoole/streamcache) is a Go in-memory byte cache
  mechanism created for `sq`.
- [`fifomu`](https://github.com/neilotoole/fifomu) is a FIFO mutex, used by `streamcache`,
  and thus upstream in `sq`.
- [`tailbuf`](https://github.com/neilotoole/tailbuf) is a fixed-size object tail buffer
  created for `sq`.
- [`oncecache`](https://github.com/neilotoole/oncecache) is an in-memory object cache
  created for `sq`.
