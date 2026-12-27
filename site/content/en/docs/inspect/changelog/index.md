---
title: Inspect output changelog
linkTitle: Output changelog
description: Changes to sq inspect output by release, with examples and migration advice for scripts.
weight: 1226
preview_revision: rev4
toc: true
url: /docs/inspect/changelog
---

If you use [`sq inspect`](/docs/cmd/inspect) in a script, start with the version you're upgrading
to. Each entry shows how values changed and how to adjust your filters. The
[Inspect Guide](/docs/inspect) describes the current output.

<div class="inspect-changelog">

## Unreleased {#unreleased}

### Database properties and rqlite versions

ClickHouse `--dbprops` now lists the non-obsolete session settings. Read the server version from
`db_version` and the inspected database from `catalog` in the source overview. Some ClickHouse
versions still report `database` as a session setting. Oracle now reports the initialization
parameters it can read from `V$PARAMETER`. Use `schema` for the inspected schema, `catalog` for
the database and `db_version` for its version. An Oracle login without access to the view still
gets the earlier properties.

rqlite `--dbprops` now reports SQLite pragmas. If a script read `.sqlite_version` from that map,
read `.db_dialect.version` from the source overview. `db_version` now reports the rqlite server
version when available.

```shell
$ sq inspect @sakila_rq --overview --json | jq -c '{db_version, db_dialect}'
# v0.59.0
{"db_version":"3.54.1","db_dialect":null}
# Unreleased
{"db_version":"v10.9.0","db_dialect":{"name":"SQLite","version":"3.54.1","semver":"v3.54.1"}}
```

SQLite's `compile_options` and `module_list` are arrays. Iterate over them with `[]`. Use the keys
of the settings map in place of `pragma_list`. DuckDB reports numeric and boolean settings in their
declared types and [masks recognized credentials](/docs/inspect/dbprops), including the full
`http_proxy` URL. For example, `allocator_background_threads` now
returns `false` as a boolean. It previously returned the string `"false"`.

Verbose JSON and YAML use the same property map as `--dbprops`. This adds the map to DuckDB and
rqlite source and overview output.

### Restricted logins and partitioned indexes on SQL Server

`sq inspect` no longer fails if SQL Server hides the definition of a check constraint or trigger.
That happens if the login isn't allowed to view definitions, or if the trigger was created
`WITH ENCRYPTION`. `sq` still lists the constraint or trigger, but the check constraint's `clause` is
an empty string, and the trigger has no `definition`. If a script uses either field, handle those
cases.

It also no longer fails if the login can see a view but isn't allowed to read all of it. The view's
`row_count` is now `-1`, which means unknown. Indexed views aren't affected, because SQL Server
reports their row count even if the login can't read them. A view that refers to a table that no
longer exists also has a `row_count` of `-1`. Before, that was `0`. If a script adds up row counts,
leave out negative values.

The `row_count` is also `-1` if SQL Server can't count the view's rows for another reason, such as
a division by zero in the view, or a database that's offline. Before, one such view made
`sq inspect` fail for the whole source. In this example, `unit_price` divides by zero:

```shell
$ sq inspect @ms.unit_price --json | jq -c '[.name, .row_count]'
# v0.59.0
sq: ERROR 8134: mssql: Divide by zero error encountered. (8134)
# Unreleased
["unit_price",-1]
```

If a script relies on the error to find such views, check for a `row_count` of `-1` instead.

An index on a partitioned table now lists only its own key columns. If the index is partitioned the
same way as the table, SQL Server adds the partitioning column to it, and `sq` used to list that
column first. In this example, `orders` is partitioned by `region`, and has an index on `total`:

```shell
$ sq inspect @ms.orders --json | jq -c '.indexes[] | [.name, .columns]'
# v0.59.0
["ix_total",["region","total"]]
# Unreleased
["ix_total",["total"]]
```

`sq` doesn't list columnstore indexes yet. Before, it listed a nonclustered columnstore index on a
partitioned table if the index didn't include the partitioning column, but showed only that column.
That entry is now gone.

### Catalogs on SQLite, rqlite and document sources

`sq inspect --catalogs` now lists one catalog, `default`, for these sources. Before, it returned an
error, even though `--schemata` and `--overview` already showed the catalog as `default`:

