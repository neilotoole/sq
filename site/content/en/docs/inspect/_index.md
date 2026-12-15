---
title: Inspect Guide
description: Inspect source or table metadata
lead: ""
draft: false
images:
weight: 1037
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

Let's start off with a single source, a Postgres [Sakila](https://github.com/neilotoole/sq/blob/master/docs/SAKILA.md) database:

```shell
# Start the Postgres container
$ docker run -d -p 5432:5432 sakiladb/postgres:12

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

This output includes the source
metadata, and the schema structure (tables, columns, etc.).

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

The `markdown` format (via `--markdown` or `-f markdown`) renders a schema
document suited for embedding in project docs or a pull request: a source
overview, per-table
column / key / constraint / index detail, and a
[Mermaid](https://mermaid.js.org) entity-relationship diagram. The diagram
renders inline on GitHub, GitLab, and most Markdown viewers, showing every
table and its foreign-key relationships.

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

The `html` format (via `--html` or `-f html`) renders the same schema document
as the `markdown` format — a source overview, per-table column / key /
constraint / index detail, and a [Mermaid](https://mermaid.js.org)
entity-relationship diagram —
but as a standalone HTML page. The diagrams are rendered client-side by
Mermaid.js, so the page can be opened directly in a browser.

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

By default, the page loads Mermaid.js from a CDN, producing a small file that
requires internet access to render the diagram. To produce a fully
self-contained document that renders offline, inline the Mermaid.js library
via the `format.html.embed-assets` option. Set it persistently with
`sq config set`, or per invocation with the matching
`--format.html.embed-assets` flag:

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

The `mermaid-erd` format emits just the bare
[Mermaid](https://mermaid.js.org) entity-relationship diagram source — the
same diagram embedded in the `markdown` and `html` schema documents, but
with nothing wrapped around it (no code fence, no HTML page). It's handy for
pasting into a Markdown file, the [Mermaid live editor](https://mermaid.live),
or a docs pipeline. There's no dedicated flag for it; select it via the
generic `--format` (`-f`) flag:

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

The format covers only source and single-table schema inspection. Operations
with no diagram — such as `--overview` (`-O`), `--catalogs`, or `--dbprops` —
return an error rather than empty output.

### `svg-erd`

The `svg-erd` format renders the schema entity-relationship diagram directly
to an **SVG image**, without piping the diagram source through a separate
rendering toolchain. The diagram is laid out and rendered natively by an
embedded [Graphviz](https://graphviz.org) engine, so it needs no external
tools, no browser, and no network access. Each table is drawn as a box of its
columns (with type and `PK`/`FK` markers) and foreign keys as crow's-foot
relationship edges. Select it via the generic `--format` (`-f`) flag:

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

The `png-erd` format renders the same entity-relationship diagram as
`svg-erd`, but as a **PNG image** — convenient for dropping a schema picture
into a README, ticket, or chat message. Like `svg-erd`, it's rendered natively
by the embedded Graphviz engine.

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
The `svg-erd` and `png-erd` diagrams are laid out by Graphviz, so they look
different from the [Mermaid](https://mermaid.js.org) diagrams produced by the
`markdown`, `html`, and `mermaid-erd` formats. Use `mermaid-erd` when you want
the Mermaid layout; use `svg-erd` / `png-erd` when you want a self-contained
image file with no external rendering step.
{{< /alert >}}

## Source overview

Sometimes you don't need the full schema, but still want to view the source
metadata. Use the `--overview` (`-O`) mode to see just the top-level metadata.
This excludes the schema structure, and is also much faster to complete.

![sq inspect overview text](sq_inspect_source_overview_text.png)

Well, that's not a lot of detail. The `--yaml` output is more useful:

![sq_inspect_overview_yaml](sq_inspect_source_overview_yaml.png)

The `--json` format produces similar output.

## Database properties

The `--dbprops` mode displays the underlying database's properties, server config,
and the like.

```shell
$ sq inspect @sakila_pg --dbprops
```

![sq_inspect_source_dbprops_pg_text](sq_inspect_source_dbprops_pg_text.png)

Use `--dbprops` with `--yaml` or `--json` to get the properties in machine-readable
format. Note that while the returned structure is generally a set of key-value
pairs, the specifics can vary significantly from one driver type to another.
Here's `--dbprops` from a [SQLite](/docs/drivers/sqlite/) database (in `--yaml` format):

![sq inspect source dbprops sqlite yaml](sq_inspect_source_dbprops_sqlite_yaml.png)

For more about the output, see the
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
# List the schemas in the "inventory" catalog.
$ sq inspect @sakila/pg12 --schemata --src.schema inventory.
```

## Inspect table

In additional to inspecting a source, you can drill down on a specific table.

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

`sq inspect` reports foreign-key constraints for any SQL source that
supports them (SQLite, Postgres, MySQL, SQL Server, Oracle, DuckDB).
The relationships appear under each table's `fk` object — the same FK
shows up once under its owning table's `fk.outgoing` and once under
the referenced table's `fk.incoming`:

- `tables[].fk.outgoing` — constraints declared on this table (its
  outgoing edges). Tells you what rows in this table depend on.
- `tables[].fk.incoming` — constraints declared on other tables whose
  referenced side is this table (its incoming edges). Tells you what
  depends on rows in this table. Useful for "blast radius" questions
  ("if I delete this row, what else breaks?") and for visualization
  tools that want to render the schema as a directed graph without
  walking every table to discover incoming edges.

