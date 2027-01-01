---
title: Inspect output changelog
linkTitle: Output changelog
description: Changes to sq inspect output by release, and how to update your scripts.
weight: 1227
preview_revision: rev6
toc: true
tocEndLevel: 2
url: /docs/inspect/changelog
---

If you have a script or tool that reads [`sq inspect`](/docs/cmd/inspect) output, this page says what
changed in each release, and what to do about it. If you only read the output yourself, you can skip
it. For other changes to `sq`, see the
[CHANGELOG](https://github.com/neilotoole/sq/blob/master/CHANGELOG.md).

Read each release after the one you're upgrading from. ☢️ marks a change that can break a script. We
expect fewer of these as the output settles.

Field names are those of the JSON output. Changes are grouped by the output they affect:

| Group           | Affects                                                                                                                                                                                  |
| --------------- | ---------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| All commands    | More than one of the outputs below                                                                                                                                                       |
| Source output   | `sq inspect @sales`, and the same [fields](/docs/inspect/source) with `--overview`                                                                                                       |
| Table output    | `sq inspect @sales.orders`, and the same [fields](/docs/inspect/table) of each table in `sq inspect @sales`                                                                              |
| DB props output | `sq inspect @sales --dbprops` ([examples](/docs/inspect/dbprops)), and `db_properties` with `--verbose`. SQLite changes also apply to [document sources](/docs/concepts#document-source) |
| Catalogs output | `sq inspect @sales --catalogs` ([fields](/docs/inspect/catalogs))                                                                                                                        |
| Schemata output | `sq inspect @sales --schemata` ([fields](/docs/inspect/schemata))                                                                                                                        |
| Text output     | `sq inspect --verbose`, if you don't choose another format, such as `--json`                                                                                                             |
| Diagrams        | `sq inspect --format svg-erd` and the other [diagram formats](/docs/inspect/diagrams)                                                                                                    |

<div class="inspect-changelog">

<details open>
<summary>

## Unreleased {#unreleased}

An unknown row count is now `null` instead of `-1`, on every database.

</summary>

### Table output

- ☢️ **[`row_count`](/docs/inspect/table#table-row_count) is now `null` if it's unknown.** Before, it
  was `-1`. If your script looks for `-1`, look for `null` instead. If it skips negative counts with
  `select(. >= 0)` in `jq`, it still works. If it reads the count as an integer, allow for `null`.
- ☢️ **DuckDB: `row_count` is now `null` for a view that reads a table that was dropped.** Before, it
  was `0`.
- ☢️ **MySQL: `row_count` is now `null` for a table that's dropped while `sq inspect` is running.**
  Before, it was `0`.

</details>

<details open>
<summary>

## v0.62.0 {#v0-62-0}

Postgres, SQLite and rqlite now list some tables and views that `sq` can't read or count. Some
database properties and the SVG diagrams also changed.

</summary>

Upgrading from `v0.61.0`. The structure of the JSON is the same.
JSON Schemas: [previous (rev5)](https://sq.io/jsonschema/rev5/schemacatalog.json), [current (rev6)](https://sq.io/jsonschema/rev6/schemacatalog.json).

### Table output

- ☢️ **Postgres: tables and views that can't be counted because another table is missing are now
  listed.** Their [`row_count`](/docs/inspect/table#table-row_count) is `-1` (unknown), and the
  source's `table_count` or `view_count` includes them. Before, `sq inspect @sales` left them out. Skip
  negative row counts. ([#2583])
- ☢️ **SQLite, rqlite: views and virtual tables that can't be read are now listed.** They have an
  [`error`](/docs/inspect/table#table-error), and their `row_count` is `-1`. Before,
  `sq inspect @sales` failed or left them out. Skip negative row counts, and check for `error` if you
  need every table to be readable. ([#2490], [#2604])
- **SQLite, rqlite: a view with the same name as a trigger now has the right `table_type` and
  columns.** Before, `sq inspect @sales` described it as a trigger. ([#2490], [#2604])
- **rqlite: `ref_table` of a foreign key to a view is now the view's own name**, even if the key spells
  it in another letter case. In `sq inspect @sales`, the view now has the key in `fk.incoming` too.
  ([#2604])

### DB props output

- ☢️ **SQLite, rqlite: `module_list` no longer includes built-in pragma and JSON modules**, such as
  `pragma_cache_size`. To list the pragmas, without the `pragma_` prefix, use
  `sq sql --src @sales 'SELECT name FROM pragma_pragma_list'`. ([#2595])
- ☢️ **SQLite, rqlite: `table_list` is now sorted by `schema`, then `name`.** If your script gets an
  entry by its position, use its `schema` and `name` instead. ([#2599])
- ☢️ **CSV, Excel and other document sources: `synchronous` is now always `1`.** Before, it was `0`
  unless the file was already in the cache. ([#2599])
- **SQLite, rqlite: `ncol` in `table_list` is now right for a valid view or virtual table if another
  one is broken.** Before, it could be `0`. It's usually still `0` for the broken one. ([#2603])

### Diagrams

- ☢️ **SVG diagrams have a new structure.** If your script gets table or column names from the SVG, use
  `--json` instead. ([#2582])

</details>

<details>
<summary>

## v0.61.0 {#v0-61-0}

ClickHouse row counts can now be unknown, and Postgres foreign tables and MariaDB system-versioned
tables now count as tables.

</summary>

Upgrading from `v0.60.1`. The structure of the JSON is the same.
JSON Schemas: [current (rev5, unchanged)](https://sq.io/jsonschema/rev5/schemacatalog.json).

### Source output

- ☢️ **Postgres, MariaDB: [`table_count`](/docs/inspect/source#source-table_count) now includes
  Postgres foreign tables and MariaDB system-versioned tables.** ([#2537])
- ☢️ **[`location`](/docs/inspect/source#source-location) now shows a placeholder for a password**, as in
  `postgres://alice:${env:PW}@db.acme.com/sales`. Before, it was `xxxxx`. If your script looks for
  `xxxxx`, allow for a placeholder too. ([#2510])
- **Postgres: a materialized view that you don't have permission to read is now left out of
  `tables`**, as other tables are. Before, `sq inspect` failed. ([#2537])

### Table output

- ☢️ **ClickHouse: [`row_count`](/docs/inspect/table#table-row_count) is now `-1` (unknown) if
  ClickHouse doesn't report a count**, as for most views and `Distributed` tables. Before, it was `0`.
  Skip negative row counts. ([#2533])
- ☢️ **Postgres, MariaDB: [`table_type`](/docs/inspect/table#table-table_type) is now `table` for a
  foreign table or system-versioned table.** Before, it wasn't present. To tell them apart from other
  tables, use [`table_type_db`](/docs/inspect/table#table-table_type_db). ([#2537])
- **Postgres: `row_count` is now `-1` for a table or view that Postgres can't read yet**, such as a
  materialized view created `WITH NO DATA`. Before, `sq inspect` failed. ([#2537])
- **Postgres, MariaDB: `sq inspect @sales.orders` now includes the constraints and triggers of a
  foreign table or system-versioned table**, and on MariaDB its indexes and foreign keys. Before, only
  `sq inspect @sales` did. ([#2537])
- **MariaDB: [`unique_constraints`](/docs/inspect/table#table-unique_constraints) no longer includes
  the hidden `row_end` column** of a system-versioned table. ([#2537])

</details>

<details>
<summary>

## v0.60.0 {#v0-60-0}

Many database properties changed, and rqlite's version fields now describe the server. More of
`location` is masked, and more CSV, TSV and Excel files have their header row detected.

</summary>

Upgrading from `v0.59.0`. The structure of the JSON [changed](#v0-60-0-json-schema).
JSON Schemas: [previous (rev4)](https://sq.io/jsonschema/rev4/schemacatalog.json), [current (rev5)](https://sq.io/jsonschema/rev5/schemacatalog.json).

### All commands

- ☢️ **Oracle, ClickHouse: it's now an error if the source's `schema` field names a schema that doesn't
  exist.** Before, the output had no tables. Correct the field, or remove it. ([#2351])

### Source output

- ☢️ **rqlite: `db_version`, `db_semver` and `db_product` now describe the server.** For the SQLite
  version, use `version` and `semver` in
  [`db_dialect`](/docs/inspect/source#source-db_dialect). If the server's version is unavailable,
  `db_version` is empty and `db_semver` is missing. ([#2357])
- ☢️ **All SQL databases: [`location`](/docs/inspect/source#source-location) now shows a connection
  parameter's value only if `sq` knows that it's safe**, as for Postgres's `sslmode`. Other values are
  `xxxxx`. To get the text, add `--reveal`. ([#2426], [#2493], [#2506])
- ☢️ **Files over HTTP: `location` now masks every URL parameter's value, and the text after a `#`.**
  To get the text, add `--reveal`. ([#2506])
- ☢️ **Postgres, SQL Server, MySQL, ClickHouse, Oracle: more locations are now masked in full, and they
  keep their scheme**, as in `mysql://xxxxx`. Before, a location masked in full was `xxxxx`. ([#2426],
  [#2493])
- **With `--expand`, `location` now masks a secret parameter even if its expanded value looks like a
  placeholder**, such as `${a:b}`. To show it, add `--reveal`. ([#2409], [#2493], [#2506])
- **DuckDB, rqlite: verbose JSON and YAML now include
  [`db_properties`](/docs/inspect/source#source-db_properties).** For the version and settings
  together, use `--overview -v`. ([#2357])

### Table output

- ☢️ **SQL Server: [`row_count`](/docs/inspect/table#table-row_count) of a view is now `-1` (unknown)
  if SQL Server can't count its rows.** Before, it could be `0`, or `sq inspect` failed. Skip negative
  row counts. ([#2288], [#2319])
- ☢️ **SQL Server: [`indexes[].columns`](/docs/inspect/table#indexes) now lists only the index's own key
  columns for a partitioned table.** Before, it could start with the partitioning column. Columnstore
  indexes on these tables are no longer listed. ([#2288])
- ☢️ **CSV, TSV, Excel: if every column is text, the first row is now the header**, unless it
  [looks like data](/docs/source/detect#header-row). The column names change from `A`, `B` to those in
  the file, and the row count drops by one. If your file has no header, set `--ingest.header=false`.
  ([#2458])
- **SQL Server: `clause` of a [check constraint](/docs/inspect/table#check-constraints) can now be
  empty, and `definition` of a [trigger](/docs/inspect/table#triggers) can be missing**, if SQL Server
  hides them from the login. Before, `sq inspect` failed. ([#2288])
- **SQLite: a virtual table that `sq` can't read is now listed**, with an
  [`error`](/docs/inspect/table#table-error), a [`definition`](/docs/inspect/table#table-definition)
  and a `row_count` of `-1`. Before, `sq inspect` failed for the whole source. If you need every table
  to be readable, check for `error`. ([#2474])

### DB props output

- ☢️ **ClickHouse: the output now lists session settings that aren't obsolete.** The `version` key is
  gone, and `database` appears only on servers with that setting. Read `db_version` and `catalog` from
  `--overview` instead. ([#2357])
- ☢️ **Oracle: the output now lists initialization parameters if the login can read `V$PARAMETER`.**
  Otherwise, it keeps the old fields. Either way, read `catalog`, `schema` and `db_version` from
  `--overview` in place of `db_name`, `current_schema` and `version`. ([#2357])
- ☢️ **Oracle, ClickHouse: `current_schema` and `database`, when present, now reflect the schema you
  set** with `--src.schema` or the source's `schema` field. Before, they gave the connection's default
  schema. ([#2351], [#2357])
- ☢️ **rqlite: the output now lists SQLite pragmas.** Replace `sqlite_version` with
  `db_dialect.version` from `--overview`. ([#2357])
- ☢️ **SQLite: `compile_options` and `module_list` now contain all values.** Read each one as an array,
  not a single string. ([#2357])
- ☢️ **SQLite: `pragma_list` is gone.** To list the pragmas returned, use the keys of the properties
  object. ([#2357])
- ☢️ **SQLite: `--dbprops` now fails if a table or view hides a pragma function that it calls.** Before,
  it could print rows from that table or view. To skip properties, use `--overview` without `-v`.
  ([#2357])
- ☢️ **DuckDB: numbers and booleans are no longer strings.** Update type checks, and remove string
  conversions for those settings. ([#2357])
- ☢️ **DuckDB: [recognized credentials](/docs/inspect/dbprops) are now `xxxxx`.** Read them from your
  original configuration. ([#2357])
- **ClickHouse: URLs that contain recognized credentials are now masked** with `xxxxx`. ([#2357])

### Catalogs output

- ☢️ **ClickHouse: the schema you set is now the one marked as `active`.** You can set it with
  `--src.schema` or the source's `schema` field. ([#2351])
- **SQLite, rqlite, document sources: the output now lists one catalog, `default`.** Before, the
  command returned an error. ([#1938])

### JSON Schema comparison {#v0-60-0-json-schema}

These are all the structural changes, for tools that validate the output or generate code from the
[JSON Schemas](/docs/jsonschema).

{{< readfile file="v0.60.0.diff.md" required="true" >}}

</details>

<details>
<summary>

## v0.59.0 {#v0-59-0}

Foreign keys are more accurate on Postgres, SQLite and rqlite. SQL Server, Oracle and ClickHouse now
describe the schema you set.

</summary>

Upgrading from `v0.58.2`. The structure of the JSON is the same.
JSON Schemas: [previous (rev3)](https://sq.io/jsonschema/rev3/schemacatalog.json), [current (rev4)](https://sq.io/jsonschema/rev4/schemacatalog.json).

### All commands

- ☢️ **SQL Server, Oracle, ClickHouse: `sq inspect` now describes the schema you set** with
  `--src.schema` or the source's `schema` field. Before, it could describe the default schema, or a
  table with the same name in another schema. To describe the default schema, remove the setting.
  ([#2058], [#2278])

### Source output

- ☢️ **Oracle: [`size`](/docs/inspect/source#source-size) is now omitted if you set a schema that
  doesn't belong to the connected user.** This applies to the source and to each table. ([#2058])

### Table output

[`fk.outgoing`](/docs/inspect/table#foreign-keys) has the foreign keys that a table declares.
`fk.incoming` has those in other tables that refer to it.

- ☢️ **Postgres: `fk` is now correct if two tables have a constraint with the same name.** Before, it
  could list the wrong table or repeat a column. Remove any workaround, and identify a key by its table
  and name, not by name alone. ([#2237])
- ☢️ **Postgres: `fk.incoming` now lists only keys declared in the current schema when you inspect one
  table**, as it already did for a whole source. For a reference from another schema, inspect the table
  that declares it, and check `fk.outgoing[].ref_schema`. ([#2237])
- ☢️ **SQLite, rqlite: `fk.outgoing[].ref_table` is now the parent table's own name**, even if the key
  spells it in a different case. The parent table now lists that key in `fk.incoming` too. ([#1432])
- ☢️ **rqlite: `fk`, [`indexes`](/docs/inspect/table#indexes) and
  [`unique_constraints`](/docs/inspect/table#unique-constraints) are now complete.** Before, `sq`
  reported only outgoing foreign keys, and only if you inspected the table by name. ([#2182])
- **SQLite, rqlite: `fk.outgoing[].ref_columns` is now the parent table's primary key if the foreign key
  doesn't name any columns.** If the parent table doesn't exist, it contains an empty string. Before,
  `sq inspect` failed. ([#2255])
- **rqlite: the table name you give can now be in any case**, as in `sq inspect @rq.ACTOR`. Before, this
  failed. ([#1432])

### DB props output

- ☢️ **CSV, Excel and other document sources: `query_only` is gone.** It was always `0`. ([#2236])
- ☢️ **CSV, Excel and other document sources: `journal_mode` is now always `delete`.** Before, it could
  also be `memory`. ([#2236])

### Schemata output

- **SQL Server, Oracle, ClickHouse: the schema you set is now marked as `active`.** ([#2058], [#2278])

</details>

<details>
<summary>

## v0.58.1 {#v0-58-1}

Column types and default values are described differently on every database. On MySQL and MariaDB,
boolean columns also changed in query results.

</summary>

Upgrading from `v0.57.0`. The structure of the JSON [changed](#v0-58-1-json-schema).
JSON Schemas: [previous (rev1)](https://sq.io/jsonschema/rev1/schemacatalog.json), [current (rev3)](https://sq.io/jsonschema/rev3/schemacatalog.json).

### All commands

- ☢️ **`sq inspect .data` now reads piped data if there is any.** Before, it always inspected the active
  source. To inspect that source, use its handle, as in `sq inspect @sales.data`. ([#1949])
- ☢️ **DuckDB, ClickHouse: `--src.schema` now applies even if the default schema has a table with the
  same name.** ([#1946] for DuckDB)

### Table output: columns

These are changes to the items in [`columns`](/docs/inspect/table#column). For example, this is the
first column of a SQLite table, declared as `amount DECIMAL(10,2) DEFAULT (1 + 6)`:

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

#### All databases

- ☢️ **`base_type` no longer includes a length, precision or time zone**, so `DECIMAL(10,2)` is now
  `DECIMAL`. Read those from [`type_params`](/docs/inspect/table#column-type_params), or use
  `column_type` for the full type. ([#1526])
- ☢️ **`type_params.time_zone` is a new field with a column's declared
  [time zone](/docs/inspect/table#time-zone).** Use it if you looked for a time zone in `base_type`.
  ([#1936])
- ☢️ **`default_value` is now SQL text**, so a string includes its quotes, as in `'G'`. An explicit
  `NULL` default can now appear as the string `"NULL"`.
- ☢️ **`kind` can now be `uuid`.** Before, a UUID column was `unknown` on SQLite and `text` on DuckDB.
  ([#1488])
- **`type_schema` is a new field** with the schema of a user-defined type on Postgres, or of an alias
  type on SQL Server. ([#1526])

#### Postgres

All of these can break a script ([#1857]):

| ☢️ Field         | Column        | Before              | Now                       |
| --------------- | ------------- | ------------------- | ------------------------- |
| `base_type`     | Built-in type | `int4`              | `integer`                 |
|                 |               | `varchar`           | `character varying`       |
|                 |               | `bool`              | `boolean`                 |
|                 |               | `bpchar`            | `character`               |
| `base_type`     | Domain        | `int4`              | `year`                    |
| `column_type`   | With a length | `character varying` | `character varying(255)`  |
| `column_type`   | Enum          | `USER-DEFINED`      | `public.mpaa_rating`      |
| `column_type`   | Array         | `ARRAY`             | `text[]`                  |
| `default_value` | Enum          | `'G'::mpaa_rating`  | `'G'::public.mpaa_rating` |

- **Lengths:** to match a type with any length or precision, use `base_type`.
- **Domains:** the built-in type is now in `underlying_type`. To match domains and other columns alike,
  use `(.underlying_type // .).base_type` in jq.
- **Default values:** the schema is now included for sequences too.

#### MySQL and MariaDB

- ☢️ **`kind` of a signed `TINYINT(1)` or `BOOLEAN` column is now `bool`, not `int`.** Your **query
  results** change too: they now contain `true` and `false`, not numbers. To keep numbers, set
  [`driver.mysql.tinyint1-as`](/docs/drivers/mysql#boolean-and-tinyint1) to `int`. ([#1888])
- ☢️ **`default_value` of a string now has quotes on MySQL**, so `G` is now `'G'`. ([#1888])

#### SQL Server

- ☢️ **`column_type` now matches the declared type**, so `decimal(4)` is now `decimal(4,2)` and
  `int(10)` is now `int`. ([#1364])
- ☢️ **`column_type` of an alias type is now the alias**, such as `dbo.event_code`. The built-in type is
  now in `underlying_type`. ([#1666])

#### Oracle

- ☢️ **`column_type` of a number now includes a scale of zero**, so `NUMBER(5)` is now `NUMBER(5,0)`.
  ([#1907])
- **`default_value` is now included.** ([#1907])

#### ClickHouse

- ☢️ **`generated_expr` now holds the expression of a `MATERIALIZED` or `ALIAS` column.** Before, it was
  in `default_value`. ([#1906])
- ☢️ **`nullable` is now `true` for `LowCardinality(Nullable(…))` columns.** ([#1906])

#### SQLite, rqlite and document sources

- ☢️ **`position` now starts at 1**, as on other databases. Before, it started at 0. ([#1642])
- ☢️ **`default_value` now keeps the parentheses around an expression**, so `1 + 6` is now `(1 + 6)`.
  ([#1884])
- ☢️ **`nullable` is now `false` for an `INTEGER PRIMARY KEY` column.** ([#1002])
- ☢️ **`kind` of a column in a file is now `text` if a number would lose
  [precision](/docs/source/detect#number-precision).** Before, it was `decimal`. ([#2137])

### Table output: other fields

- ☢️ **Databricks: [`row_count`](/docs/inspect/table#table-row_count) can now be `-1` (unknown)**, as for
  a view. Skip negative row counts. ([#1747])
- **ClickHouse: [`layout`](/docs/inspect/table#table-layout) is a new field** with a table's
  partitioning and sort order. ([#1645])

### Catalogs output

- **Oracle: the output now has the database name.** Before, the command returned an error. ([#1745])

### Schemata output

- **Oracle: `catalog` is now the database name.** Before, it was empty. ([#1745])

### Text output

- ☢️ **The output now shows full column types, and the `UNIQUE CONSTRAINTS` heading is now `UNIQUE`.** In
  a script, use [JSON output](/docs/cmd/inspect#json-output) instead. ([#1892], [#1984])

### JSON Schema comparison {#v0-58-1-json-schema}

These are all the structural changes, for tools that validate the output or generate code from the
[JSON Schemas](/docs/jsonschema).

{{< readfile file="v0.58.1.diff.md" required="true" >}}

</details>

</div>

[#1002]: https://github.com/neilotoole/sq/pull/1002
[#1364]: https://github.com/neilotoole/sq/pull/1364
[#1432]: https://github.com/neilotoole/sq/pull/1432
[#1488]: https://github.com/neilotoole/sq/pull/1488
[#1526]: https://github.com/neilotoole/sq/pull/1526
[#1642]: https://github.com/neilotoole/sq/pull/1642
[#1645]: https://github.com/neilotoole/sq/pull/1645
[#1666]: https://github.com/neilotoole/sq/pull/1666
[#1745]: https://github.com/neilotoole/sq/pull/1745
[#1747]: https://github.com/neilotoole/sq/pull/1747
[#1857]: https://github.com/neilotoole/sq/pull/1857
[#1884]: https://github.com/neilotoole/sq/pull/1884
[#1888]: https://github.com/neilotoole/sq/pull/1888
[#1892]: https://github.com/neilotoole/sq/pull/1892
[#1906]: https://github.com/neilotoole/sq/pull/1906
[#1907]: https://github.com/neilotoole/sq/pull/1907
[#1936]: https://github.com/neilotoole/sq/pull/1936
[#1938]: https://github.com/neilotoole/sq/pull/1938
[#1946]: https://github.com/neilotoole/sq/pull/1946
[#1949]: https://github.com/neilotoole/sq/pull/1949
[#1984]: https://github.com/neilotoole/sq/pull/1984
[#2058]: https://github.com/neilotoole/sq/pull/2058
[#2137]: https://github.com/neilotoole/sq/pull/2137
[#2182]: https://github.com/neilotoole/sq/pull/2182
[#2236]: https://github.com/neilotoole/sq/pull/2236
[#2237]: https://github.com/neilotoole/sq/pull/2237
[#2255]: https://github.com/neilotoole/sq/pull/2255
[#2278]: https://github.com/neilotoole/sq/pull/2278
[#2288]: https://github.com/neilotoole/sq/pull/2288
[#2319]: https://github.com/neilotoole/sq/pull/2319
[#2351]: https://github.com/neilotoole/sq/pull/2351
[#2357]: https://github.com/neilotoole/sq/pull/2357
[#2409]: https://github.com/neilotoole/sq/pull/2409
[#2426]: https://github.com/neilotoole/sq/pull/2426
[#2458]: https://github.com/neilotoole/sq/issues/2458
[#2474]: https://github.com/neilotoole/sq/pull/2474
[#2490]: https://github.com/neilotoole/sq/pull/2490
[#2493]: https://github.com/neilotoole/sq/pull/2493
[#2506]: https://github.com/neilotoole/sq/pull/2506
[#2510]: https://github.com/neilotoole/sq/pull/2510
[#2533]: https://github.com/neilotoole/sq/pull/2533
[#2537]: https://github.com/neilotoole/sq/pull/2537
[#2582]: https://github.com/neilotoole/sq/pull/2582
[#2583]: https://github.com/neilotoole/sq/pull/2583
[#2595]: https://github.com/neilotoole/sq/pull/2595
[#2599]: https://github.com/neilotoole/sq/pull/2599
[#2603]: https://github.com/neilotoole/sq/pull/2603
[#2604]: https://github.com/neilotoole/sq/pull/2604
