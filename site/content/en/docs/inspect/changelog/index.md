---
title: Inspect changelog
description: Changes to sq inspect output by release, and how to update your scripts.
weight: 1227
preview_revision: rev6
toc: true
tocEndLevel: 2
url: /docs/inspect/changelog
---

{{< alert icon="👉" >}}
We're improving `sq inspect` rapidly, so its output has changed in many recent releases. Eventually
we'll get to the end of [#1728](https://github.com/neilotoole/sq/issues/1728).
{{< /alert >}}

If a script or tool of yours reads [`sq inspect`](/docs/cmd/inspect) output, check here before you
upgrade. ☢️ marks a change that can break a script. For general `sq` changes, see the
[CHANGELOG](https://github.com/neilotoole/sq/blob/master/CHANGELOG.md).

<div class="inspect-changelog">

<details>
<summary>

## Unreleased {#unreleased}

Column names and `row_count` can change for CSV, TSV and Excel files, because their header row is now
detected in another way.

</summary>

### [Tables](/docs/inspect/table) {#unreleased-tables}

- ☢️ **CSV, TSV and Excel: `sq` now [detects the header row](/docs/source/detect#header-row) in another
  way, which is right more often.** For some files, the column names change between those in the file
  and `A`, `B`, and the row count changes by one. To choose yourself, set `--ingest.header` or
  `--ingest.header=false`. ([#2566])

</details>

<details open>
<summary>

## v0.62.0 {#v0-62-0}

If a `row_count` is unknown, it's now `null`, not `-1`, on every database. On Postgres, SQLite and
rqlite, broken views and tables, such as a view that depends on a dropped table, are now listed. Some
`--dbprops` values changed for SQLite, rqlite and files such as CSV, and SVG diagrams have a new
structure.

</summary>

### [Tables](/docs/inspect/table) {#v0-62-0-tables}

- ☢️ **An unknown [`row_count`](/docs/inspect/table#table-row_count) is now `null`, not `-1`**, on
  every database. If your script looks for `-1`, look for `null` instead. If it leaves out negative
  counts with `select(. >= 0)` in `jq`, it still works. ([#2629])
- ☢️ **DuckDB: `row_count` is now `null`, not `0`, for a view that depends on a dropped table.** This
  affects `sq inspect @sales`. Inspecting the view itself still fails. ([#2629])
- ☢️ **MySQL, MariaDB: `row_count` is now `null`, not `0`, for a table that's dropped while
  `sq inspect @sales` runs.** ([#2629])
- ☢️ **Postgres: tables and views that can't be counted because another table is missing are now
  listed.** Their `row_count` is `null`, and the source's `table_count` or `view_count` includes them.
  Before, `sq inspect @sales` left them out. ([#2583])
- ☢️ **SQLite, rqlite: views and virtual tables that can't be read are now listed.** Before,
  `sq inspect @sales` failed or left them out. To find them, check for
  [`error`](/docs/inspect/table#table-error). Their `row_count` is `null`. ([#2490], [#2604])
- **MySQL, MariaDB: two tables whose names differ only in case are now described correctly.** Before,
  `sq inspect @sales` could give `0` as the `row_count` of one of them. On MariaDB and older versions
  of MySQL, it also listed each table several times, with the columns and unique keys of both.
  ([#2629])
- **MySQL, MariaDB: `row_count` is now correct for a table with a backslash in its name.** Before, it
  could be `0`. ([#2629])
- **SQLite, rqlite: a view with the same name as a trigger is now described correctly.** Before,
  `sq inspect @sales` could describe it as a trigger, or list each column twice. ([#2490], [#2604])
- **rqlite: a foreign key to a view now has the view's own name in `ref_table`.** For a view named
  `Totals`, a key that says `TOTALS` used to give `TOTALS`, and now gives `Totals`. In
  `sq inspect @sales`, the view now has the key in `fk.incoming` too. ([#2604])

### [Database properties](/docs/inspect/dbprops) {#v0-62-0-database-properties}

These changes affect `sq inspect --dbprops` and `sq inspect --verbose`. The SQLite changes also
affect [document sources](/docs/concepts#document-source), such as CSV.

- ☢️ **SQLite, rqlite: `module_list` no longer includes built-in pragma and JSON modules**, such as
  `pragma_cache_size`. To list the pragmas, run
  `sq sql --src @sales 'SELECT name FROM pragma_pragma_list'`. It gives `cache_size`, not
  `pragma_cache_size`. ([#2595])
- ☢️ **SQLite, rqlite: `table_list` is now sorted by `schema`, then `name`.** If your script gets an
  entry by its position, use its `schema` and `name` instead. ([#2599])
- ☢️ **CSV, Excel and other document sources: `synchronous` is now always `1`.** Before, it was `0`
  unless the file was already in the cache. ([#2599])
- **SQLite, rqlite: a broken view no longer affects the `ncol` of others in `table_list`.** Before, one
  broken view could make `ncol` `0` for other views and virtual tables. Now it's usually `0` only for
  the broken one. ([#2603])

### [Diagrams](/docs/inspect/diagrams) {#v0-62-0-diagrams}

- ☢️ **SVG diagrams have a new structure.** If your script gets table or column names from the SVG, use
  `--json` instead. ([#2582])

### JSON Schema {#v0-62-0-json-schema}

The [JSON Schemas](/docs/jsonschema) have a new revision,
[`rev6`](https://sq.io/jsonschema/rev6/schemacatalog.json). If you use the schemas to check `sq inspect`
output, or to generate code, update them. These are the changes since
[`rev5`](https://sq.io/jsonschema/rev5/schemacatalog.json):

{{< readfile file="v0.62.0.diff.md" required="true" >}}

</details>

<details>
<summary>

## v0.61.0 {#v0-61-0}

On ClickHouse, `row_count` is now `-1`, not `0`, if the count is unknown. `table_count` now includes
Postgres foreign tables and MariaDB system-versioned tables. If a password is stored as a placeholder,
such as `${env:PW}`, `location` now shows the placeholder, not `xxxxx`.

</summary>

### [Source](/docs/inspect/source) {#v0-61-0-source}

- ☢️ **Postgres, MariaDB: [`table_count`](/docs/inspect/source#source-table_count) now includes
  Postgres foreign tables and MariaDB system-versioned tables.** ([#2537])
- ☢️ **If a password is stored as a [placeholder](/docs/secrets),
  [`location`](/docs/inspect/source#source-location) now shows the placeholder.** If your
  script looks for `xxxxx`, allow for placeholders too. ([#2510])

  | Stored password | Before  | Now         |
  | --------------- | ------- | ----------- |
  | `${env:PW}`     | `xxxxx` | `${env:PW}` |
  | `p_ssW0rd`      | `xxxxx` | `xxxxx`     |

- **Postgres: a materialized view that you don't have permission to read is now left out of
  `tables`**, as other tables are. Before, `sq inspect` failed. ([#2537])

### [Tables](/docs/inspect/table) {#v0-61-0-tables}

- ☢️ **ClickHouse: [`row_count`](/docs/inspect/table#table-row_count) is now `-1` (unknown) if
  ClickHouse doesn't report a count**, such as for most views and `Distributed` tables. Before, it was
  `0`. If you add up row counts, leave out the negative ones. ([#2533])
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

### JSON Schema {#v0-61-0-json-schema}

The [JSON Schemas](/docs/jsonschema) haven't changed. This release still uses
[`rev5`](https://sq.io/jsonschema/rev5/schemacatalog.json).

</details>

<details>
<summary>

## v0.60.0 {#v0-60-0}

`--dbprops` lists different properties on ClickHouse, Oracle and rqlite, and some values have new types
on SQLite and DuckDB. rqlite's `db_version` is now the server's version, not SQLite's. `location` now
masks any parameter that could be a secret. Column names can change for CSV, TSV and Excel files where
every column is text.

</summary>

### General {#v0-60-0-general}

- ☢️ **Oracle, ClickHouse: it's now an error if the source's `schema` field names a schema that doesn't
  exist.** Before, the output had no tables. Correct the field, or remove it. ([#2351])

### [Source](/docs/inspect/source) {#v0-60-0-source}

- ☢️ **rqlite: `db_version`, `db_semver` and `db_product` now describe the server, not SQLite.** For
  example, `db_version` was `3.55.0`, and is now `v10.11.2`. For the SQLite version, use
  [`db_dialect.version`](/docs/inspect/source#source-db_dialect). If the server's version is
  unavailable, `db_version` is empty and `db_semver` is missing. ([#2357])
- ☢️ **All databases, and files over HTTP:
  [`location`](/docs/inspect/source#source-location) now masks more.** `sq` shows a parameter's value
  only if it knows that it's safe, such as `sslmode`. To see what's masked, add `--reveal`. ([#2409],
  [#2426], [#2493], [#2506])

  | Part of the location                                     | Before                        | Now                       |
  | -------------------------------------------------------- | ----------------------------- | ------------------------- |
  | A database parameter                                     | `options=-c%20work_mem%3D8MB` | `options=xxxxx`           |
  | The end of a file's URL                                  | `/a.csv?page=2#top`           | `/a.csv?page=xxxxx#xxxxx` |
  | All of it, if `sq` can't tell which part is the password | `xxxxx`                       | `mysql://xxxxx`           |

- **DuckDB, rqlite: verbose JSON and YAML now include
  [`db_properties`](/docs/inspect/source#source-db_properties).** For the version and settings
  together, use `--overview -v`. ([#2357])

### [Tables](/docs/inspect/table) {#v0-60-0-tables}

- ☢️ **SQL Server: [`row_count`](/docs/inspect/table#table-row_count) of a view is now `-1` (unknown)
  if SQL Server can't count its rows.** Before, it could be `0`, or `sq inspect` failed.
  If you add up row counts, leave out the negative ones. ([#2288], [#2319])
- ☢️ **SQL Server: [`indexes[].columns`](/docs/inspect/table#indexes) now lists only the index's own key
  columns for a partitioned table.** Before, it could start with the partitioning column. Columnstore
  indexes on these tables are no longer listed. ([#2288])
- ☢️ **CSV, TSV, Excel: if every column is text, the first row is now the header**, unless it
  [looks like data](/docs/source/detect#header-row). The column names change from `A`, `B` to those in
  the file, and the row count drops by one. If your file has no header, set `--ingest.header=false`.
  ([#2458])
- **SQL Server: `clause` of a [check constraint](/docs/inspect/table#check-constraints) can now be
  empty, and `definition` of a [trigger](/docs/inspect/table#triggers) can be missing**, if SQL Server
  doesn't let your login see them. Before, `sq inspect` failed. ([#2288])
- **SQLite: a virtual table that `sq` can't read is now listed.** Before, `sq inspect` failed for the
  whole source. To find these tables, check for [`error`](/docs/inspect/table#table-error). Their
  `row_count` is `-1`. ([#2474])

### [Database properties](/docs/inspect/dbprops) {#v0-60-0-database-properties}

These changes affect `sq inspect --dbprops` and `sq inspect --verbose`. The SQLite changes also
affect [document sources](/docs/concepts#document-source), such as CSV.

- ☢️ **ClickHouse, Oracle, rqlite: `--dbprops` now lists the database's settings, not its version and
  name.** Get those from `--overview` instead. On Oracle, the old keys are still there if your login
  can't read `V$PARAMETER`. ([#2357])

  | Database   | Old property     | Overview field       |
  | ---------- | ---------------- | -------------------- |
  | ClickHouse | `version`        | `db_version`         |
  | ClickHouse | `database`       | `catalog`            |
  | Oracle     | `version`        | `db_version`         |
  | Oracle     | `db_name`        | `catalog`            |
  | Oracle     | `current_schema` | `schema`             |
  | rqlite     | `sqlite_version` | `db_dialect.version` |

- ☢️ **Oracle, ClickHouse: if `current_schema` or `database` is still there, it's now the schema you
  set** with `--src.schema` or the source's `schema` field. Before, it was the connection's default
  schema. ([#2351], [#2357])
- ☢️ **SQLite: `compile_options` and `module_list` are now arrays.** Before, each was a string with only
  one of the values. ([#2357])
- ☢️ **SQLite: `pragma_list` is gone.** To list the pragmas returned, use the keys of the properties
  object. ([#2357])
- ☢️ **SQLite: `--dbprops` now fails if you have a table or view with a name like
  `pragma_page_size`.** Before, `page_size` was then a value from your table. To leave out the
  properties, use `--overview` without `-v`. ([#2357])
- ☢️ **DuckDB: numbers and booleans are no longer strings.** Update type checks, and remove string
  conversions for those settings. ([#2357])
- ☢️ **DuckDB: [credentials](/docs/inspect/dbprops#output-structure) that `sq` recognizes are now
  `xxxxx`.** ([#2357])
- **ClickHouse: a URL is now `xxxxx` if `sq` recognizes credentials in it.** ([#2357])

### [Catalogs](/docs/inspect/catalogs) {#v0-60-0-catalogs}

- ☢️ **ClickHouse: the schema you set is now the one marked as `active`.** You can set it with
  `--src.schema` or the source's `schema` field. ([#2351])
- **SQLite, rqlite, document sources: the output now lists one catalog, `default`.** Before, the
  command returned an error. ([#1938])

### JSON Schema {#v0-60-0-json-schema}

The [JSON Schemas](/docs/jsonschema) have a new revision,
[`rev5`](https://sq.io/jsonschema/rev5/schemacatalog.json). If you use them, update to it. These are
the changes since [`rev4`](https://sq.io/jsonschema/rev4/schemacatalog.json):

{{< readfile file="v0.60.0.diff.md" required="true" >}}

</details>

<details>
<summary>

## v0.59.0 {#v0-59-0}

If you choose a schema with `--src.schema` on SQL Server, Oracle or ClickHouse, `sq inspect` now shows
that schema. Before, it could show the default one. Some wrong or missing foreign keys are also fixed
on Postgres, SQLite and rqlite.

</summary>

### General {#v0-59-0-general}

- ☢️ **SQL Server, Oracle, ClickHouse: `sq inspect` now describes the schema you set** with
  `--src.schema` or the source's `schema` field. Before, it could describe the default schema, or a
  table with the same name in another schema. To describe the default schema, remove the setting.
  ([#2058], [#2278])

### [Source](/docs/inspect/source) {#v0-59-0-source}

- ☢️ **Oracle: [`size`](/docs/inspect/source#source-size) is now omitted if you set a schema that
  doesn't belong to the connected user.** This applies to the source and to each table. ([#2058])

### [Tables](/docs/inspect/table) {#v0-59-0-tables}

[`fk.outgoing`](/docs/inspect/table#foreign-keys) has the foreign keys that a table declares.
`fk.incoming` has those in other tables that refer to it.

- ☢️ **Postgres: `fk` is now correct if two tables have a constraint with the same name.** Before, it
  could list the wrong table or repeat a column. Identify a key by its table and name, not by
  name alone. ([#2237])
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

### [Database properties](/docs/inspect/dbprops) {#v0-59-0-database-properties}

These changes affect `sq inspect --dbprops` and `sq inspect --verbose`.

- ☢️ **CSV, Excel and other document sources: `query_only` is gone.** It was always `0`. ([#2236])
- ☢️ **CSV, Excel and other document sources: `journal_mode` is now always `delete`.** Before, it could
  also be `memory`. ([#2236])

### [Schemata](/docs/inspect/schemata) {#v0-59-0-schemata}

- **SQL Server, Oracle, ClickHouse: the schema you set is now marked as `active`.** ([#2058], [#2278])

### JSON Schema {#v0-59-0-json-schema}

The [JSON Schemas](/docs/jsonschema) have a new revision,
[`rev4`](https://sq.io/jsonschema/rev4/schemacatalog.json), but the fields and types in `sq inspect`
output haven't changed since [`rev3`](https://sq.io/jsonschema/rev3/schemacatalog.json).

</details>

<details>
<summary>

## v0.58.1 {#v0-58-1}

On every database, `base_type` is now just the type's name, such as `DECIMAL` for `DECIMAL(10,2)`, and
`default_value` is now SQL text. On MySQL and MariaDB, query results now have `true` and `false` for
boolean columns, not numbers.

</summary>

### General {#v0-58-1-general}

- ☢️ **`sq inspect .data` now reads piped data if there is any.** Before, it always inspected the active
  source. To inspect that source, use its handle, as in `sq inspect @sales.data`. ([#1949])
- ☢️ **DuckDB, ClickHouse: `--src.schema` now applies even if the default schema has a table with the
  same name.** ([#1946])

### [Columns](/docs/inspect/table#column) {#v0-58-1-columns}

These are changes to the items in `columns`. For example, this is the first column of a SQLite table, declared as `amount DECIMAL(10,2) DEFAULT (1 + 6)`:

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
  `DECIMAL`. For those, use [`type_params`](/docs/inspect/table#column-type_params), which has a new
  [`time_zone`](/docs/inspect/table#time-zone) field. For the full type, use `column_type`. ([#1526],
  [#1936])
- ☢️ **`default_value` is now SQL text**, so a string includes its quotes, as in `'G'`. An explicit
  `NULL` default can now appear as the string `"NULL"`.
- ☢️ **`kind` can now be `uuid`.** Before, a UUID column was `unknown` on SQLite and `text` on DuckDB.
  ([#1488])
- **`type_schema` is a new field** with the schema of a user-defined type on Postgres, or of an alias
  type on SQL Server. ([#1526])

#### Postgres

☢️ All of these can break a script. The examples are columns in the
[Sakila](https://github.com/sakiladb) database. ([#1857])

| Field           | Example                            | Before              | Now                       |
| --------------- | ---------------------------------- | ------------------- | ------------------------- |
| `base_type`     | `film_id`, an integer              | `int4`              | `integer`                 |
| `base_type`     | `title`, text with a length        | `varchar`           | `character varying`       |
| `base_type`     | `active`, a boolean                | `bool`              | `boolean`                 |
| `base_type`     | A `char` column                    | `bpchar`            | `character`               |
| `base_type`     | `release_year`, with a domain type | `int4`              | `year`                    |
| `column_type`   | `release_year`, with a domain type | `integer`           | `public.year`             |
| `column_type`   | `title`, text with a length        | `character varying` | `character varying(255)`  |
| `column_type`   | `rating`, an enum                  | `USER-DEFINED`      | `public.mpaa_rating`      |
| `column_type`   | `special_features`, an array       | `ARRAY`             | `text[]`                  |
| `default_value` | `rating`, an enum                  | `'G'::mpaa_rating`  | `'G'::public.mpaa_rating` |

- The default of a sequence column also includes the schema, so `nextval('film_film_id_seq'::regclass)`
  is now `nextval('public.film_film_id_seq'::regclass)`.
- To match a type with any length or precision, use `base_type`.
- For a domain, the built-in type is now in `underlying_type`. To match domains and other columns
  alike, use `(.underlying_type // .).base_type` in jq.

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

### [Tables](/docs/inspect/table) {#v0-58-1-tables}

- ☢️ **Databricks: [`row_count`](/docs/inspect/table#table-row_count) can now be `-1` (unknown)**, such
  as for a view. If you add up row counts, leave out the negative ones. ([#1747])
- **ClickHouse: [`layout`](/docs/inspect/table#table-layout) is a new field** with a table's
  partitioning and sort order. ([#1645])

### [Catalogs](/docs/inspect/catalogs) {#v0-58-1-catalogs}

- **Oracle: the output now has the database name.** Before, the command returned an error. ([#1745])

### [Schemata](/docs/inspect/schemata) {#v0-58-1-schemata}

- **Oracle: `catalog` is now the database name.** Before, it was empty. ([#1745])

### Text output {#v0-58-1-text-output}

- ☢️ **The output now shows full column types, and the `UNIQUE CONSTRAINTS` heading is now `UNIQUE`.** In
  a script, use [JSON output](/docs/cmd/inspect#json-output) instead. ([#1892], [#1984])

### JSON Schema {#v0-58-1-json-schema}

The [JSON Schemas](/docs/jsonschema) have a new revision,
[`rev3`](https://sq.io/jsonschema/rev3/schemacatalog.json). If you use them, update to it. These are
the changes since [`rev1`](https://sq.io/jsonschema/rev1/schemacatalog.json):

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
[#2566]: https://github.com/neilotoole/sq/pull/2566
[#2582]: https://github.com/neilotoole/sq/pull/2582
[#2583]: https://github.com/neilotoole/sq/pull/2583
[#2595]: https://github.com/neilotoole/sq/pull/2595
[#2599]: https://github.com/neilotoole/sq/pull/2599
[#2603]: https://github.com/neilotoole/sq/pull/2603
[#2604]: https://github.com/neilotoole/sq/pull/2604
[#2629]: https://github.com/neilotoole/sq/pull/2629