Composite foreign keys are supported by every driver. Cross-schema
and cross-catalog references are reported by Postgres, MySQL, and
SQL Server. Oracle reports cross-schema references via `ref_schema`
for _outgoing_ FKs only — `fk.incoming` is scoped to the current
user's schema, so FKs from tables in other schemas are not surfaced.
DuckDB's `duckdb_constraints()` view does not expose the referenced
table's schema, so a DuckDB FK that crosses schemas is reported as
same-schema.

The `on_delete` and `on_update` referential actions are surfaced
where the driver reports them (Oracle exposes `on_delete` only;
DuckDB's `duckdb_constraints()` view doesn't expose either action, so
both fields are left empty for DuckDB sources).

For example, to list every parent → child relationship in the
[Sakila](https://github.com/neilotoole/sq/blob/master/docs/SAKILA.md) schema:

```shell
$ sq inspect -j @sakila_pg | jq -r '
  .tables[]
  | .name as $child
  | .fk.outgoing[]?
  | "\($child).\(.columns | join(",")) -> \(.ref_table).\(.ref_columns | join(","))"'
film.original_language_id -> language.language_id
film.language_id -> language.language_id
film_actor.actor_id -> actor.actor_id
film_actor.film_id -> film.film_id
...
```

### Filtering composites

Composite constraints (FK, unique, or index) are represented as a
single entry whose `columns` slice carries every participating column
in declaration order — single-column constraints are just the
one-element case. There's no separate `composite` flag because the
arity is the slice length, so `(.columns | length) > 1` is the
idiomatic filter:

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
ClickHouse has no foreign-key concept and so reports no FK metadata.
{{< /alert >}}

## Unique constraints and indexes

In addition to foreign keys, each table reports its UNIQUE constraints
and the physical indexes that back it:

- `tables[].unique_constraints` — UNIQUE declarations (inline or via
  `ALTER TABLE ADD CONSTRAINT`). Primary keys are reported separately
  via `columns[].primary_key` and are not repeated here. Composite
  members appear in declaration order.
- `tables[].indexes` — physical indexes, including the implicit
  PK-backing index, unique-constraint-backing indexes, and any
  user-declared `CREATE INDEX` entries. Each entry carries `unique`,
  `primary`, and a driver-specific `type` (e.g. `BTREE`, `HASH`,
  `NONCLUSTERED`). DuckDB is the exception: its `duckdb_indexes()`
  catalog only lists explicit `CREATE INDEX` definitions, so
  PK-backing and UNIQUE-backing indexes don't appear there. The PK
  and UNIQUE information is still available via
  `columns[].primary_key` and `unique_constraints`.

For example, list non-unique indexes per table:

```shell
$ sq inspect -j @sakila_pg | jq -r '
  .tables[]
  | .name as $t
  | .indexes[]?
  | select(.unique == false)
  | "\($t).\(.name) (\(.columns | join(\",\"))) [\(.type)]"'
```

### How verbose text marks redundant index entries

The `INDEXES` column of `sq inspect --verbose` text output applies
two display rules so the column reads cleanly without losing
information:

- **PK-backing indexes are dropped** entirely. The `PK` column
  already marks the participating columns; repeating the implicit
  index name adds nothing.
- **UNIQUE-constraint-backing indexes are shown muted**, with the
  index name wrapped in parentheses and rendered in a subdued style
  (italic + faint, on color terminals). The UC name also appears
  under `UNIQUE CONSTRAINTS`, so the parens signal "this is the
  implicit backing index" while keeping the name visible. The match
  is by column-set, not name, so SQLite's auto-generated
  `sqlite_autoindex_*` entries pair up with the right UC.

```text
NAME     TYPE   ROWS  COLS  NAME        TYPE               PK  AUTO  FK  INDEXES                               UNIQUE CONSTRAINTS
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

Only ClickHouse reports `layout` so far. A MergeTree table's sorting key (its `ORDER BY`) gives
`sort_order`, and its partition key gives `partitioning`, with the method `value`: ClickHouse
creates one partition per distinct value of the key.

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
$ sq inspect @sakila/pg12 --src.schema sakila.information_schema
SOURCE        DRIVER    NAME    FQ NAME                    SIZE    TABLES  VIEWS  LOCATION
@sakila/pg12  postgres  sakila  sakila.information_schema  16.6MB  7       61     postgres://sakila:xxxxx@192.168.50.132/sakila

NAME                                   TYPE   ROWS   COLS
sql_features                           table  716    feature_id, feature_name, sub_feature_id, sub_feature_name, is_supported, is_verified_by, comments
sql_implementation_info                table  12     implementation_info_id, implementation_info_name, integer_value, character_value, comments
sql_languages                          table  4      sql_language_source, sql_language_year, sql_language_conformance, sql_language_integrity, sql_language_implementation, sql_language_binding_style, sql_language_programming_language
sql_packages                           table  10     feature_id, feature_name, is_supported, is_verified_by, comments
sql_parts                              table  9      feature_id, feature_name, is_supported, is_verified_by, comments
sql_sizing                             table  23     sizing_id, sizing_name, supported_value, comments
sql_sizing_profiles                    table  0      sizing_id, sizing_name, profile_id, required_value, comments
_pg_foreign_data_wrappers              view   0      oid, fdwowner, fdwoptions, foreign_data_wrapper_catalog, foreign_da
```
