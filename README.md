# `sq` data wrangler

[![Latest release](https://img.shields.io/github/v/release/neilotoole/sq?label=release)](https://github.com/neilotoole/sq/releases/latest)
![Main pipeline](https://github.com/neilotoole/sq/actions/workflows/main.yml/badge.svg)
[![codecov](https://codecov.io/gh/neilotoole/sq/graph/badge.svg)](https://codecov.io/gh/neilotoole/sq)
[![OpenSSF Best Practices](https://img.shields.io/cii/percentage/6857?label=OpenSSF)](https://www.bestpractices.dev/projects/6857)\
[![Go Reference](https://pkg.go.dev/badge/github.com/neilotoole/sq.svg)](https://pkg.go.dev/github.com/neilotoole/sq)
[![License](https://img.shields.io/badge/License-MIT-blue.svg)](https://github.com/neilotoole/sq/blob/master/LICENSE)
[![Packaging status](https://repology.org/badge/tiny-repos/sq.svg)](https://repology.org/project/sq/versions)
[![Discussions](https://img.shields.io/badge/Discussions-181717?logo=github&logoColor=white)](https://github.com/neilotoole/sq/discussions)

_`sq`: the ergonomic lovechild of SQL+jq_

`sq` is a command-line data wrangler for SQL databases and file formats like
CSV, Excel, and JSON. It plays (and pipes) nicely with [jq](https://jqlang.org/) and other
command-line tools.

Explore an unfamiliar schema, join a CSV file to a Postgres table, or load an Excel worksheet
into SQLite, and much more.

**[CHANGELOG](./CHANGELOG.md) · [Install](#install) · [Try it](#try-it) ·
[Data sources](#data-sources) · [Output options](#output-options) ·
[Docs](https://sq.io/docs) ·
[Tutorial](https://sq.io/docs/tutorial) · [Contributing](./CONTRIBUTING.md)**

## Query data

_SLQ_, the [query language](https://sq.io/docs/query) of `sq`, combines SQL with jq-style pipelines.
This query below starts with the `actor` table in Postgres, selects the `first_name` and `last_name`
columns, then takes two rows. Add [`--jsonl`](https://sq.io/docs/output#jsonl) to get one JSON
object per line.

In the examples below, `@sakila/pg` is the [handle](https://sq.io/docs/source) for a Postgres
instance of [Sakila](https://github.com/sakiladb), a sample database.

![An SLQ query selects two actors' names from Postgres and displays them as a table and as JSON Lines](site/static/images/repo/splash.png)

Prefer regular old SQL over this new-fangled `sq` syntax?
[`sq sql`](https://sq.io/docs/cmd/sql) runs your database's native SQL.

## Inspect data sources

How did we know there was an `actor` table, or which columns to select?

[`sq inspect`](https://sq.io/docs/inspect) reveals the structure of a data source, whether it's
a Postgres database, an Excel workbook, or a CSV file. Use `sq inspect @sakila/pg` to inspect the
entire data source, or `sq inspect @sakila/pg.actor` to focus on the `actor` table.
Add `-v` ([`--verbose`](https://sq.io/docs/inspect#--verbose)) to see more detail, such as data
types, keys, and indexes.

![sq inspect shows 200 rows and four columns in actor. Adding -v reveals types, the actor_id primary key, and the last_name index.](site/static/images/repo/sq_inspect_actor.png)

Use [`--json`](https://sq.io/docs/inspect#json) or [`--yaml`](https://sq.io/docs/inspect#yaml)
to get machine-readable metadata. For example, pipe the JSON to [jq](https://jqlang.org/)
to see the metadata for the first column of the `actor` table.

```shell
sq inspect @sakila/pg.actor --json | jq '.columns[0]'
```

```json
{
  "name": "actor_id",
  "position": 1,
  "primary_key": true,
  "base_type": "integer",
  "column_type": "integer",
  "kind": "int",
  "nullable": false,
  "default_value": "nextval('public.actor_actor_id_seq'::regclass)"
}
```

## Visualize schemas

Use [`sq inspect`](https://sq.io/docs/inspect#mermaid-erd) to generate an entity-relationship
diagram (ERD) for an entire database or a single table. Here, the `film_actor` table links
actors to films.

```shell
sq inspect @sakila/pg.film_actor --format mermaid-erd > film_actor.mmd
```

```mermaid
erDiagram
    film_actor {
        int actor_id PK,FK
        int film_id PK,FK
        datetime last_update
    }
    actor ||--o{ film_actor : "film_actor_actor_id_fkey"
    film ||--o{ film_actor : "film_actor_film_id_fkey"
```

Paste the contents of `film_actor.mmd` into a `mermaid` code block in a README, issue, or pull
request. Conveniently, GitHub
[renders the diagram](https://docs.github.com/en/get-started/writing-on-github/working-with-advanced-formatting/creating-diagrams)
automatically, as you can see above.

You can also export the diagram as a standalone [SVG](https://sq.io/docs/inspect#svg-erd) or
[PNG](https://sq.io/docs/inspect#png-erd) image.

Generate complete schema documentation in [Markdown](https://sq.io/docs/inspect#markdown)
or [HTML](https://sq.io/docs/inspect#html), including ERDs, table and column definitions,
keys, indexes, and constraints. See [example HTML output](https://sq.io/examples/sakila.html) for the
`@sakila/pg` Postgres data source.

```shell
sq inspect @sakila/pg --markdown -o schema.md
sq inspect @sakila/pg --html -o schema.html
```

## Join data across sources

Which films did each actor appear in? The actors are in Postgres, the cast lists are in an
Excel workbook, and the film titles are in a CSV file.

One [cross-source query](https://sq.io/docs/query#cross-source-joins) joins all three
on `actor_id` and `film_id`.

![A single sq query joins Postgres, Excel, and CSV to list actors alongside their film titles](site/static/images/repo/sq_join_multi_source.png)

Add `--xlsx` to [export the results](https://sq.io/docs/output#xlsx) to a spreadsheet, or
[`--insert`](https://sq.io/docs/output#insert) to write them directly to a database table.

## Compare data sources

[`sq diff`](https://sq.io/docs/diff) compares entire data sources or individual tables.
By default, it compares schemas and row counts. Add the `--data` flag to see which rows differ.

The `actor` table's `last_name` value for actor `200` is `TEMPLE` in production and `KELLY` in staging.
Actor `201` appears only in staging.

![sq diff --data compares production with staging and shows a changed last name and an extra row in staging](site/static/images/repo/sq_diff_table_data.png)

## More features

- Query CSV, Excel, and JSON files directly from a URL. `sq` caches the download for reuse.
  [Remote files](https://sq.io/docs/source#download)
- Organize saved sources by environment with handles like `@dev/sales` and `@prod/sales`.
  [Source groups](https://sq.io/docs/source#groups)
- Manage database tables with [`sq tbl copy`](https://sq.io/docs/cmd/tbl-copy),
  [`sq tbl truncate`](https://sq.io/docs/cmd/tbl-truncate), and
  [`sq tbl drop`](https://sq.io/docs/cmd/tbl-drop).
- Tab-complete commands, flags, source handles, and table names.
  [Shell completion](https://sq.io/docs/cmd/completion)

## Data sources

Use the same `sq` commands to inspect and query a database table, an Excel worksheet, or a CSV file.

<table>
  <tr>
    <th scope="row" align="left">Databases</th>
    <td>
      <a href="https://sq.io/docs/drivers/postgres">Postgres</a>,
      <a href="https://sq.io/docs/drivers/mysql">MySQL</a>,
      <a href="https://sq.io/docs/drivers/mysql#mariadb">MariaDB</a>,
      <a href="https://sq.io/docs/drivers/sqlite">SQLite</a>,
      <a href="https://sq.io/docs/drivers/duckdb">DuckDB</a>,
      <a href="https://sq.io/docs/drivers/sqlserver">SQL Server</a>,
      <a href="https://sq.io/docs/drivers/oracle">Oracle</a>,
      <a href="https://sq.io/docs/drivers/clickhouse">ClickHouse</a>,
      <a href="https://sq.io/docs/drivers/databricks">Databricks</a>,
      <a href="https://sq.io/docs/drivers/bigquery">BigQuery</a>,
      <a href="https://sq.io/docs/drivers/cassandra">Cassandra</a>,
      <a href="https://sq.io/docs/drivers/rqlite">rqlite</a>
    </td>
  </tr>
  <tr>
    <th scope="row" align="left">File&nbsp;types</th>
    <td>
      <a href="https://sq.io/docs/drivers/csv">CSV</a>,
      <a href="https://sq.io/docs/drivers/csv#delimiters">TSV</a>,
      <a href="https://sq.io/docs/drivers/xlsx">Excel (XLSX)</a>,
      <a href="https://sq.io/docs/drivers/parquet">Parquet</a>,
      <a href="https://sq.io/docs/drivers/json#json">JSON</a>,
      <a href="https://sq.io/docs/drivers/json#json-lines">JSON Lines</a>,
      <a href="https://sq.io/docs/drivers/json#json-array">JSON Array</a>
    </td>
  </tr>
</table>

Learn how to [add and manage data sources](https://sq.io/docs/source), or see the
[driver guide](https://sq.io/docs/drivers) for connection details and driver-specific options.

## Output options

By default, `sq` prints a [text table](https://sq.io/docs/output#text) in your terminal.
Use `--format` to change the [output format](https://sq.io/docs/output) without changing the query.
For example, `--format json`, `--json`, and `-j` all produce JSON.

<table>
  <tr>
    <th scope="row" align="left">Spreadsheets</th>
    <td>
      <a href="https://sq.io/docs/output#xlsx">Excel (XLSX)</a>,
      <a href="https://sq.io/docs/output#csv">CSV</a>,
      <a href="https://sq.io/docs/output#tsv">TSV</a>
    </td>
  </tr>
  <tr>
    <th scope="row" align="left">Scripts and pipelines</th>
    <td>
      <a href="https://sq.io/docs/output#json">JSON</a>,
      <a href="https://sq.io/docs/output#jsonl">JSON Lines</a>,
      <a href="https://sq.io/docs/output#jsona">JSON Array</a>,
      <a href="https://sq.io/docs/output#yaml">YAML</a>,
      <a href="https://sq.io/docs/output#xml">XML</a>,
      <a href="https://sq.io/docs/output#raw">raw bytes</a>
    </td>
  </tr>
  <tr>
    <th scope="row" align="left">Formatted tables</th>
    <td>
      <a href="https://sq.io/docs/output#markdown">Markdown</a>,
      <a href="https://sq.io/docs/output#html">HTML</a>
    </td>
  </tr>
</table>

Use [`--insert`](https://sq.io/docs/output#insert) to write query results directly to a database table.

## Install

| Environment      | Command                                                      |
| ---------------- | ------------------------------------------------------------ |
| macOS (Homebrew) | `brew install sq`                                            |
| Linux            | `sudo /bin/sh -c "$(curl -fsSL https://sq.io/install.sh)"`   |
| Windows (Scoop)  | `scoop install sq`                                           |
| Docker           | `docker run -it --rm neilotoole/sq zsh`                      |
| Kubernetes       | `kubectl run sq-shell -it --rm --image=neilotoole/sq -- zsh` |

On Arch or Alpine Linux, use the [Linux instructions](https://sq.io/docs/install#linux) instead.

The Docker and Kubernetes commands start an interactive shell with `sq`, `jq`, `yq`, `sqlite3`,
and [other tools](./packages/docker/README.md#included-tools). Use `neilotoole/sq:full` for Vim
and the additional standalone database clients.

<a name="source"></a>
<a name="build-from-source"></a>

See the [installation guide](https://sq.io/docs/install/other) for other package managers,
release binaries, and [building from source](https://sq.io/docs/install/other#source).

## Try it

Assuming you've [installed `sq`](#install) (`brew install sq` on macOS), pipe a sample CSV file
into it to see its columns and row count.

```shell
curl -fsSL https://sq.io/testdata/actor.csv | sq inspect
```

Now select the first three rows from `actor.csv`. Note that `sq` treats the file as a table
named `data`.

```shell
curl -fsSL https://sq.io/testdata/actor.csv | sq '.data | .first_name, .last_name | .[0:3]'
```

```text
first_name  last_name
PENELOPE    GUINESS
NICK        WAHLBERG
ED          CHASE
```

Follow the [tutorial](https://sq.io/docs/tutorial) to connect to a database and join it
with a CSV file.

## Documentation and community

- [sq.io](https://sq.io) has a lot more, including a [cookbook](https://sq.io/docs/cookbook),
  a [query guide](https://sq.io/docs/query), and the [command reference](https://sq.io/docs/cmd).
- [Agent skills](https://sq.io/docs/agent-skills) help coding assistants use `sq`.
- Ask a question in [Discussions](https://github.com/neilotoole/sq/discussions) or
  see [`CHANGELOG.md`](./CHANGELOG.md) for what's new.
- To report a bug, suggest a feature, or submit a PR, start with
  [`CONTRIBUTING.md`](./CONTRIBUTING.md).
  The full ensemble of [contributor docs](./docs/README.md)
  covers development, testing, and releases.

## Acknowledgements

Much gratitude to:

- [@stedolan](https://github.com/stedolan): for [jq](https://jqlang.org/), the _sine qua non_ of `sq`.
- [@drluckyspin](https://github.com/drluckyspin): indispensable co-maintainer, for all the help
  and guidance over the years.
- [@jamesainslie](https://github.com/jamesainslie): for keeping `sq` oriented towards the
  stately pleasure dome.
- [@otoolep](https://github.com/otoolep): for [rqlite](https://rqlite.io/) and general
  [Gaillimh](https://en.wikipedia.org/wiki/County_Galway)-ness.

Special thanks to the folks who made `sq` available through various package managers.

- [@gromgit](https://github.com/gromgit) ([Homebrew](https://formulae.brew.sh/formula/sq)),
  [@herbygillot](https://github.com/herbygillot)
  ([MacPorts](https://ports.macports.org/port/sq/)), and
  [@scillidan](https://github.com/scillidan)
  ([Scoop](https://github.com/ScoopInstaller/Main/blob/master/bucket/sq.json)).
- [@diegosouza](https://github.com/diegosouza)
  ([Arch Linux](https://aur.archlinux.org/packages/sq-bin)),
  [@icp1994](https://github.com/icp1994)
  ([Void Linux](https://github.com/void-linux/void-packages/blob/master/srcpkgs/sq/template)),
  [Celeste](https://github.com/alpinelinux/aports/commit/1b440741b474ac897f26f2588f0665425220a167)
  ([Alpine Linux](https://pkgs.alpinelinux.org/package/edge/community/x86_64/sq)), and
  [@ttyyls](https://github.com/ttyyls)
  ([Chimera Linux](https://github.com/chimera-linux/cports/blob/master/user/sq/template.py)).
- [@RaitoBezarius](https://github.com/RaitoBezarius)
  ([Nixpkgs](https://github.com/NixOS/nixpkgs/blob/master/pkgs/by-name/sq/sq/package.nix)) and
  [@olgeni](https://github.com/olgeni) ([FreeBSD](https://www.freshports.org/databases/sq/)).

And thanks to [everyone who has contributed](https://github.com/neilotoole/sq/graphs/contributors),
reported a bug, asked a question, or suggested an improvement.

`sq` is much obliged to the historical MySQL team for the
[Sakila sample database](https://dev.mysql.com/doc/sakila/en/) and to
[jOOQ](https://github.com/jOOQ/sakila) for porting it to other database engines.
Those ports form the basis of the [`sakiladb`](https://github.com/sakiladb) Docker images
we use to test `sq`.

See [`go.mod`](https://github.com/neilotoole/sq/blob/master/go.mod) for the Go libraries
that `sq` uses. Thanks also to the authors of
[tablewriter](https://github.com/olekukonko/tablewriter),
[contextio](https://github.com/dolmen-go/contextio), and [tint](https://github.com/lmittmann/tint),
whose code we've adapted for `sq`.

If you like `sq`, check out [csvkit](https://github.com/wireservice/csvkit),
[DuckDB](https://github.com/duckdb/duckdb), [Miller](https://github.com/johnkerl/miller),
[Nushell](https://github.com/nushell/nushell), [OctoSQL](https://github.com/cube2222/octosql),
[q](https://github.com/harelba/q), [tbls](https://github.com/k1LoW/tbls),
[TextQL](https://github.com/dinedal/textql), [usql](https://github.com/xo/usql),
and [VisiData](https://github.com/saulpw/visidata).
