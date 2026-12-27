---
title: Inspect Guide
description: Inspect source or table metadata
lead: ""
draft: false
images:
weight: 1220
toc: true
url: /docs/inspect
sidebar_skip: true
docs_navigation: true
section_nav: true
section_nav_index: Inspect Guide
---

[`sq inspect`](/docs/cmd/inspect) inspects metadata (schema/structure, tables, columns) for a source,
or for an individual table. When used with `--json`, the output of `sq inspect` can
be fed into other tools such as [jq](https://jqlang.github.io/jq/) to enable complex data pipelines.

This page is a guide to `sq inspect`. For what each field of the output means, see the output
reference for [source](/docs/inspect/source), [table](/docs/inspect/table),
[database properties](/docs/inspect/dbprops), [catalogs](/docs/inspect/catalogs) and
[schemata](/docs/inspect/schemata).

Upgrading `sq`? See the [output changelog](/docs/inspect/changelog) for what changed in
each release and how to update your scripts.

Let's start off with a single source, a Postgres [Sakila](https://github.com/neilotoole/sq/blob/master/docs/SAKILA.md) database:

```shell
# Start the Postgres container
$ docker run -d -p 5432:5432 sakiladb/postgres:18

# Add the source
$ sq add postgres://sakila:p_ssW0rd@localhost/sakila --handle @sakila_pg
@sakila_pg  postgres  sakila@localhost/sakila
```

## Inspect source

Use `sq inspect @sakila_pg` to inspect the source.

{{< alert icon="👉" >}}
You can also use `sq inspect` with `stdin`, e.g.:

```shell
$ cat actor.csv | sq inspect
```

If `sq` can't detect the format of the piped data, or detects the wrong format, specify the driver
with `--ingest.driver`:

```shell
$ printf 'name,score\nalice,90\nbob,85\n' | sq inspect --ingest.driver csv
SOURCE  DRIVER  NAME    FQ NAME  SIZE   TABLES  VIEWS  LOCATION
@stdin  csv     @stdin  @stdin   27.0B  1       0      @stdin

NAME  TYPE   ROWS  COLS
data  table  2     name, score
```

The piped data is the source `@stdin`, which is also the active source, so you can name it or one
of its tables, as in a query: `cat actor.csv | sq inspect @stdin.data`, or `.data`.

Note that `stdin` sources can't take advantage of [ingest caching](/docs/source#ingest), because
the `stdin` pipe is "anonymous", and `sq` can't do a cache lookup for it. If you're going to
repeatedly inspect the same `stdin` data, you should probably just [`sq add`](/docs/source#add) it.
{{< /alert >}}

By default, `sq inspect` includes tables, views and columns. For the database version and settings
without per-table details, see [`--overview -v`](#source-overview).

For what each field in the `--json` and `--yaml` output means, see the
[source output reference](/docs/inspect/source).

## Output formats

<a id="--text-default"></a>

### `text`

```shell
$ sq inspect @sakila_pg
```

![sq inspect source text](sq_inspect_source_text.png)

<a id="--verbose"></a>

To see more detail, use the `--verbose` (`-v`) flag with the `text` format.

![sq inspect source verbose](sq_inspect_source_text_verbose.png)

<a id="--yaml"></a>

### `yaml`

The `yaml` format (`--yaml` / `-y`) renders the full output, and is reasonably
human-readable.

![sq inspect source yaml](sq_inspect_source_yaml.png)

{{< alert icon="⚠️" >}}
If the schema is large and complex, it can take some time (a few seconds or longer)
for `sq` to introspect the schema.
{{< /alert >}}

<a id="--json"></a>

### `json`

The `json` format (`--json` / `-j`) renders the same content as `yaml`, but is more
suited for use with other tools, such as [jq](https://jqlang.github.io/jq/).

![sq_inspect_source json](sq_inspect_source_json.png)

Here's an example of using `sq` with jq to list all table names:

```shell
$ sq inspect -j | jq -r '.tables[] | .name'
```

![sq_inspect_pipe_jq_table_names](sq_inspect_pipe_jq_table_names.png)

See more examples in the [cookbook](/docs/cookbook).

<a id="--markdown"></a>

### `markdown`

The `markdown` format (`--markdown` or `-f markdown`) produces a schema document that you can add to
project docs or a pull request. It has:

- A source overview
- The columns, keys, constraints and indexes of each table
- A [Mermaid](https://mermaid.js.org) entity-relationship diagram, showing every table and its
  foreign-key relationships

GitHub, GitLab and most Markdown viewers render the diagram inline.

```shell
# Redirect output to sakila.md
$ sq inspect @sakila_pg --markdown > sakila.md

# Or just use the -o/--output flag
$ sq inspect @sakila_pg --markdown -o sakila.md

# Output just for the actor table.
$ sq inspect @sakila_pg.actor --markdown -o actor.md
```

![sq_inspect_markdown](sq_inspect_md.png)

<a id="--html"></a>

### `html`

The `html` format (`--html` or `-f html`) produces the same document as [`markdown`](#markdown), but
as a standalone HTML page that you can open in a browser. [Mermaid](https://mermaid.js.org) renders
the diagrams in the page.

```shell
$ sq inspect @sakila_pg --html

# Equivalent, using the generic format flag:
$ sq inspect @sakila_pg -f html

# Write the document to a file with the --output (-o) flag:
$ sq inspect @sakila_pg --html -o sakila.html

# Or to open directly in a browser (macOS):
$ sq inspect @sakila_pg --html > sakila.html && open sakila.html
```

{{< alert icon="👉" >}}
See the [**live example**](/examples/sakila.html): the `html` schema document
for the Postgres [sakila](https://github.com/jOOQ/sakila) sample database.
Note that you can click on the diagram in your browser to zoom/pan etc.
{{< /alert >}}

![sq_inspect_html](sq_inspect_html.png)

By default, the page loads Mermaid.js from a CDN. This keeps the file small, but the diagram needs
internet access to render. For a self-contained page that works offline, set the
`format.html.embed-assets` option:

```shell
# Persistently, for all HTML output.
$ sq config set format.html.embed-assets true

# Or per invocation (overrides config for this run).
$ sq inspect @sakila_sl3 --html --format.html.embed-assets
```

As with `markdown`, the `--overview` (`-O`) mode omits the schema and
diagram, and inspecting a single table
(`sq inspect @sakila_sl3.film_actor --html`) renders just that table's section.

### `mermaid-erd`

The `mermaid-erd` format outputs only the source of the [Mermaid](https://mermaid.js.org)
entity-relationship diagram, with no code fence or HTML page around it. It's the same diagram that's
in the `markdown` and `html` documents. You can paste it into a Markdown file or the [Mermaid live editor](https://mermaid.live), or use it in a docs pipeline.

There's no dedicated flag for this format, so use `--format` (`-f`):

```shell
# Whole-source ERD.
$ sq inspect @sakila_pg --format=mermaid-erd

# Just the film_actor table (and its related tables).
$ sq inspect @sakila_pg.film_actor -f mermaid-erd

# Write the diagram to a file.
$ sq inspect @sakila_pg -f mermaid-erd -o sakila.mmd
```

```mermaid
%% sq inspect @sakila_pg.actor -f mermaid-erd
erDiagram
    actor {
        int actor_id PK
        text first_name
        text last_name
        datetime last_update
    }
    actor ||--o{ film_actor : "film_actor_actor_id_fkey"
```

The format covers only source and single-table schema inspection. Operations with no diagram, such
as `--overview` (`-O`), `--catalogs` or `--dbprops`, return an error rather than empty output.

### `svg-erd`

The `svg-erd` format renders the entity-relationship diagram as an **SVG image**. It uses an
embedded [Graphviz](https://graphviz.org) engine, so it needs no external tools, browser or network
access.

Each table is a box that lists its columns, with their types and `PK`/`FK` markers. Crow's-foot
lines show the foreign keys.

Select the format with `--format` (`-f`):

```shell
# Whole-source ERD to a file.
$ sq inspect @sakila_pg --format=svg-erd -o sakila-schema.svg

# Just the actor table (and its related tables).
$ sq inspect @sakila_pg.actor -f svg-erd -o actor.svg

# SVG is text, so it can also go to stdout / a pipe.
$ sq inspect @sakila_pg -f svg-erd > sakila-schema.svg
```

The rendered diagram looks like this (here the whole [sakila](https://github.com/jOOQ/sakila)
schema); `png-erd` produces the same image as a PNG:

![sq inspect schema ERD image](sq_inspect_erd.png)

### `png-erd`

The `png-erd` format renders the same diagram as `svg-erd`, but as a **PNG image**. It's handy for
adding a picture of a schema to a README, ticket or chat message. Like `svg-erd`, it uses the
embedded Graphviz engine.

PNG is binary, so `png-erd` requires a file target: pass `-o`/`--output` (or
redirect stdout). Writing it directly to a terminal is refused, to avoid
corrupting the terminal.

```shell
$ sq inspect @sakila_pg --format=png-erd -o sakila-schema.png

# Single table.
$ sq inspect @sakila_pg.actor -f png-erd -o actor.png
```

Like `mermaid-erd`, both `svg-erd` and `png-erd` cover only source and
single-table schema inspection; operations with no diagram (`--overview`,
`--catalogs`, `--dbprops`) return an error.

{{< alert icon="👉" >}}
The `svg-erd` and `png-erd` diagrams are laid out by Graphviz, so they look different from the
[Mermaid](https://mermaid.js.org) diagrams in the other formats. For the Mermaid layout, use
`mermaid-erd`. For a self-contained image file, use `svg-erd` or `png-erd`.
{{< /alert >}}

## Source overview

Use `--overview` (`-O`) to skip reading detailed metadata for each table and view. This can save
time on large schemas.

![sq inspect overview text](sq_inspect_source_overview_text.png)

To see the database version and settings together, use **`--overview -v`** with YAML or JSON.
SQLite and rqlite can include a list of tables and views in `db_properties.table_list`.

| What you want                     | Command                                      |
| --------------------------------- | -------------------------------------------- |
| Source details, including version | `sq inspect @sakila_pg --overview --yaml`    |
| Source details and settings       | `sq inspect @sakila_pg --overview -v --yaml` |
| Settings alone                    | `sq inspect @sakila_pg --dbprops --yaml`     |

Here's an excerpt from `sq inspect @sakila_pg --overview -v --yaml`. The database version
appears at the top level. The settings appear under
[`db_properties`](/docs/inspect/source#source-db_properties) when the driver provides them.

```yaml
# ...
schema: public
catalog: sakila
# ...
db_version: "18.7"
# ...
db_properties:
  DateStyle: ISO, MDY
  IntervalStyle: postgres
  TimeZone: UTC
  # ...
```

[Full YAML output](https://github.com/neilotoole/sq/blob/master/site/examples/inspect/source-sakila_pg-overview-verbose.yaml)

## Database properties

Use `--dbprops` for the database properties alone. To include the database version and other
source details, use [`--overview -v`](#source-overview) with `--yaml` or `--json`.

```shell
$ sq inspect @sakila_pg --dbprops
```

![sq_inspect_source_dbprops_pg_text](sq_inspect_source_dbprops_pg_text.png)

Use `--dbprops` with `--yaml` or `--json` to get the properties in machine-readable
format. Note that while the returned structure is generally a set of key-value
pairs, the specifics can vary significantly from one driver type to another.
For SQLite's list-valued pragmas and examples from other engines, see the
[database properties output reference](/docs/inspect/dbprops).

## Catalogs

The `--catalogs` mode lists the [catalogs](/docs/concepts#schema--catalog) (databases)
available in the source.

![sq inspect source catalogs pg yaml](sq_inspect_source_catalogs_yaml.png)

For what each field means, see the [catalogs output reference](/docs/inspect/catalogs).

## Schemata

Like `--catalogs`, the `--schemata` mode lists the [schemas](/docs/concepts#schema--catalog)
available in the source.

![sq inspect source schemata pg yaml](sq_inspect_source_schemata_yaml.png)

For what each field in the `--json` and `--yaml` output means, see the
[schemata output reference](/docs/inspect/schemata).

To list the schemas in a specific catalog, supply `CATALOG.` to the
[`--src.schema`](/docs/source#source-override) flag:

```shell
# List the schemas in the "sakila" catalog.
$ sq inspect @sakila_pg --schemata --src.schema sakila.
```

## Inspect table

In addition to inspecting a source, you can drill down on a specific table.

```shell
$ sq inspect @sakila_pg.actor
```

![sq inspect table text](sq_inspect_table_text.png)

Use `--verbose` mode for more detail:

![sq inspect table text verbose](sq_inspect_table_text_verbose.png)

And, as you might expect, you can also see the output in `--json` and `--yaml` formats.

![sq inspect table json](sq_inspect_table_json.png)

For what each field in the `--json` and `--yaml` output means, see the
[table output reference](/docs/inspect/table).

{{< alert icon="👉" >}}
Note that the `--overview` and `--dbprops` flags apply only to inspecting sources,
not tables.
{{< /alert >}}

## Foreign-key relationships

`sq inspect` reports foreign-key constraints for any SQL source that supports them (SQLite,
rqlite, Postgres, MySQL, SQL Server, Oracle, DuckDB, Databricks, BigQuery). They're in each table's
`fk` object. The same foreign key appears twice, once from each side:

- `tables[].fk.outgoing`: constraints declared on this table. They tell you what its rows depend on.
- `tables[].fk.incoming`: constraints on other tables that reference this one. They tell you what
  depends on its rows, and so what else would break if you deleted one.

Composite foreign keys are supported by every driver. MySQL and SQL Server report references
across schemas or catalogs. On Postgres and Oracle, an outgoing key that points to another
schema includes `ref_schema`. The incoming list only includes keys declared in the selected
schema, even when you inspect a single table. That's the source's schema override, or the
session's current schema if there isn't one.
DuckDB's `duckdb_constraints()` view does not expose the referenced
table's schema, so a DuckDB FK that crosses schemas is reported as
same-schema.

BigQuery reports `fk.incoming` only when you inspect the source, not a single table.

The `on_delete` and `on_update` referential actions are surfaced
where the driver reports them (Oracle exposes `on_delete` only;
DuckDB's `duckdb_constraints()` view doesn't expose either action, so
both fields are left empty for DuckDB sources).

For example, to list the foreign keys from child tables to parent tables in the
[Sakila](https://github.com/neilotoole/sq/blob/master/docs/SAKILA.md) schema:

```shell
$ sq inspect -j @sakila_pg | jq -r '
  .tables[]
  | .name as $child
  | .fk.outgoing[]?
  | "\($child).\(.columns | join(",")) -> \(.ref_table).\(.ref_columns | join(","))"'
address.city_id -> city.city_id
city.country_id -> country.country_id
customer.address_id -> address.address_id
customer.store_id -> store.store_id
...
```

### Filtering composites

A composite constraint (a foreign key, unique constraint or index on more than one column) is a
single entry. Its `columns` array lists every column, in declaration order. To find the composites,
filter on the number of columns:

```shell
# Composite foreign keys only
$ sq inspect -j @sakila_pg | jq -r '
  .tables[] | .fk.outgoing[]?
  | select((.columns | length) > 1)
  | "\(.table)(\(.columns | join(","))) -> \(.ref_table)(\(.ref_columns | join(",")))"'
```

The same pattern works for `unique_constraints[]` and `indexes[]`.

The `--verbose` text output also gains an `FK` column listing the
referenced table and columns for each FK column.

{{< alert icon="👉" >}}
ClickHouse and Cassandra have no foreign keys, and so report no FK metadata.
{{< /alert >}}

## Unique constraints and indexes

In addition to foreign keys, each table reports its UNIQUE constraints
and the physical indexes that back it:

- `tables[].unique_constraints`: `UNIQUE` declarations, inline or with `ALTER TABLE ADD CONSTRAINT`.
  The columns of a composite constraint are in declaration order. Primary keys aren't repeated here:
  see `columns[].primary_key`.
- `tables[].indexes`: physical indexes. These include the indexes behind the primary key and unique
  constraints, and those created with `CREATE INDEX`. Each entry has `unique`, `primary` and a
  `type` that depends on the driver, such as `BTREE`, `HASH` or `NONCLUSTERED`.

DuckDB lists only the indexes created with `CREATE INDEX`. For its primary keys and unique
constraints, use `columns[].primary_key` and `unique_constraints`.

For example, list non-unique indexes per table:

```shell
$ sq inspect -j @sakila_pg | jq -r '
  .tables[]
  | .name as $t
  | .indexes[]?
  | select(.unique == false)
  | "\($t).\(.name) (\(.columns | join(","))) [\(.type)]"'
```

### How verbose text marks redundant index entries

The `INDEXES` column of `sq inspect --verbose` text output applies
two display rules so the column reads cleanly without losing
information:

- **Indexes behind a primary key are left out.** The `PK` column already marks those columns.
- **Indexes behind a unique constraint are muted.** The name is in parentheses, and in faint italics
  on a color terminal. The constraint's own name appears under `UNIQUE`. `sq` matches the two by
  their columns, not by name, so SQLite's generated `sqlite_autoindex_*` indexes are matched too.

```text
NAME     TYPE   ROWS  COLS  NAME        TYPE               PK  AUTO  FK  INDEXES                               UNIQUE
demo_uc  table  0     5     id          integer            pk
                            email       character varying                (demo_uc_email_key), idx_solo_unique  demo_uc_email_key
                            first_name  character varying                (uniq_full_name)                      uniq_full_name
                            last_name   character varying                (uniq_full_name)                      uniq_full_name
                            nickname    character varying                idx_demo_nickname
```

A user-declared `CREATE UNIQUE INDEX` that doesn't back any formal
constraint (e.g. `idx_solo_unique` above) renders unmuted, alongside
the parenthesized constraint-backing entry.

These display rules apply only to the verbose text renderer. The
JSON and YAML formats always emit the full `tables[].indexes` slice
— every physical index, including PK- and UC-backing ones — so
tooling consuming the machine-readable forms sees the complete
picture.

## Layout

A table's `layout` reports how the database arranges its rows:

- `layout.sort_order`: the order the database keeps the rows in, one entry per key position, in
  key order. Each entry has a `direction`, `asc` or `desc`.
- `layout.partitioning`: how the table is split into partitions: the partitioning `method`, and
  the key positions in `keys`.

Each key position has either `column`, for a plain column, or `expr`, for an expression, as the
database reports it. A table with neither a sort order nor partitioning has no `layout`. The field
appears in the JSON and YAML output only.

Only ClickHouse and Cassandra report `layout` so far. A MergeTree table's sorting key (its
`ORDER BY`) gives `sort_order`, and its partition key gives `partitioning`, with the method `value`:
ClickHouse creates one partition per distinct value of the key. A Cassandra table's partition key
gives `partitioning`, also with the method `value`. Its clustering columns give `sort_order`, the
order of the rows within each partition.

If `sq` can't read the directions of a table's sorting key, which is rare, it leaves `sort_order`
out rather than guess. So a table without `sort_order` can still have a sorting key.

For example, add an `events` table, which isn't part of Sakila, to `@sakila_ch`:

```sql
CREATE TABLE events (ts DateTime, user_id UInt64, event String)
ENGINE = MergeTree PARTITION BY toYYYYMM(ts) ORDER BY (user_id, toDate(ts));
```

Its layout:

```shell
$ sq inspect -y @sakila_ch.events
name: events
name_fq: sakila.events
table_type: table
table_type_db: MergeTree
row_count: 0
size: 0
columns:
- name: ts
  position: 1
  primary_key: false
  base_type: DateTime
  column_type: DateTime
  kind: datetime
  nullable: false
- name: user_id
  position: 2
  primary_key: false
  base_type: UInt64
  column_type: UInt64
  kind: int
  nullable: false
- name: event
  position: 3
  primary_key: false
  base_type: String
  column_type: String
  kind: text
  nullable: false
layout:
  sort_order:
  - column: user_id
    direction: asc
  - expr: toDate(ts)
    direction: asc
  partitioning:
    method: value
    keys:
    - expr: toYYYYMM(ts)
```

With `jq`, `.column // .expr` gives a key position's column or expression:

```shell
# The sort order, one key position per line.
$ sq inspect -j @sakila_ch.events | jq -r '.layout.sort_order[] | "\(.column // .expr) \(.direction)"'
user_id asc
toDate(ts) asc

# The partitioned tables in a source.
$ sq inspect -j @sakila_ch | jq -r '.tables[] | select(.layout.partitioning) | .name'
events
```

## Override active schema

By default, `sq inspect` uses the active [schema](/docs/concepts#schema--catalog)
for the source. You can override the active schema (and catalog)
using the [`--src.schema`](/docs/source#source-override) flag. See the
[sources](/docs/source#source-override) section for a fuller explanation of `--src.schema`,
but here's a quick example of
inspecting Postgres's `information_schema` schema:

```shell
$ sq inspect @sakila_pg --src.schema sakila.information_schema
SOURCE      DRIVER    NAME    FQ NAME                    SIZE    TABLES  VIEWS  LOCATION
@sakila_pg  postgres  sakila  sakila.information_schema  15.8MB  4       65     postgres://sakila:xxxxx@localhost/sakila

NAME                                   TYPE   ROWS   COLS
sql_features                           table  755    feature_id, feature_name, sub_feature_id, sub_feature_name, is_supported, is_verified_by, comments
sql_implementation_info                table  12     implementation_info_id, implementation_info_name, integer_value, character_value, comments
sql_parts                              table  11     feature_id, feature_name, is_supported, is_verified_by, comments
sql_sizing                             table  23     sizing_id, sizing_name, supported_value, comments
...
```
