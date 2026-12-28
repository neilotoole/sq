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
card_list: false
---

[`sq inspect`](/docs/cmd/inspect) shows what's in a data source: its tables and views, their columns
and types, and their row counts, keys and indexes. Use it to find your way around a database,
document its schema, or give a script the details it needs. It works the same way for a database
and for a file such as a CSV.

```shell
$ sq inspect @sakila/pg.actor
NAME   TYPE   ROWS  COLS
actor  table  200   actor_id, first_name, last_name, last_update
```

- **What does a field mean?** See the reference for the output of a [source](/docs/inspect/source),
  a [table](/docs/inspect/table), [database properties](/docs/inspect/dbprops),
  [catalogs](/docs/inspect/catalogs) or [schemata](/docs/inspect/schemata).
- **Upgrading `sq`?** The [output changelog](/docs/inspect/changelog) says what changed in each
  release, and how to update your scripts.

Most of the examples on this page use
[Sakila](https://github.com/neilotoole/sq/blob/master/docs/SAKILA.md), a sample database,
on Postgres. To follow along:

```shell
# Start the Postgres container
$ docker run -d -p 5432:5432 sakiladb/postgres:18

# Add the source
$ sq add postgres://sakila:p_ssW0rd@localhost/sakila --handle @sakila/pg
@sakila/pg  postgres  sakila@localhost/sakila
```

## Inspect a source {#inspect-source}

Give `sq inspect` a source's handle to see details of the source, and a list of its tables and
views. Without a handle, it inspects [piped data](#inspect-piped-data), if there is any, or else the
[active source](/docs/source#active-source).

```shell
$ sq inspect @sakila/pg
SOURCE      DRIVER    NAME    FQ NAME        SIZE    TABLES  VIEWS  LOCATION
@sakila/pg  postgres  sakila  sakila.public  16.1MB  16      7      postgres://sakila:xxxxx@localhost/sakila

NAME                        TYPE   ROWS   COLS
actor                       table  200    actor_id, first_name, last_name, last_update
address                     table  603    address_id, address, address2, district, city_id, postal_code, phone, last_update
category                    table  16     category_id, name, last_update
city                        table  600    city_id, city, country_id, last_update
...
```

<span id="--verbose"></span>For more detail, add `--verbose` (`-v`). It lists each column's type,
and its keys and indexes:

```shell
$ sq inspect @sakila/pg --verbose
SOURCE      DRIVER    NAME    FQ NAME        SIZE    TABLES  VIEWS  LOCATION
@sakila/pg  postgres  sakila  sakila.public  16.1MB  16      7      postgres://sakila:xxxxx@localhost/sakila

NAME                        TYPE   ROWS   COLS  NAME                  TYPE                         PK  AUTO  FK                       INDEXES                                                                         UNIQUE
actor                       table  200    4     actor_id              integer                      pk
                                                first_name            character varying(45)
                                                last_name             character varying(45)                                           idx_actor_last_name
                                                last_update           timestamp without time zone
address                     table  603    8     address_id            integer                      pk
                                                address               character varying(50)
                                                address2              character varying(50)
                                                district              character varying(20)
                                                city_id               smallint                               city(city_id)            idx_fk_city_id
                                                postal_code           character varying(10)
                                                phone                 character varying(20)
                                                last_update           timestamp without time zone
...
```

A large schema can take a few seconds or longer to inspect. If you only need details of the source
itself, use [`--overview`](#source-overview). To include the database settings, use
[`--overview -v`](#source-overview) with YAML or JSON.

## Inspect a table {#inspect-table}

To inspect one table or view, add its name to the handle:

```shell
$ sq inspect @sakila/pg.actor
NAME   TYPE   ROWS  COLS
actor  table  200   actor_id, first_name, last_name, last_update
```

With `--verbose`:

![sq inspect table text verbose](sq_inspect_table_text_verbose.png)

The `--json` and `--yaml` formats have the most detail. The
[table output reference](/docs/inspect/table) describes each field.

```shell
$ sq inspect @sakila/pg.actor --json
{
  "name": "actor",
  "name_fq": "sakila.public.actor",
  "table_type": "table",
  "table_type_db": "BASE TABLE",
  "row_count": 200,
  "size": 73728,
  "columns": [
    {
      "name": "actor_id",
      "position": 1,
      "primary_key": true,
      "base_type": "integer",
      "column_type": "integer",
      "kind": "int",
      "nullable": false,
      "default_value": "nextval('public.actor_actor_id_seq'::regclass)"
    },
    ...
```

## Source overview

Use `--overview` (`-O`) to see details of the source without its tables. It's much faster on a large
schema. The YAML and JSON formats show more than the text format, such as the database's version:

```shell
$ sq inspect @sakila/pg --overview --yaml
handle: "@sakila/pg"
location: postgres://sakila:xxxxx@localhost/sakila
name: sakila
name_fq: sakila.public
schema: public
catalog: sakila
driver: postgres
db_driver: postgres
db_product: PostgreSQL 18.7 on aarch64-unknown-linux-musl, compiled by gcc (Alpine 15.2.0) 15.2.0, 64-bit
db_version: "18.7"
db_semver: v18.7.0
user: sakila
size: 16864959
```

To see the database version and settings together, use **`--overview -v`** with YAML or JSON.
SQLite and rqlite can include a list of tables and views in `db_properties.table_list`.

| What you want                     | Command                                      |
| --------------------------------- | -------------------------------------------- |
| Source details, including version | `sq inspect @sakila/pg --overview --yaml`    |
| Source details and settings       | `sq inspect @sakila/pg --overview -v --yaml` |
| Settings alone                    | `sq inspect @sakila/pg --dbprops --yaml`     |

Here's an excerpt from `sq inspect @sakila/pg --overview -v --yaml`. The database version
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

`--overview` works only for a source, not for a table.

## Output formats

<span id="--text-default"></span><span id="text"></span>The default format is text. Choose another
one to suit what you want to do:

| Format                | Flag                                                         | Good for                                                        |
| --------------------- | ------------------------------------------------------------ | --------------------------------------------------------------- |
| Text                  | `--text` (`-t`), the default                                 | A quick look in the terminal                                    |
| [YAML](#yaml)         | `--yaml` (`-y`)                                              | Reading all the details                                         |
| [JSON](#json)         | `--json` (`-j`)                                              | Scripts, and tools such as [`jq`](https://jqlang.github.io/jq/) |
| [Markdown](#markdown) | `--markdown`                                                 | A schema document for a repo or pull request                    |
| [HTML](#html)         | `--html`                                                     | A schema document to open in a browser                          |
| [Diagram](#diagrams)  | `--format` (`-f`) with `svg-erd`, `png-erd` or `mermaid-erd` | A picture of the tables and their foreign keys                  |

<span id="--yaml"></span>

### YAML {#yaml}

YAML shows much more than text does, and is easy enough to read:

```shell
$ sq inspect @sakila/pg --yaml
handle: "@sakila/pg"
location: postgres://sakila:xxxxx@localhost/sakila
name: sakila
...
table_count: 16
view_count: 7
tables:
- name: actor
  name_fq: sakila.public.actor
  table_type: table
  table_type_db: BASE TABLE
  row_count: 200
  size: 73728
  columns:
  - name: actor_id
    position: 1
    primary_key: true
    base_type: integer
    column_type: integer
    kind: int
    nullable: false
    default_value: nextval('public.actor_actor_id_seq'::regclass)
  ...
```

To include the [database properties](#database-properties) in YAML or JSON, add `--verbose`.

<span id="--json"></span>

### JSON {#json}

JSON has the same content as YAML, but is easier to use in a script. For example, use
[`jq`](https://jqlang.github.io/jq/) to list the names of the tables and views:

```shell
$ sq inspect @sakila/pg --json | jq -r '.tables[] | .name'
actor
actor_info
address
category
city
...
```

Before you write a script, see the [JSON Schema guide](/docs/jsonschema). It shows how to find out
which fields the output can have. There are more examples in the [cookbook](/docs/cookbook).

<span id="--markdown"></span>

### Markdown {#markdown}

`--markdown` produces a document that describes the schema. You can add it to a project's docs or to
a pull request. It has:

- An overview of the source.
- The columns, keys, constraints and indexes of each table.
- A [diagram](#diagrams) of the tables and their foreign keys. GitHub, GitLab and most Markdown
  viewers show it as a picture.

```shell
# Document the whole source
$ sq inspect @sakila/pg --markdown -o sakila.md

# Document just the actor table
$ sq inspect @sakila/pg.actor --markdown -o actor.md
```

It looks much like the [HTML](#html) version below. With `--overview`, the document leaves out the
tables and the diagram.

<span id="--html"></span>

### HTML {#html}

`--html` produces the same document as [Markdown](#markdown), as a web page.

```shell
$ sq inspect @sakila/pg --html -o sakila.html

# Open it in a browser (macOS)
$ open sakila.html
```

[![The top of an HTML schema document, with a table of properties and part of a diagram](sq_inspect_html.png)](/examples/sakila.html)

Open the [**full example**](/examples/sakila.html) to see the rest, and to zoom and pan the diagram.

The page loads [Mermaid](https://mermaid.js.org), which draws the diagram, from the internet. To
make a larger file that works offline, set `format.html.embed-assets`:

```shell
# For one command
$ sq inspect @sakila/pg --html --format.html.embed-assets -o sakila.html

# For all HTML output
$ sq config set format.html.embed-assets true
```

### Diagrams {#diagrams}

<span id="mermaid-erd"></span><span id="svg-erd"></span><span id="png-erd"></span>`sq` can also draw
the diagram on its own, as an SVG or PNG image, or as Mermaid text:

```shell
$ sq inspect @sakila/pg -f svg-erd -o sakila.svg
```

![sq inspect schema ERD image](/images/sq_inspect_erd.png)

See the [Diagrams](/docs/inspect/diagrams) page.

## Database properties

Use `--dbprops` for the database settings alone. To see the database version and settings together,
use [`--overview -v`](#source-overview) with `--yaml` or `--json`.

```shell
$ sq inspect @sakila/pg --dbprops
KEY                                          VALUE
DateStyle                                    ISO, MDY
IntervalStyle                                postgres
TimeZone                                     UTC
allow_alter_system                           true
...
```

For SQLite's list-valued pragmas and examples from other engines, see the
[database properties reference](/docs/inspect/dbprops). `--dbprops` works only for a
source, not for a table.

## Catalogs

Use `--catalogs` to list the [catalogs](/docs/concepts#schema--catalog) in a source. Many databases
call these "databases". `active` marks the one that the source uses:

```shell
$ sq inspect @sakila/pg --catalogs --yaml
- catalog: postgres
- catalog: sakila
  active: true
```

See the [catalogs reference](/docs/inspect/catalogs) for the fields.

## Schemata

Use `--schemata` to list the [schemas](/docs/concepts#schema--catalog) in the source's catalog:

```shell
$ sq inspect @sakila/pg --schemata --yaml
- schema: information_schema
  catalog: sakila
  owner: sakila
- schema: pg_catalog
  catalog: sakila
  owner: sakila
- schema: public
  catalog: sakila
  owner: sakila
  active: true
```

On some databases, such as Postgres and SQL Server, you can also list the schemas in another catalog.
Use [`--src.schema`](/docs/source#source-override) with the catalog's name and a dot:

```shell
$ sq inspect @sakila/pg --schemata --src.schema postgres.
```

See the [schemata reference](/docs/inspect/schemata) for the fields.

## Inspect another schema {#override-active-schema}

`sq inspect` shows the tables in the source's active [schema](/docs/concepts#schema--catalog). To
see the ones in another schema, use [`--src.schema`](/docs/source#source-override). For example,
this inspects Postgres's `information_schema`:

```shell
$ sq inspect @sakila/pg --src.schema sakila.information_schema
SOURCE      DRIVER    NAME    FQ NAME                    SIZE    TABLES  VIEWS  LOCATION
@sakila/pg  postgres  sakila  sakila.information_schema  16.1MB  4       65     postgres://sakila:xxxxx@localhost/sakila

NAME                                   TYPE   ROWS   COLS
sql_features                           table  755    feature_id, feature_name, sub_feature_id, sub_feature_name, is_supported, is_verified_by, comments
sql_implementation_info                table  12     implementation_info_id, implementation_info_name, integer_value, character_value, comments
sql_parts                              table  11     feature_id, feature_name, is_supported, is_verified_by, comments
sql_sizing                             table  23     sizing_id, sizing_name, supported_value, comments
...
```

Files such as CSV and Excel don't have schemas, so `--src.schema` doesn't work with them.

## Inspect piped data

You can pipe data to `sq inspect`, to see what's in it without adding a source:

```shell
$ cat actor.csv | sq inspect
SOURCE  DRIVER  NAME    FQ NAME  SIZE   TABLES  VIEWS  LOCATION
@stdin  csv     @stdin  @stdin   7.5KB  1       0      @stdin

NAME  TYPE   ROWS  COLS
data  table  200   actor_id, first_name, last_name, last_update
```

The piped data is a source called `@stdin`. For CSV and JSON, its table is called `data`. To inspect
just the table, use `@stdin.data` or `.data`:

```shell
$ cat actor.csv | sq inspect .data
NAME  TYPE   ROWS  COLS
data  table  200   actor_id, first_name, last_name, last_update
```

Excel and database files keep their own table names. For example, an Excel file has a table for each
sheet.

If `sq` can't detect the format of the data, or gets it wrong, specify the driver with the
`--ingest.driver` flag, such as `--ingest.driver csv`. See [Detect](/docs/detect#driver-type).

If you want to inspect the same data more than once, [add it as a source](/docs/source#add) instead.
`sq` can [cache](/docs/source#ingest) the data from a file, but not from a pipe.

## Foreign keys {#foreign-key-relationships}

A foreign key links a table to another table. In Sakila, for example, each city belongs to a
country, and each address belongs to a city. You can see both in a
[diagram](/docs/inspect/diagrams) of the `city` table:

```shell
$ sq inspect @sakila/pg.city -f svg-erd -o city.svg
```

{{< figure src="/images/sq_inspect_erd_city.svg" width="902" height="195" alt="The city table, with one line to country, labeled city_country_id_fkey, and one to address, labeled address_city_id_fkey" >}}

In the YAML and JSON output, they're in the table's `fk` field. The comments here aren't part of the
output:

```shell
$ sq inspect @sakila/pg.city --yaml
```

<!-- dprint-ignore -->
```yaml
# ...
fk:
  # Foreign keys that the city table declares
  outgoing:
  - name: city_country_id_fkey # city.country_id -> country.country_id
    table: city
    columns:
    - country_id
    ref_table: country
    ref_columns:
    - country_id
    on_delete: RESTRICT # You can't delete a country that has cities
    on_update: CASCADE
  # Foreign keys that point to the city table
  incoming:
  - name: address_city_id_fkey # address.city_id -> city.city_id
    table: address
    columns:
    - city_id
    ref_table: city
    ref_columns:
    - city_id
    on_delete: RESTRICT # You can't delete a city that has addresses
    on_update: CASCADE
# ...
```

`ref` is short for "referenced": `ref_table` and `ref_columns` are what the foreign key points to.

<span id="filtering-composites"></span>A foreign key can use more than one column. It's still a single
entry, with the columns in matching order. For example, if each shipment is for one line of an order:

<!-- dprint-ignore -->
```yaml
fk:
  outgoing:
  - table: shipment
    columns:
    - order_id # -> order_item.order_id
    - line_no # -> order_item.line_no
    ref_table: order_item
    ref_columns:
    - order_id
    - line_no
    # ...
```

In text output, add `--verbose` to see the outgoing foreign keys, in the `FK` column.

There's no `fk` field if the table has no foreign keys, or if the database doesn't have them, as with
ClickHouse. See the [table reference](/docs/inspect/table#foreign-keys) for each field, and the
[cookbook](/docs/cookbook#list-foreign-keys) to list all the foreign keys at once.

## Unique constraints and indexes

A table's unique constraints and indexes are in two more fields. Sakila on Postgres doesn't have any
unique constraints, so this example uses the `rental` table in a
[MySQL](/docs/drivers/mysql) source, `@sakila/my`:

```shell
$ sq inspect @sakila/my.rental --yaml
```

<!-- dprint-ignore -->
```yaml
# ...
unique_constraints:
- name: rental_date # No two rentals can have the same values in all three columns
  table: rental
  columns:
  - rental_date
  - inventory_id
  - customer_id
# ...
indexes:
- name: idx_fk_customer_id # An ordinary index
  table: rental
  columns:
  - customer_id
  unique: false
  type: BTREE
# ...
- name: PRIMARY # Made by the database for the primary key
  table: rental
  columns:
  - rental_id
  unique: true
  primary: true
  type: BTREE
- name: rental_date # Made by the database for the unique constraint
  table: rental
  columns:
  - rental_date
  - inventory_id
  - customer_id
  unique: true
  type: BTREE
# ...
```

The primary key isn't in `unique_constraints`: see `primary_key` in each column. On Oracle and DuckDB,
`indexes` [leaves out](/docs/inspect/table#indexes) some of the indexes that the database made.

`sq` doesn't report these fields for every database. For ClickHouse, for example, it reports neither.
To list the indexes in a source that aren't unique, see the
[cookbook](/docs/cookbook#list-non-unique-indexes).

### Indexes in verbose text {#how-verbose-text-marks-redundant-index-entries}

The `INDEXES` column of `--verbose` text is a little different from `indexes` in JSON and YAML, to
avoid showing the same thing twice:

- An index for the primary key isn't shown, because the `PK` column already marks those columns.
- An index for a unique constraint is in parentheses, because the constraint is in the `UNIQUE`
  column.

```text
NAME     TYPE   ROWS  COLS  NAME        TYPE               PK  AUTO  FK  INDEXES                               UNIQUE
demo_uc  table  0     5     id          integer            pk
                            email       character varying                (demo_uc_email_key), idx_solo_unique  demo_uc_email_key
                            first_name  character varying                (uniq_full_name)                      uniq_full_name
                            last_name   character varying                (uniq_full_name)                      uniq_full_name
                            nickname    character varying                idx_demo_nickname
```

Here, `idx_solo_unique` isn't in parentheses, because it's a unique index that somebody created
separately. It has no constraint of its own.

## Layout

Some databases let you choose how a table's rows are arranged: the order they're kept in, and how
they're split into partitions. In the YAML and JSON output, this is in the table's `layout` field.
Only ClickHouse and Cassandra report it so far.

For example, suppose that `@sakila/ch`, a [ClickHouse](/docs/drivers/clickhouse) source, has a table
that records visits to a website. It isn't in the sample database, so create it first if you want to
follow along:

```sql
CREATE TABLE visits (ts DateTime, user_id UInt64, event String)
ENGINE = MergeTree PARTITION BY toYYYYMM(ts) ORDER BY (user_id, toDate(ts));
```

```shell
$ sq inspect @sakila/ch.visits --yaml
```

<!-- dprint-ignore -->
```yaml
# ...
layout:
  sort_order: # By user, and then by day
  - column: user_id
    direction: asc
  - expr: toDate(ts)
    direction: asc
  partitioning: # One partition for each month
    method: value
    keys:
    - expr: toYYYYMM(ts)
```

The [table reference](/docs/inspect/table#layout) describes each field. To list the partitioned
tables in a source, see the [cookbook](/docs/cookbook#list-partitioned-tables).
