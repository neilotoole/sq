---
title: Inspect output changelog
linkTitle: Output changelog
description: Changes to sq inspect output by release, and how to update your scripts.
weight: 1227
preview_revision: rev5
toc: true
url: /docs/inspect/changelog
---

We're reworking the output of [`sq inspect`](/docs/cmd/inspect) to make it more accurate, more
complete, and consistent from one database to the next. For example, a column's type now has the same
set of fields on every database. Some of these changes can break a script, so this page lists them in
more detail than the main [CHANGELOG](https://github.com/neilotoole/sq/blob/master/CHANGELOG.md),
with what to do about each one. We expect fewer of them as the output settles.

If you have a script or tool that reads `sq inspect` output, read the entry for each release after
the one you're upgrading from. If you only read the output yourself, you can skip this page.

Changes are grouped by the command they affect, and field names are those of the JSON output. ☢️ marks
a change that can break a script.

<div class="inspect-changelog">

## Unreleased {#unreleased}

On Postgres, SQLite and rqlite, check any script that adds up row counts. On SQLite and rqlite, a
source that has a view `sq` can't read no longer fails, so check any script that relies on that.
Also check scripts that read `module_list` or `table_list` there. On CSV, Excel and other document
sources, check scripts that read `synchronous`. On any database, check scripts that read the SVG
diagrams.

### All commands

This change affects `sq inspect @sales` and `sq inspect @sales.orders` with `--format svg-erd`
([Diagrams](/docs/inspect/diagrams)).

- ☢️ The SVG has a new structure. For example, it no longer has a `<g class="node">` element for each
  table. If your script gets table or column names from the SVG, use `--json` instead. ([#2582])

### Table output

These changes affect `sq inspect @sales.orders` and the `tables` array of `sq inspect @sales`
([field reference](/docs/inspect/table)).

- ☢️ CSV, TSV and Excel: `sq` now [detects the header row](/docs/source/detect#header-row) in another
  way, which is right more often. For some files, the column names change between those in the file and
  `A`, `B`, and the row count changes by one. To choose yourself, set `--ingest.header` or
  `--ingest.header=false`. ([#2566])
- ☢️ Postgres: a view or table is now listed if its rows can't be counted because Postgres can't find
  another table. Examples are a view that calls a function that reads a dropped table, and a foreign
  table whose table on another Postgres server is gone. Its
  [`row_count`](/docs/inspect/table#table-row_count) is `-1`, which means unknown, and the source's
  `table_count` or `view_count` includes it. Before, `sq inspect @sales` left it out, and inspecting it
  by itself failed. If you add up row counts, skip negative values. ([#2583])
- ☢️ SQLite: a view that `sq` can't read, such as one that reads a dropped table, is now listed with an
  [`error`](/docs/inspect/table#table-error) and a
  [`definition`](/docs/inspect/table#table-definition), and its `row_count` is `-1`. So is a virtual
  table that `sq` can open but not count. Before, `sq inspect @sales` failed, or left out the table or
  view. If you need every table to be readable, check for `error`. It can miss a failure, because
  `sq inspect` doesn't read every row. ([#2490])
- SQLite: a view that has the same name as a trigger now has the right `table_type` and columns.
  Before, `sq inspect @sales` described it as a trigger. ([#2490])
- ☢️ rqlite: a view or virtual table that can't be read is now listed with an `error`, in the same
  way as for SQLite. Before, `sq inspect @sales` failed, or left out the virtual table. If you need
  every table to be readable, check for `error`. If you add up row counts, skip negative values.
  ([#2604])
- rqlite: a view that has the same name as a trigger now has the right `table_type` and columns.
  Before, `sq inspect @sales` described it as a trigger. ([#2604])
- rqlite: if a foreign key gives a view's name in another letter case, its `ref_table` now has the
  view's own name. With `sq inspect @sales`, the view also has the key in its `fk.incoming`. Before,
  `ref_table` had the name as the foreign key spells it, and the view didn't have the key. If your
  script matches `ref_table`, check it against the view's name. ([#2604])

### DB props output

These changes affect `sq inspect @sales --dbprops` ([examples](/docs/inspect/dbprops)) and
`db_properties` in verbose source and overview output. They also apply to
[document sources](/docs/concepts#document-source) backed by SQLite.

- ☢️ SQLite and rqlite: `module_list` no longer includes the built-in modules for pragma and JSON
  functions, such as `pragma_cache_size` and `json_each`. Before, it listed the ones that `sq`
  had already used. If your script looks for a pragma there, get the full list with
  `sq sql --src @sales 'SELECT name FROM pragma_pragma_list'`. The names there don't have the
  `pragma_` prefix. ([#2595])
- ☢️ SQLite and rqlite: `table_list` is now sorted by `schema`, then `name`. Before, its order could
  depend on the order in which the tables were created. If your script gets an entry by its
  position, use its `schema` and `name` instead. ([#2599])
- ☢️ CSV, Excel and other document sources: `synchronous` is now always `1`. Before, it was `0`
  unless the file was already in the cache. ([#2599])
- SQLite and rqlite: `ncol` in `table_list` is now right for a valid view if another view is broken,
  such as one that reads a dropped table. Before, it could be `0`. It's usually still `0` for the
  broken view. The same goes for virtual tables. ([#2603])

## v0.61.0 {#v0-61-0}

This release mostly changes ClickHouse row counts, and how Postgres foreign tables and MariaDB
system-versioned tables are described. On ClickHouse, check any script that adds up row counts. On
Postgres and MariaDB, check any script that reads `table_type` or `table_count`. Values changed, but
the structure of the JSON is the same.

Upgrading from `v0.60.1`
· [Current JSON Schemas (rev5, unchanged)](https://sq.io/jsonschema/rev5/schemacatalog.json)

### Source output

These changes affect `sq inspect @sales`, and the first also affects `sq inspect @sales --overview`
([field reference](/docs/inspect/source)).

- [`location`](/docs/inspect/source#source-location) now shows a placeholder for a password, as in
  `postgres://alice:${env:PW}@db.acme.com/sales`. Before, it was `xxxxx`. If your script looks for
  `xxxxx`, allow for a placeholder too. ([#2510])
- ☢️ Postgres and MariaDB: [`table_count`](/docs/inspect/source#source-table_count) now includes
  Postgres foreign tables and MariaDB system-versioned tables. ([#2537])
- Postgres: a materialized view that you don't have permission to read is now left out of `tables`,
  as other tables are. Before, `sq inspect` failed. ([#2537])

### Table output

These changes affect `sq inspect @sales.orders` and the `tables` array of `sq inspect @sales`
([field reference](/docs/inspect/table)).

- ☢️ ClickHouse: [`row_count`](/docs/inspect/table#table-row_count) is now `-1`, which means unknown,
  if ClickHouse doesn't report a count, as for most views and `Distributed` tables. Before, it was
  `0`. If you add up row counts, skip negative values. ([#2533])
- Postgres: `row_count` is now `-1` for a table or view that Postgres can't read yet, such as a
  materialized view created or refreshed `WITH NO DATA`, or a view that reads one. Before, `sq inspect`
  failed. ([#2537])
- ☢️ Postgres and MariaDB: [`table_type`](/docs/inspect/table#table-table_type) is now `table` for a
  Postgres foreign table and a MariaDB system-versioned table. Before, it wasn't present. Use
  [`table_type_db`](/docs/inspect/table#table-table_type_db) to tell them apart from other tables.
  ([#2537])
- Postgres: `sq inspect @sales.orders` now includes the constraints and triggers of a foreign table.
  Before, only `sq inspect @sales` did. ([#2537])
- MariaDB: `sq inspect @sales.orders` now includes the indexes, foreign keys, constraints and triggers
  of a system-versioned table. Before, only `sq inspect @sales` did. ([#2537])
- MariaDB: [`unique_constraints`](/docs/inspect/table#table-unique_constraints) no longer includes the
  hidden `row_end` column of a system-versioned table. ([#2537])

## v0.60.0 {#v0-60-0}

Check the keys and value types your scripts read from `--dbprops` on ClickHouse, Oracle, rqlite,
SQLite and DuckDB. On rqlite, the server and SQLite versions now have separate fields. On SQL
Server, check any script that adds up the row counts of views or reads the indexes of partitioned
tables. On Oracle and ClickHouse, the database properties now match the schema you set, and a source
whose saved schema doesn't exist is now an error. Check any script that reads parameters from
`location`. For CSV, TSV and Excel files, check the column names and row counts of tables whose
columns are all text.

Upgrading from `v0.59.0`
· [Previous JSON Schemas (rev4)](https://sq.io/jsonschema/rev4/schemacatalog.json)
· [Current JSON Schemas (rev5)](https://sq.io/jsonschema/rev5/schemacatalog.json)

### All commands

This change affects every `sq inspect` command.

- ☢️ Oracle and ClickHouse: it's now an error if the source's `schema` field names a schema that
  doesn't exist. Before, the output had no tables. Correct the field, or remove it. ([#2351])

### Source output

These changes affect `sq inspect @sales` and `sq inspect @sales --overview`
([field reference](/docs/inspect/source)).

- ☢️ rqlite's `db_version`, `db_semver` and `db_product` now describe the server. If the version is
  unavailable, allow for an empty `db_version` and a missing `db_semver`. ([#2357])
- ☢️ Postgres, SQL Server, MySQL, ClickHouse and Oracle:
  [`location`](/docs/inspect/source#source-location) now shows the value of a connection parameter
  only if `sq` knows that it's safe to show, as for Postgres's `sslmode`. Any other value, such as
  that of Postgres's `options`, is now `xxxxx`. More locations are now masked in full, and such a URL
  now keeps its scheme, as in `mysql://xxxxx`. Before, it was `xxxxx`. To get the text, add
  `--reveal`. ([#2426], [#2493])
- ☢️ rqlite, Cassandra, Databricks, BigQuery, SQLite and DuckDB:
  [`location`](/docs/inspect/source#source-location) follows the same rule. For a file over HTTP, the
  value of every URL parameter, and the text after a `#`, is now `xxxxx`. To get the text, add
  `--reveal`. ([#2506])
- rqlite's [`db_dialect`](/docs/inspect/source#source-db_dialect) now identifies SQLite. For the
  SQLite version, switch from `db_version` to `db_dialect.version`, or from `db_semver` to
  `db_dialect.semver`. ([#2357])
- DuckDB and rqlite now include [`db_properties`](/docs/inspect/source#source-db_properties) in
  verbose JSON and YAML. Use `--overview -v` for the version and settings together. ([#2357])
- With `--expand`, [`location`](/docs/inspect/source#source-location) now masks a secret parameter,
  such as `password` or `_auth_pass`, even if its expanded value looks like a placeholder, such as
  `${a:b}`. Before, the value was shown. To show it, add `--reveal`. ([#2409], [#2493], [#2506])

### Table output

These changes affect `sq inspect @sales.orders`, and each table listed by `sq inspect @sales`
([field reference](/docs/inspect/table)).

- ☢️ SQL Server: [`row_count`](/docs/inspect/table#table-row_count) of a view is now `-1` if SQL
  Server can't count its rows. Before, it could be `0`, or `sq inspect` failed. If you add up row
  counts, skip negative values. ([#2288], [#2319])
- ☢️ SQL Server: [`indexes[].columns`](/docs/inspect/table#indexes) now lists only the index's own key
  columns for a partitioned table. Before, it could start with the partitioning column. Columnstore
  indexes on these tables are no longer listed. ([#2288])
- SQL Server: `clause` of a [check constraint](/docs/inspect/table#check-constraints) can now be
  empty, and `definition` of a [trigger](/docs/inspect/table#triggers) can now be missing, if SQL
  Server hides them from the login. Before, `sq inspect` failed. ([#2288])
- SQLite: a virtual table that `sq` can't read, such as one that needs a missing extension, is now
  listed with an [`error`](/docs/inspect/table#table-error) and a
  [`definition`](/docs/inspect/table#table-definition), and its `row_count` is `-1`. Before,
  `sq inspect` failed for the whole source. If you need every table to be readable, check for
  `error`. ([#2474])
- ☢️ CSV, TSV and Excel: if every column is text, `sq` now takes the first row as the header, unless
  it [looks like data](/docs/source/detect#header-row). The column names change from `A`, `B` to those in the
  file, and the row count drops by one. If your file has no header, set `--ingest.header=false`.
  ([#2458])

### DB props output

These changes affect `sq inspect @sales --dbprops` ([examples](/docs/inspect/dbprops)) and
`db_properties` in verbose source and overview output. For the source fields below, use
`sq inspect @sales --overview`. The SQLite changes also apply to
[document sources](/docs/concepts#document-source) backed by SQLite.

- ☢️ ClickHouse `--dbprops` now lists non-obsolete session settings. The `version` key is gone and
  `database` appears only on servers with that setting. Read `db_version` and `catalog` from the
  overview. ([#2357])
- ☢️ Oracle `--dbprops` now lists initialization parameters if the login can read `V$PARAMETER`.
  Otherwise, it keeps the old fields. For either login, read `catalog`, `schema` and `db_version`
  from the overview in place of `db_name`, `current_schema` and `version`. ([#2357])
- ☢️ Oracle's `current_schema` and ClickHouse's `database`, when present, now reflect the schema
  you set with `--src.schema` or the source's `schema` field. Before, they reported the connection's
  default schema. ([#2351], [#2357])
- ☢️ rqlite `--dbprops` now lists SQLite pragmas. Replace `sqlite_version` with
  `db_dialect.version` from the overview. ([#2357])
- ☢️ SQLite's `compile_options` and `module_list` now contain all values. Iterate over each array
  instead of reading a single string. ([#2357])
- ☢️ SQLite `--dbprops` now omits `pragma_list`. Use the keys of the properties object to list
  the pragmas returned. ([#2357])
- ☢️ SQLite `--dbprops` now fails if a table or view hides a pragma function it calls. Before,
  it could print rows from that object. Use `--overview` without `-v` to skip properties. ([#2357])
- ☢️ DuckDB `--dbprops` now returns numbers and booleans where it previously returned strings.
  Update type checks and remove string conversions for those settings. ([#2357])
- ☢️ DuckDB `--dbprops` now masks [recognized credentials](/docs/inspect/dbprops) with `xxxxx`.
  Read credentials from your original configuration. ([#2357])
- ClickHouse `--dbprops` now masks URLs containing recognized credentials with `xxxxx`. ([#2357])

### Catalogs output

These changes affect `sq inspect @sales --catalogs` ([field reference](/docs/inspect/catalogs)).

- ☢️ ClickHouse: if you set a schema with `--src.schema` or the source's `schema` field, that schema
  is now the one marked as `active`. ([#2351])
- SQLite, rqlite and [document sources](/docs/concepts#document-source) such as CSV: the output now
  lists one catalog, `default`. Before, the command returned an error. ([#1938])

### JSON Schema comparison

If you validate the output, or generate code from the [JSON Schemas](/docs/jsonschema), these are all
the structural changes. The **Before** and **After** links open the JSON Schema for that output in
each revision.

{{< readfile file="v0.60.0.diff.md" required="true" >}}

## v0.59.0 {#v0-59-0}

This release mostly corrects values that were wrong or missing. Foreign keys are more accurate on
Postgres, SQLite and rqlite, and SQL Server, Oracle and ClickHouse now describe the schema you set.
Values changed, but the structure of the JSON is the same, so you mainly need to check scripts that
worked around the old values.

Upgrading from `v0.58.2`
· [Previous JSON Schemas (rev3)](https://sq.io/jsonschema/rev3/schemacatalog.json)
· [Current JSON Schemas (rev4)](https://sq.io/jsonschema/rev4/schemacatalog.json)

### All commands

This change affects every `sq inspect` command if you set a schema on SQL Server, Oracle or
ClickHouse, with `--src.schema` or the source's `schema` field.

- ☢️ `sq inspect` now describes the schema you set. Before, it could describe the default schema, or
  a table with the same name in another schema. To describe the default schema, remove the setting.
  ([#2058], [#2278])

### Source output

This change affects `sq inspect @sales` ([field reference](/docs/inspect/source)).

- ☢️ Oracle: [`size`](/docs/inspect/source#source-size) is now omitted if you set a schema that
  doesn't belong to the connected user. This applies to the source and to each table. ([#2058])

### Table output

These changes affect `sq inspect @sales.orders`, and each table listed by `sq inspect @sales`
([field reference](/docs/inspect/table)).

Several are about foreign keys. As a reminder, [`fk.outgoing`](/docs/inspect/table#foreign-keys) is
the foreign keys that a table declares, and `fk.incoming` is the foreign keys in other tables that
refer to it.

- ☢️ Postgres: `fk.outgoing` and `fk.incoming` are now correct if two tables have a constraint with
  the same name. Before, they could list the wrong table or repeat a column. Remove any workaround,
  and identify a key by its table and name, not by name alone. ([#2237])
- ☢️ Postgres: `fk.incoming` now lists only keys declared in the current schema when you inspect
  one table, as it already did for a whole source. To find a reference from another schema, inspect
  the table that declares it, and check `fk.outgoing[].ref_schema`. ([#2237])
- ☢️ SQLite and rqlite: `fk.outgoing[].ref_table` is now the parent table's own name, even if the
  foreign key spells it in a different case. The parent table now lists that key in `fk.incoming`
  too. ([#1432])
- ☢️ rqlite: `fk`, [`indexes`](/docs/inspect/table#indexes) and
  [`unique_constraints`](/docs/inspect/table#unique-constraints) are now complete. Before, `sq`
  reported only outgoing foreign keys, and only if you inspected the table by name. ([#2182])
- SQLite and rqlite: `fk.outgoing[].ref_columns` now lists the parent table's primary key if the
  foreign key doesn't name any columns. If the parent table doesn't exist, it contains an empty string.
  Before, `sq inspect` failed. ([#2255])
- rqlite: the table name you give can now be in any case, as in `sq inspect @rq.ACTOR`. Before, this
  failed. ([#1432])

### DB props output

These changes affect `sq inspect @sales --dbprops` ([examples](/docs/inspect/dbprops)), and the
`db_properties` field of `sq inspect @sales --verbose`.

- ☢️ CSV, Excel and other [document sources](/docs/concepts#document-source): `query_only` is no
  longer listed. It was always `0`. ([#2236])
- ☢️ CSV, Excel and other document sources: `journal_mode` is now always `delete`. Before, it could
  also be `memory`. ([#2236])

### Schemata output

This change affects `sq inspect @sales --schemata` ([field reference](/docs/inspect/schemata)).

- SQL Server, Oracle and ClickHouse: the schema you set is now marked as `active`. ([#2058], [#2278])

## v0.58.1 {#v0-58-1}

This release changes how columns are described on every database, so check any script that reads
column types or default values. The type name, its parameters and the full type are now in separate
fields, and default values are SQL text. On MySQL and MariaDB, boolean columns also changed in query
results, which affects you even if you don't use `sq inspect`.

Upgrading from `v0.57.0`
· [Previous JSON Schemas (rev1)](https://sq.io/jsonschema/rev1/schemacatalog.json)
· [Current JSON Schemas (rev3)](https://sq.io/jsonschema/rev3/schemacatalog.json)

### All commands

These changes affect which table or schema `sq inspect` describes.

- ☢️ All databases: `sq inspect .data` now reads piped data if there is any. Before, it always
  inspected the active source. To inspect that source, use its handle, as in
  `sq inspect @sales.data`. ([#1949])
- ☢️ DuckDB and ClickHouse: `--src.schema` now applies even if the default schema has a table with the
  same name. ([#1946] for DuckDB)

### Table output: columns

These changes affect the items in `columns`, in `sq inspect @sales.orders` and in each table listed
by `sq inspect @sales` ([field reference](/docs/inspect/table#column)).

For example, this is the first column of a SQLite table, declared as
`amount DECIMAL(10,2) DEFAULT (1 + 6)`:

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

- ☢️ `base_type` no longer includes a length, precision or time zone, so `DECIMAL(10,2)` is now
  `DECIMAL`. Read those from [`type_params`](/docs/inspect/table#column-type_params), or use
  `column_type` for the full type. ([#1526])
- ☢️ `type_params.time_zone` is a new field with a column's declared
  [time zone](/docs/inspect/table#time-zone). If you look for a time zone in `base_type`, use this
  instead. ([#1936])
- ☢️ `default_value` is now SQL text, so a string includes its quotes, as in `'G'`. An explicit `NULL`
  default can now appear as the string `"NULL"`.
- ☢️ `kind` can now be `uuid`. Before, a UUID column was `unknown` on SQLite and `text` on DuckDB.
  ([#1488])
- `type_schema` is a new field with the schema of a user-defined type on Postgres, or of an alias type
  on SQL Server. ([#1526])

#### Postgres

- ☢️ `base_type` now uses SQL names for built-in types: `int4` is now `integer`, `varchar` is now
  `character varying`, `bool` is now `boolean` and `bpchar` is now `character`. ([#1857])
- ☢️ `column_type` now includes the length or precision, so `character varying` is now
  `character varying(255)`. To match every length, use `base_type`. ([#1857])
- ☢️ `base_type` of a domain column is now the domain's name, such as `year`. Before, it was the
  built-in type, such as `int4`, which is now in `underlying_type`. To match both kinds of column,
  use `(.underlying_type // .).base_type` in jq. ([#1857])
- ☢️ `column_type` of an enum is now its name, such as `public.mpaa_rating`. Before, it was
  `USER-DEFINED`. For an array, it's now the element type, such as `text[]`. Before, it was `ARRAY`.
  ([#1857])
- ☢️ `default_value` now includes the schema of types and sequences, so `'G'::mpaa_rating` is now
  `'G'::public.mpaa_rating`. ([#1857])

#### MySQL and MariaDB

- ☢️ `kind` of a signed `TINYINT(1)` or `BOOLEAN` column is now `bool`. Before, it was `int`. This
  changes your **query results** too: they now contain `true` and `false`, not numbers. To keep
  numbers, set [`driver.mysql.tinyint1-as`](/docs/drivers/mysql#boolean-and-tinyint1) to `int`.
  ([#1888])
- ☢️ `default_value` of a string now has quotes on MySQL, so `G` is now `'G'`. ([#1888])

#### SQL Server

- ☢️ `column_type` now matches the declared type, so `decimal(4)` is now `decimal(4,2)` and `int(10)`
  is now `int`. ([#1364])
- ☢️ `column_type` of an alias type is now the alias, such as `dbo.event_code`. The built-in type is
  now in `underlying_type`. ([#1666])

#### Oracle

- ☢️ `column_type` of a number now includes a scale of zero, so `NUMBER(5)` is now `NUMBER(5,0)`.
  ([#1907])
- `default_value` is now included. ([#1907])

#### ClickHouse

- ☢️ `generated_expr` now holds the expression of a `MATERIALIZED` or `ALIAS` column. Before, it was
  in `default_value`. ([#1906])
- ☢️ `nullable` is now `true` for `LowCardinality(Nullable(…))` columns. ([#1906])

#### SQLite, rqlite and document sources

- ☢️ `position` now starts at 1, as on other databases. Before, it started at 0. ([#1642])
- ☢️ `default_value` now keeps the parentheses around an expression, so `1 + 6` is now `(1 + 6)`.
  ([#1884])
- ☢️ `nullable` is now `false` for an `INTEGER PRIMARY KEY` column. ([#1002])
- ☢️ `kind` of a column in a file is now `text` if a number would lose
  [precision](/docs/source/detect#number-precision). Before, it was `decimal`. ([#2137])

### Table output: other fields

These changes affect `sq inspect @sales.orders`, and each table listed by `sq inspect @sales`
([field reference](/docs/inspect/table)).

- ☢️ Databricks: [`row_count`](/docs/inspect/table#table-row_count) can now be `-1`, which means
  unknown, as for a view. If you add up row counts, skip negative values. ([#1747])
- ClickHouse: [`layout`](/docs/inspect/table#table-layout) is a new field with a table's partitioning
  and sort order. ([#1645])

### Catalogs output

This change affects `sq inspect @sales --catalogs` ([field reference](/docs/inspect/catalogs)).

- Oracle: the output now has the database name. Before, the command returned an error. ([#1745])

### Schemata output

This change affects `sq inspect @sales --schemata` ([field reference](/docs/inspect/schemata)).

- Oracle: `catalog` is now the database name. Before, it was empty. ([#1745])

### Text output

This change affects `sq inspect --verbose` if you don't choose another format, such as `--json`.

- ☢️ All databases: the output now shows full column types, and the `UNIQUE CONSTRAINTS` heading is now
  `UNIQUE`. In a script, use [JSON output](/docs/cmd/inspect#json-output) instead. ([#1892], [#1984])

### JSON Schema comparison

If you validate the output, or generate code from the [JSON Schemas](/docs/jsonschema), these are all
the structural changes. The **Before** and **After** links open the JSON Schema for that output in
each revision.

{{< readfile file="v0.58.1.diff.md" required="true" >}}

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