```shell
$ sq inspect @sakila_sl3 --catalogs --json | jq -c '.'
# v0.59.0
sq: sqlite3: catalog mechanism not supported
# Unreleased
[{"catalog":"default","active":true}]
```

[Document sources](/docs/concepts#document-source), such as CSV or Excel, change too, because `sq`
loads them into SQLite. If a script uses the error to detect a source without catalogs, check
`db_driver` in the `--overview` output instead. It's `rqlite` for rqlite, and `sqlite3` for the
others. Don't check for a catalog named `default`: other databases can have a catalog with that name.

### Schema overrides on Oracle and ClickHouse

A schema that you set with `--src.schema`, or with the source's `schema` field, now applies to the
connection too, not only to the tables that `sq` lists. So the database properties name that schema,
and on ClickHouse, `--catalogs` marks it as `active`. In this example, `@ch` connects to the
`sakila` database, and the server also has an `alt` database:

```shell
$ sq inspect @ch --src.schema alt --dbprops --json | jq -r '.database'
# v0.59.0
sakila
# Unreleased
alt

$ sq inspect @ch --src.schema alt --catalogs --json | jq -r '.[] | select(.active).catalog'
# v0.59.0
sakila
# Unreleased
alt
```

On Oracle, the property is `current_schema`.

If the `schema` field names a schema that doesn't exist, `sq inspect` now returns an error on these
databases. Before, it described a schema without tables. Fix the source's `schema` field, or remove
it.

## v0.59.0 {#v0-59-0}

Upgrading from `v0.58.2`
· [Previous JSON Schemas (rev3)](https://sq.io/jsonschema/rev3/schemacatalog.json)
· [Current JSON Schemas (rev4)](https://sq.io/jsonschema/rev4/schemacatalog.json)

### JSON Schema comparison {#v0-59-0-schemas}

{{< readfile file="v0.59.0.diff.md" required="true" >}}

### Postgres foreign keys

Two tables can use the same constraint name. In this example, `orders.owner_id` references
`users.id` and `invoices.owner_id` references `orgs.id`. Both keys are named `fk_owner`.
Earlier versions could report the wrong parent, repeat a column or list an unrelated child.

```shell
$ sq inspect @postgres.users --json | jq -c '[.fk.incoming[].table]'
# v0.58.2
["invoices","orders"]
# v0.59.0
["orders"]

$ sq inspect @postgres.orders --json | jq -c '.fk.outgoing[0] | [.columns, .ref_table]'
# v0.58.2
[["owner_id","owner_id"],"orgs"]
# v0.59.0
[["owner_id"],"users"]
```

Within a schema, group keys by both `.table` and `.name`. Remove any workaround that sorts or
deduplicates the columns. Each entry in `.columns` pairs with the entry at the same position in
`.ref_columns`. A name shared with a primary or unique constraint no longer adds columns from
another table to that constraint.

When you inspect one table, `.fk.incoming` now lists only keys declared in the current schema,
as it does when you inspect the whole source. To find a reference from another schema, inspect
the declaring table there and check `.fk.outgoing[].ref_schema`.

### Schema overrides on SQL Server, Oracle and ClickHouse

`sq inspect` now describes the schema that queries use when you set one with `--src.schema`, or
with the source's `schema` field. Before, inspecting a whole source described the login's default
schema on SQL Server and Oracle, and the connection's database on ClickHouse. Inspecting one table
on SQL Server or Oracle could describe a table of the same name in another schema. In this
example, the SQL Server database has a `sales` schema with its own `actor` table:

```shell
$ sq inspect @ms --src.schema sales --json | jq -r '.name_fq'
# v0.58.2
sakila.dbo
# v0.59.0
sakila.sales

$ sq inspect @ms.actor --src.schema sales --json | jq -c '[.name_fq, .row_count]'
# v0.58.2
["sakila.dbo.actor",200]
# v0.59.0
["sakila.sales.actor",2]
```

If a script sets a schema on one of these databases, check that it expects that schema's tables.
To describe the default schema, remove the override. `--schemata` now marks the schema you set as
`active` too.

On Oracle, `size` is omitted if the schema doesn't belong to the connected user, because Oracle
only reports the storage of the user's own objects.

### Database properties of document sources

`sq` now opens the ingested data of a [document source](/docs/concepts#document-source), such as
CSV or Excel, read-only. This changes two of the SQLite settings that `--dbprops` and `--verbose`
show for these sources. In JSON or YAML output, read them from `.db_properties` for `--verbose`,
or from the top level for `--dbprops`.

- `query_only` is no longer listed. It was always `0`. Remove any check for it.
- `journal_mode` is now always `delete`. It was `memory` if `sq` had just ingested the source, and
  `delete` if it used the cache.

SQLite sources aren't affected.

### Foreign keys and indexes on rqlite and SQLite

rqlite now reports the same foreign keys, unique constraints and indexes as SQLite. Before, `sq`
reported only a table's outgoing foreign keys, and only when you inspected that table by name.

For example, this lists the foreign keys and indexes that `sq` reports for Sakila's `film_actor`
table when you inspect the whole source:

```sh
sq inspect @rq --json |
  jq -c '.tables[] | select(.name == "film_actor") |
         {fk: [.fk.outgoing[]?.ref_table], indexes: [.indexes[]?.name]}'
```

**Before** (`v0.58.2`)

```json
{ "fk": [], "indexes": [] }
```

**After** (`v0.59.0`)

```json
{
  "fk": ["film", "actor"],
  "indexes": ["idx_fk_film_actor_film", "idx_fk_film_actor_actor", "sqlite_autoindex_film_actor_1"]
}
```

If a script treats an rqlite table without `fk`, `indexes` or `unique_constraints` as having none,
check its results again. Entity-relationship diagrams of an rqlite source now show relationships
too.

On SQLite and rqlite, a foreign key can leave out the columns it refers to, as in
`REFERENCES parent`. `sq inspect` used to fail on these. Now `ref_columns` lists the parent table's
primary key. If the parent table doesn't exist, the entry in `ref_columns` is an empty string.

### Table names on SQLite and rqlite

SQLite and rqlite ignore case in table names. `sq inspect` now does the same in two more places.

- **Foreign keys.** `ref_table` is now the parent table's own name, even if the foreign key spells
  it differently. The parent table now lists that foreign key in `fk.incoming` too.
- **rqlite tables.** You can now inspect a table using any case, as in `sq inspect @rq.ACTOR`.
  The output shows the table's own name, `actor`. Before, this failed. Triggers declared with a
  different case are also listed now.

For example, suppose a SQLite table named `parent` has a child table declared with
`REFERENCES PARENT (id)`. This lists each table's foreign keys:

```sh
sq inspect @fk --json |
  jq -c '.tables[] | {name, outgoing: [.fk.outgoing[]?.ref_table], incoming: [.fk.incoming[]?.table]}'
```

**Before** (`v0.58.2`)

```json
{"name":"child","outgoing":["PARENT"],"incoming":[]}
{"name":"parent","outgoing":[],"incoming":[]}
```

**After** (`v0.59.0`)

```json
{"name":"child","outgoing":["parent"],"incoming":[]}
{"name":"parent","outgoing":[],"incoming":["child"]}
```

If a script matches `ref_table` against the spelling in the `CREATE TABLE` statement, match the
parent table's own name instead.

## v0.58.1 {#v0-58-1}

Upgrading from `v0.57.0`
· [Previous JSON Schemas (rev1)](https://sq.io/jsonschema/rev1/schemacatalog.json)
· [Current JSON Schemas (rev3)](https://sq.io/jsonschema/rev3/schemacatalog.json)

### Check these first

These changes are the most likely to affect your scripts.

- **MySQL and MariaDB booleans.** Signed `TINYINT(1)` columns, including `BOOLEAN`, now read as
  `true` or `false` instead of a number. This changes your **query results** too, even if you
  never use `sq inspect`. See [Booleans and UUIDs](#booleans-and-uuids).
- **Piped data.** If you pipe data into `sq inspect .data`, it now reads the pipe, not the active
  source. See [Files and piped input](#files-and-piped-input).
- **Type names.** `base_type` no longer includes a length or precision, so `DECIMAL(10,2)` becomes
  `DECIMAL`. Postgres types use their SQL names, such as `integer` for `int4`. See
  [Column types and positions](#column-types-and-positions).
- **Column positions.** `position` now starts at 1 on SQLite, rqlite and document sources too. See
  [Column types and positions](#column-types-and-positions).
- **SQL defaults.** `default_value` is SQL text, so on MySQL `G` becomes `'G'`. See
  [SQL defaults and generated columns](#sql-defaults-and-generated-columns).

The [JSON Schema comparison](#v0-58-1-schemas) lists changes to the JSON structure.
A string's value can change even when its JSON Schema stays the same.

The examples below show selected fields from the same tables in both versions. For
[table output](/docs/inspect/table), read `.columns[]`. For [source output](/docs/inspect/source),
read `.tables[].columns[]`. The same field changes apply to YAML.

### Column types and positions

Suppose the first column in a SQLite table is `amount DECIMAL(10,2) DEFAULT (1 + 6)`.
A script that looks for `DECIMAL(10,2)` in `base_type` now misses that column.

**Before** (`v0.57.0`)

```json
{
  "position": 0,
  "base_type": "DECIMAL(10,2)",
  "column_type": "DECIMAL(10,2)",
  "default_value": "1 + 6"
}
```

**After** (`v0.58.1`)

```json
{
  "position": 1,
  "base_type": "DECIMAL",
  "column_type": "DECIMAL(10,2)",
  "type_params": { "precision": 10, "scale": 2 },
  "default_value": "(1 + 6)"
}
```

Column `position` now starts at **1** on SQLite, rqlite and document sources, matching the
other drivers. JSON arrays still start at 0. To get the first column, use `.columns[0]`.
To find a column by its reported position, use `.columns[] | select(.position == 1)`.

Choose the field that answers your question.

- Match the native type name with [`base_type`](/docs/inspect/table#column-base_type).
- Display the full type, including modifiers, with [`column_type`](/docs/inspect/table#column-column_type).
- Read length, precision, scale and other parameters from
  [`type_params`](/docs/inspect/table#column-type_params). Only applicable fields appear.
  A scale of `0` is different from an omitted scale.

These values come from Sakila's `film` table and from an `amount DECIMAL(10,2)` column on
SQLite and DuckDB.

| Driver and field                      | Before              | After                    |
| ------------------------------------- | ------------------- | ------------------------ |
| Postgres `title.base_type`            | `varchar`           | `character varying`      |
| Postgres `title.column_type`          | `character varying` | `character varying(255)` |
| Postgres `film_id.base_type`          | `int4`              | `integer`                |
| SQLite and DuckDB `amount.base_type`  | `DECIMAL(10,2)`     | `DECIMAL`                |
| rqlite `title.base_type`              | `VARCHAR(255)`      | `VARCHAR`                |
| SQL Server `rental_rate.column_type`  | `decimal(4)`        | `decimal(4,2)`           |
| SQL Server `film_id.column_type`      | `int(10)`           | `int`                    |
| Oracle `FILM_ID.column_type`          | `NUMBER(5)`         | `NUMBER(5,0)`            |
| MySQL and MariaDB `title.type_params` | Omitted             | `{"length":128}`         |

On Postgres, check filters that use internal type names. For built-in scalar types,
`base_type` now uses SQL names such as `integer` for `int4` and `boolean` for `bool`.
For a `CHAR(2)` column, `bpchar` becomes `character` and `type_params.length` is `2`.

This [jq](https://jqlang.github.io/jq/) filter used to find the Postgres `title` column.
Now it only matches `character varying` without a length.

```sh
sq inspect @postgres.film --json |
  jq '.columns[] | select(.column_type == "character varying") | .name'
```

Match `base_type` to include all lengths. This prints `{"name":"title","length":255}`
for `title`.

```sh
sq inspect @postgres.film --json |
  jq -c '.columns[] | select(.base_type == "character varying") |
         {name, length: .type_params.length}'
```

### Domains and user-defined types

On Postgres, `film.release_year` uses the domain `public.year`. Previously, `base_type`
was `int4` and `column_type` was `integer`. Now the column describes the domain and
reports the underlying integer separately.

```json
{
  "base_type": "year",
  "type_schema": "public",
  "column_type": "public.year",
  "underlying_type": { "base_type": "integer", "column_type": "integer" }
}
```

Use `type_schema` and `base_type` to distinguish types with the same name in different
database schemas. For Postgres domains and SQL Server aliases, use
`(.underlying_type // .).base_type` to match the built-in type across both ordinary and
user-defined columns. Read its parameters from the same object.

For example, on SQL Server a column declared with the alias `dbo.event_code` for
`VARCHAR(11)` used to have `column_type: varchar(11)`. Now `column_type` is
`dbo.event_code` and `underlying_type.column_type` is `varchar(11)`.

A Postgres enum like `film.rating` now has `column_type` of `public.mpaa_rating` in
place of `USER-DEFINED`. For the array `film.special_features`, `column_type` changed from
`ARRAY` to `text[]`. Its `base_type` remains `_text`.

### Time zones

`v0.57.0` had no `type_params`. For example, Postgres reported `timestamp with time zone`
for a `timestamp(0) with time zone` column. Now the precision is visible in `column_type`
and beside `time_zone`, even when it's zero.

```json
{
  "column_type": "timestamp(0) with time zone",
  "type_params": {
    "datetime_precision": 0,
    "time_zone": { "clause": "with_time_zone" }
  }
}
```

The optional [`time_zone`](/docs/inspect/table#time-zone) object describes the native
declaration. When present, it has exactly one key.

| Declaration                                  | `type_params.time_zone` in `v0.58.1` |
| -------------------------------------------- | ------------------------------------ |
| Postgres, DuckDB or Oracle `WITH TIME ZONE`  | `{"clause":"with_time_zone"}`        |
| Oracle `WITH LOCAL TIME ZONE`                | `{"clause":"with_local_time_zone"}`  |
| ClickHouse `DateTime64(0, 'America/Denver')` | `{"name":"America/Denver"}`          |

If your filter infers the time zone from `base_type`, switch to `type_params.time_zone`.

- On Postgres, `timestamptz` becomes `timestamp` and `timetz` becomes `time`.
- On DuckDB and Oracle, `TIMESTAMP WITH TIME ZONE` becomes `TIMESTAMP`. Oracle also uses
  `TIMESTAMP` for `TIMESTAMP WITH LOCAL TIME ZONE`. Check `clause` to distinguish the two.
- On ClickHouse, `base_type` changed from `DateTime64(0, 'America/Denver')` to `DateTime64`
  and from `DateTime('UTC')` to `DateTime`. Read `America/Denver` or `UTC` from
  `type_params.time_zone.name`. For the first column, `type_params.datetime_precision` is `0`.

Postgres keeps `without time zone` in `column_type` and omits `time_zone`. SQL Server
`datetimeoffset`, MySQL `timestamp` and ClickHouse `DateTime` or `DateTime64` without a
zone argument also omit it. A missing `time_zone` tells you nothing about the session's zone.

To include Postgres domains, look for the declaration on the underlying type first.

```sh
sq inspect @postgres.events --json |
  jq '.columns[] | (.underlying_type // .).type_params.time_zone as $zone |
      select($zone) | {name, zone: $zone}'
```

### SQL defaults and generated columns

Treat [`default_value`](/docs/inspect/table#column-default_value) as SQL text.
For example, the quotes around `'G'` are part of the string. Comparing the field directly
with the stored value `G` will miss that default.

| Driver and example           | Before             | After                     |
| ---------------------------- | ------------------ | ------------------------- |
| MySQL `film.rating`          | `G`                | `'G'`                     |
| MariaDB 12 `film.rating`     | `'G'`              | `'G'`                     |
| Postgres `film.rating`       | `'G'::mpaa_rating` | `'G'::public.mpaa_rating` |
| Oracle `FILM.RATING`         | Omitted            | `'G'`                     |
| Oracle `FILM.RELEASE_YEAR`   | Omitted            | `NULL`                    |
| SQLite and rqlite expression | `1 + 6`            | `(1 + 6)`                 |

Postgres also qualifies sequence names. For `film.film_id`, the default changed from
`nextval('film_film_id_seq'::regclass)` to `nextval('public.film_film_id_seq'::regclass)`.
Allow for the schema name if you match sequence defaults.

An explicit SQL `NULL` can appear as the string `"NULL"`. Use `has("default_value")`
in jq to check whether the field is present.

On ClickHouse, read `generated_expr` for `MATERIALIZED` and `ALIAS` columns. For example,
`day Date MATERIALIZED toDate(raw)` used to have `"default_value":"toDate(raw)"`. Now
`generated` is `true`, `generated_expr` is `"toDate(raw)"` and `default_value` is absent.

### Booleans and UUIDs

MySQL and MariaDB now report signed `TINYINT(1)`, including `BOOLEAN`, as `kind: bool`
instead of `kind: int`. This affects both `sq inspect` and **query results**. For example,
`staff.active` in Sakila now reads as a boolean. Zero becomes `false`, every other non-null
integer becomes `true` and `NULL` stays `NULL`. Unsigned and `ZEROFILL` columns stay integers.

If the difference between `1` and `2` matters, keep integers for that source with
[`driver.mysql.tinyint1-as`](/docs/drivers/mysql#boolean-and-tinyint1).

```sh
sq config set --src @mysql driver.mysql.tinyint1-as int
```

Allow `uuid` in any list of recognized `kind` values. A `UUID` column that used to report
`unknown` on SQLite or `text` on DuckDB now reports `uuid`. [UUID detection](/docs/detect#uuid-detection)
also applies to document sources.

### Files and piped input

With the default SQLite scratch database, a CSV column containing `0.1234567890123456789`
and `1.5` used to report `kind: decimal` and `base_type: NUMERIC`. It now reports
`kind: text` and `base_type: TEXT` to [preserve precision](/docs/detect#number-precision).
If you select columns by numeric `kind`, check for expected columns that now contain text.
Use a decimal parser if you need exact arithmetic.

When you pipe data into `sq inspect .data` or `sq inspect @active.data`, the pipe now takes
precedence over the configured active source. For example, with `@sales` active, this command
used to inspect `@sales.data`. It now inspects the columns in `actor.csv`.

```sh
cat actor.csv | sq inspect .data --json
```

Starting in `v0.58.1`, use `@stdin.data` to name the piped table explicitly and
`--ingest.driver` to override format detection. To keep inspecting the configured source,
name it explicitly, as in `sq inspect @sales.data`. This leaves the pipe unread.

### Tables, catalogs and text output

- Treat `row_count: -1` as **unknown**. A new Databricks source can report this for a view.
  Exclude unknown counts before summing rows. An empty table has a count of `0`.
- ClickHouse tables can now include [`layout`](/docs/inspect/table#table-layout). For
  `PARTITION BY day ORDER BY raw`, read `day` at `.layout.partitioning.keys[0].column`
  and `raw` at `.layout.sort_order[0].column`. Check for `layout` before reading it.
- ClickHouse now reports `type_params.low_cardinality: true` for `LowCardinality` columns.
  For `LowCardinality(Nullable(String))`, `nullable` also changed from `false` to `true`.
- SQLite and rqlite now report rowid aliases such as `id INTEGER PRIMARY KEY` as
  `nullable: false`.
- On SQLite, if a user table named `SQLiteInfo` references `orders`, inspecting `orders`
  directly now lists that reference in `fk.incoming`. Inspecting the whole source already
  showed it in `v0.57.0`.
- DuckDB and ClickHouse now honor `--src.schema` when the default schema contains a table
  of the same name. For example, on DuckDB, `sq inspect @duck.payment --src.schema reporting`
  now returns `reporting.payment` in `name_fq` where it used to return `main.payment`.
- Oracle `--catalogs` previously returned an error. It now returns the database name.
  On Sakila, `--schemata` now reports `"catalog": "SAKILA"` in place of `"catalog": ""`.
- In verbose text output for sources and tables, `sq inspect -v` now shows full column types.
  Postgres `film.rental_rate` changed from `numeric` to `numeric(4,2)`. The heading
  `UNIQUE CONSTRAINTS` became `UNIQUE`. If your script splits text columns, switch to
  [JSON output](/docs/cmd/inspect#json-output) so spacing and headings don't affect it.

### JSON Schema comparison {#v0-58-1-schemas}

The **Before** and **After** links open the JSON Schema for that output in each revision.

{{< readfile file="v0.58.1.diff.md" required="true" >}}

</div>
