---
title: Inspect table output
linkTitle: Table output
description: The fields of sq inspect output for a table
lead: ""
draft: false
images: []
weight: 1223
toc: true
url: /docs/inspect/table
---

[`sq inspect @source.table`](/docs/cmd/inspect) reports a table's metadata: its columns, keys,
constraints, indexes and more. This page describes each field of that output. For the
fields of a whole source, see [Inspect source output](/docs/inspect/source).

The examples use the `--yaml` format. The `--json` format has the same fields, with the same names.
The `text`, `markdown` and `html` formats show a subset of them, laid out for reading.

A field with no value, such as a table with no `comment`, is usually left out of the output, rather
than shown empty. The descriptions below note which fields are always present.

## Example

Here's the `film` table from the Postgres [Sakila](https://github.com/neilotoole/sq/blob/master/docs/SAKILA.md)
database. Some of the columns, foreign keys, triggers and indexes are cut, marked by `# ...`.

```shell
$ sq inspect @sakila/pg.film --yaml
```

`sq` produces output similar to this, but without the comments:

<!-- dprint-ignore -->
```yaml
# Table name.
name: film
# Fully qualified name: catalog.schema.table.
name_fq: sakila.public.film
# Table type, the same across databases: table, view, etc.
table_type: table
# The database's own name for the table type.
table_type_db: BASE TABLE
# Number of rows.
row_count: 1000
# Size on disk, in bytes.
size: 425984
# The table's columns, in table order.
columns:
  # Column name.
  - name: film_id
    # Position in the table, counting from 1.
    position: 1
    # True if the column is part of the primary key.
    primary_key: true
    # Bare type name, without parameters.
    base_type: integer
    # Full type, as written in CREATE TABLE.
    column_type: integer
    # sq kind, the same across databases.
    kind: int
    # True if the column accepts NULL.
    nullable: false
    # Default value, as SQL text.
    default_value: nextval('public.film_film_id_seq'::regclass)
  - name: title
    position: 2
    primary_key: false
    base_type: character varying
    column_type: character varying(255)
    # The type's parameters, as fields.
    type_params:
      length: 255
    kind: text
    nullable: false
  # ...
# Foreign keys, in both directions.
fk:
  # Declared on this table, referencing other tables.
  outgoing:
    # Constraint name.
    - name: film_language_id_fkey
      # Table that declares the foreign key.
      table: film
      # Referencing columns, in that table.
      columns:
        - language_id
      # Referenced table.
      ref_table: language
      # Referenced columns, in the same order as columns.
      ref_columns:
        - language_id
      # Action on DELETE of a referenced row.
      on_delete: RESTRICT
      # Action on UPDATE of a referenced row.
      on_update: CASCADE
    # ...
  # Declared on other tables, referencing this table.
  incoming:
    - name: film_actor_film_id_fkey
      # The other table, which declares the foreign key.
      table: film_actor
      columns:
        - film_id
      ref_table: film
      ref_columns:
        - film_id
      on_delete: RESTRICT
      on_update: CASCADE
    # ...
# Triggers on the table.
triggers:
  # Trigger name.
  - name: last_updated
    # Table the trigger is on.
    table: film
    # BEFORE, AFTER or INSTEAD OF.
    timing: BEFORE
    # Events that fire the trigger.
    events:
      - UPDATE
    # True if the trigger is enabled.
    enabled: true
    # Trigger definition, as the database reports it.
    definition: CREATE TRIGGER last_updated BEFORE UPDATE ON film FOR EACH ROW EXECUTE FUNCTION last_updated()
  # ...
# Indexes on the table.
indexes:
  # Index name.
  - name: film_pkey
    # Table the index is on.
    table: film
    # Key columns, in key order.
    columns:
      - film_id
    # True if the index enforces uniqueness.
    unique: true
    # True if the index backs the primary key.
    primary: true
    # Index type, as the database names it.
    type: BTREE
  - name: idx_title
    table: film
    columns:
      - title
    unique: false
    type: BTREE
  # ...
```

Full output: [`table-sakila_pg-film.yaml`](https://github.com/neilotoole/sq/blob/master/site/examples/inspect/table-sakila_pg-film.yaml)

## Table

These fields are at the top level of the output, and describe the table as a whole. In
`sq inspect @source` output, each table is an entry in `.tables[]`, so `.name` there is
`.tables[].name`.

### `name` {#table-name}

jq: `.name` · string
{.field-meta}

The table's name, such as `film`. Always present.

### `name_fq` {#table-name_fq}

jq: `.name_fq` · string
{.field-meta}

The table's fully qualified name. Its parts depend on the database: `sakila.public.film` on
Postgres is catalog, schema and table, while `sakila.film` on MySQL is database and table.

### `table_type` {#table-table_type}

jq: `.table_type` · string
{.field-meta}

What kind of table this is, in terms that are the same for every database: `table`, `view`,
`materialized_view` or `virtual`.

### `table_type_db` {#table-table_type_db}

jq: `.table_type_db` · string
{.field-meta}

The database's own name for the table's type, such as `BASE TABLE` or `VIEW` on Postgres, or
`MergeTree` on ClickHouse. Use [`table_type`](#table-table_type) to compare across databases.

### `view_definition` {#table-view_definition}

jq: `.view_definition` · string
{.field-meta}

For a view, the query that defines it, as the database reports it. The text is
database-specific: it can differ from the `CREATE VIEW` statement that made the view, and it can't
be compared across databases. Not present for a table.

```shell {output=yaml}
$ sq inspect @sakila/pg.actor_info --yaml
name: actor_info
name_fq: sakila.public.actor_info
table_type: view
table_type_db: VIEW
view_definition: "SELECT a.actor_id,\n    a.first_name,\n    a.last_name,\n    string_agg(DISTINCT (c.name::text || ': '::text) || (( SELECT group_concat(f.title::text ORDER BY f.title) AS group_concat\n           FROM film f\n             JOIN film_category fc_1 ON f.film_id = fc_1.film_id\n             JOIN film_actor fa_1 ON f.film_id = fa_1.film_id\n          WHERE fc_1.category_id = c.category_id AND fa_1.actor_id = a.actor_id\n          GROUP BY fa_1.actor_id)), '; '::text) AS film_info\n   FROM actor a\n     LEFT JOIN film_actor fa ON a.actor_id = fa.actor_id\n     LEFT JOIN film_category fc ON fa.film_id = fc.film_id\n     LEFT JOIN category c ON fc.category_id = c.category_id\n  GROUP BY a.actor_id, a.first_name, a.last_name;"
row_count: 200
columns:
# ...
```

Full output: [`table-sakila_pg-actor_info.yaml`](https://github.com/neilotoole/sq/blob/master/site/examples/inspect/table-sakila_pg-actor_info.yaml)

### `error` {#table-error}

jq: `.error` · string
{.field-meta}

The reason that `sq` couldn't read the table. The table is still listed, but without its columns, and
its [`row_count`](#table-row_count) is `null`. Not present for a table that `sq` can read.

At present, only a virtual table or view in
[SQLite](/docs/drivers/sqlite#unreadable-tables-and-views) or
[rqlite](/docs/drivers/rqlite#unreadable-tables-and-views) can have an error. To list the tables
that have one:

```shell
$ sq inspect @docs --json | jq -r '.tables[] | select(.error) | "\(.name): \(.error)"'
sq: warning: failed to read @docs.search: unknown tokenizer: icu
search: unknown tokenizer: icu
```

### `definition` {#table-definition}

jq: `.definition` · string
{.field-meta}

The statement that declares the table. Present only if the table has an [`error`](#table-error). For
a view's query, see [`view_definition`](#table-view_definition).

### `row_count` {#table-row_count}

jq: `.row_count` · integer or null
{.field-meta}

The number of rows in the table or view. Always present.

If the number of rows is unknown, the count is `null`, as for a view on
[Databricks](/docs/drivers/databricks#row-counts) or [BigQuery](/docs/drivers/bigquery#inspect), most
views and some tables on [ClickHouse](/docs/drivers/clickhouse#row-counts), a Postgres materialized
view that [isn't filled](/docs/drivers/postgres#materialized-views) or a Postgres view or table that
[can't be counted](/docs/drivers/postgres#unknown-row-counts), any
[Cassandra](/docs/drivers/cassandra#inspect) table, a SQL Server view that can't be counted, such
as most views that the login can't read, a DuckDB view that reads a table that was dropped, if you
inspect the whole source, or a table with an [`error`](#table-error). To list the tables whose count is unknown:

```shell
$ sq inspect @sakila/ch --json | jq -r '.tables[] | select(.row_count == null) | .name'
```

To add up the counts, you don't need to leave those out, because `add` in `jq` ignores `null`:

```shell
$ sq inspect @sakila/pg --json | jq '[.tables[].row_count] | add'
```

### `size` {#table-size}

jq: `.size` · integer
{.field-meta}

The table's size on disk, in bytes. Not present when the database doesn't report it, as for a
view.

### `comment` {#table-comment}

jq: `.comment` · string
{.field-meta}

The table's comment, where the database supports comments and the table has one.

### `columns` {#table-columns}

jq: `.columns` · array of objects
{.field-meta}

The table's columns, in table order. See [Column](#column). Always present.

### `fk` {#table-fk}

jq: `.fk` · object
{.field-meta}

The foreign keys that connect this table to other tables, in both directions. See
[Foreign keys](#foreign-keys).

### `unique_constraints` {#table-unique_constraints}

jq: `.unique_constraints` · array of objects
{.field-meta}

The table's unique constraints. See [Unique constraints](#unique-constraints).

### `check_constraints` {#table-check_constraints}

jq: `.check_constraints` · array of objects
{.field-meta}

The table's `CHECK` constraints. See [Check constraints](#check-constraints).

### `triggers` {#table-triggers}

jq: `.triggers` · array of objects
{.field-meta}

The triggers attached to the table. See [Triggers](#triggers).

### `indexes` {#table-indexes}

jq: `.indexes` · array of objects
{.field-meta}

The table's indexes. See [Indexes](#indexes).

### `layout` {#table-layout}

jq: `.layout` · object
{.field-meta}

How the database arranges the table's rows: their sort order, and the table's partitioning. See
[Layout](#layout).

## Column

Each entry in [`columns`](#table-columns) describes one column. In `sq inspect @source` output,
the columns are at `.tables[].columns[]`.

### `name` {#column-name}

jq: `.columns[].name` · string
{.field-meta}

The column's name, unquoted. Always present.

### `position` {#column-position}

jq: `.columns[].position` · integer
{.field-meta}

The column's position in the table. It counts from 1 on every driver, including a
[document source](/docs/concepts#document-source) such as CSV or Excel. Always present.

### `primary_key` {#column-primary_key}

jq: `.columns[].primary_key` · boolean
{.field-meta}

`true` if the column is part of the table's primary key. Each column of a composite primary key has
it set. On ClickHouse it is always `false`, because a ClickHouse primary key doesn't enforce
uniqueness. Always present.

### `base_type` {#column-base_type}

jq: `.columns[].base_type` · string
{.field-meta}

The bare type name. For example, both `varchar(16)` and `varchar(255)` have `base_type: varchar`.
For Postgres domains, Postgres enums and SQL Server aliases, this is the type's own name without its
schema. Always present.

| Database   | `column_type`            | `base_type` |
| ---------- | ------------------------ | ----------- |
| Oracle     | `NUMBER(5,2)`            | `NUMBER`    |
| SQL Server | `varchar(16)`            | `varchar`   |
| MySQL      | `tinyint unsigned`       | `tinyint`   |
| ClickHouse | `LowCardinality(String)` | `String`    |
| Postgres   | `public.year`            | `year`      |
| SQLite     | `DECIMAL(5,2)`           | `DECIMAL`   |

SQLite and rqlite report empty strings in both type fields when the catalog reports no type.

For collections and composite types, `base_type` depends on the driver. For example, Postgres
reports `_text` for `text[]`. ClickHouse keeps the arguments in `Array(String)`, `Map(String, UInt8)`
and JSON with typed paths such as `JSON(x UInt8)`. These names are provisional
([#1836](https://github.com/neilotoole/sq/issues/1836)).

### `type_schema` {#column-type_schema}

jq: `.columns[].type_schema` · string
{.field-meta}

The unquoted schema name for a Postgres user-defined type or SQL Server alias, such as `public`
for the Postgres domain `public.year`. Omitted for built-in types.

### `column_type` {#column-column_type}

jq: `.columns[].column_type` · string
{.field-meta}

The full native type expression, including parameters and modifiers. The database can normalize
the original declaration. For example, Postgres reports `integer` for `int4`. Postgres and SQL
Server include the schema for user-defined types, as in `public.year`. Always present, even when
SQLite or rqlite reports an empty string for a column with no type.

| Database   | `column_type`                      |
| ---------- | ---------------------------------- |
| Oracle     | `VARCHAR2(45 CHAR)`                |
| MySQL      | `int(5) unsigned zerofill`         |
| Postgres   | `timestamp(3) with time zone`      |
| SQL Server | `varchar(max)`                     |
| ClickHouse | `LowCardinality(Nullable(String))` |

### `type_params` {#column-type_params}

jq: `.columns[].type_params` · object
{.field-meta}

The [type parameters](#type-parameters) that `sq` reports separately. For example, read
`.type_params.length` for the length of a `varchar` column. The object is omitted when there are
no fields to report, as for Postgres `integer`. Some details appear only in
[`column_type`](#column-column_type), such as the labels of a MySQL `enum`.

### `underlying_type` {#column-underlying_type}

jq: `.columns[].underlying_type` · object
{.field-meta}

The built-in type behind a Postgres domain or SQL Server alias. For a chain of domains, `sq`
follows the chain to the end. The object has its own `base_type` and `column_type`, plus
`type_params` when available.

Built-in types omit `underlying_type`. So do user-defined types with no underlying built-in type,
such as a Postgres enum or a domain over an enum.

For example, the Postgres [`film` table](https://github.com/neilotoole/sq/blob/master/site/examples/inspect/table-sakila_pg-film.yaml)
uses the domain `public.year` for `release_year`.

```yaml
- name: release_year
  base_type: year
  type_schema: public
  column_type: public.year
  underlying_type:
    base_type: integer
    column_type: integer
```

To list the underlying type name when available and the column's own type name otherwise,
use this `jq` expression:

```shell
$ sq inspect @sakila/pg.film -j | jq -r '.columns[] | "\(.name) \(.underlying_type.base_type // .base_type)"'
```

### `kind` {#column-kind}

jq: `.columns[].kind` · string
{.field-meta}

The `sq` [kind](/docs/source/detect#kinds) of the column's data, such as `int`, `text` or `datetime`.
Unlike the type fields above, kinds are the same for every database. A column whose type `sq`
doesn't map to a kind is `unknown`. Always present.

### `nullable` {#column-nullable}

jq: `.columns[].nullable` · boolean
{.field-meta}

`true` if the column accepts `NULL`. Always present.

### `default_value` {#column-default_value}

jq: `.columns[].default_value` · string
{.field-meta}

The column's default as a SQL expression, such as `4.99`, `'G'` or `CURRENT_TIMESTAMP`. For
example, MySQL reports the empty string default as `''`. SQLite and rqlite include parentheses
around expression defaults such as `(1 + 6)`.

The field is omitted when the database reports no default. Depending on the catalog, an explicit
`DEFAULT NULL` can appear as the SQL text `NULL` or be omitted. Databricks omits the field even
for columns with a declared default.

### `comment` {#column-comment}

jq: `.columns[].comment` · string
{.field-meta}

The column's comment, where the database supports comments and the column has one.

### `identity` {#column-identity}

jq: `.columns[].identity` · boolean
{.field-meta}

`true` for an identity column: a Postgres or Oracle `GENERATED ... AS IDENTITY` column, or a SQL
Server `IDENTITY` column.

### `auto_increment` {#column-auto_increment}

jq: `.columns[].auto_increment` · boolean
{.field-meta}

`true` for a MySQL `AUTO_INCREMENT` column, or a SQLite or rqlite column declared with
`AUTOINCREMENT`.

```shell {output=yaml}
$ sq inspect @sakila/my.actor --yaml
# ...
columns:
  - name: actor_id
    position: 1
    primary_key: true
    base_type: smallint
    column_type: smallint unsigned
    type_params:
      unsigned: true
    kind: int
    nullable: false
    auto_increment: true
  # ...
```

Full output: [`table-sakila_my-actor.yaml`](https://github.com/neilotoole/sq/blob/master/site/examples/inspect/table-sakila_my-actor.yaml)

### `generated` {#column-generated}

jq: `.columns[].generated` · boolean
{.field-meta}

`true` for a generated (computed) column, whose value the database computes from an expression.

### `generated_expr` {#column-generated_expr}

jq: `.columns[].generated_expr` · string
{.field-meta}

The expression of a generated column, as SQL text, where the database reports it. It can be
missing even when [`generated`](#column-generated) is `true`.

### `collation` {#column-collation}

jq: `.columns[].collation` · string
{.field-meta}

The column's collation, such as `utf8mb4_0900_ai_ci`, where the database reports one. SQLite and
rqlite don't, even for a column declared with `COLLATE`.

## Type parameters

jq: `.columns[].type_params` · object
{.field-meta}

The fields of [`type_params`](#column-type_params). A numeric zero is a value. For
example, `decimal(10,0)` reports `scale: 0`. Boolean flags appear only when true.

| Field                     | Type    | Description                                                                        | Column type                | Value         |
| ------------------------- | ------- | ---------------------------------------------------------------------------------- | -------------------------- | ------------- |
| `length`                  | integer | Maximum length of a character, binary or bit-string type.                          | `varchar(16)`              | `16`          |
| `length_max`              | boolean | `true` when the length is the database's maximum keyword.                          | `varchar(max)`             | `true`        |
| `length_unit`             | string  | The length unit written in the type. Oracle only: `char`, for character semantics. | `VARCHAR2(45 CHAR)`        | `char`        |
| `precision`               | integer | Total number of digits of a numeric type.                                          | `decimal(5,2)`             | `5`           |
| `precision_max`           | boolean | `true` when the precision is the database's maximum keyword.                       | `NUMBER(*,0)`              | `true`        |
| `scale`                   | integer | Number of digits after the decimal point. Can be negative on Oracle and Postgres.  | `decimal(5,2)`             | `2`           |
| `binary_precision`        | integer | Precision in binary bits. Oracle `FLOAT` only.                                     | `FLOAT(126)`               | `126`         |
| `datetime_precision`      | integer | Number of fractional-second digits of a time type.                                 | `timestamp(3)`             | `3`           |
| [`time_zone`](#time-zone) | object  | A SQL time zone clause or a named zone argument.                                   | `DateTime('UTC')`          | `{name: UTC}` |
| `display_width`           | integer | Integer display width on MySQL and MariaDB. It doesn't affect storage.             | `tinyint(1)`               | `1`           |
| `unsigned`                | boolean | `true` for a MySQL or MariaDB `UNSIGNED` type.                                     | `tinyint unsigned`         | `true`        |
| `zerofill`                | boolean | `true` for a MySQL or MariaDB `ZEROFILL` type.                                     | `int(5) unsigned zerofill` | `true`        |
| `low_cardinality`         | boolean | `true` for a ClickHouse `LowCardinality(...)` type.                                | `LowCardinality(String)`   | `true`        |

For example, a SQL Server `varchar(255)` column has a `length`, and a `decimal(4,2)` column has a
`precision` and a `scale`:

```shell {output=yaml}
$ sq inspect @sakila/ms.film --yaml
# ...
columns:
  # ...
  - name: title
    # ...
    column_type: varchar(255)
    type_params:
      length: 255
    # ...
  # ...
  - name: rental_rate
    # ...
    column_type: decimal(4,2)
    type_params:
      precision: 4
      scale: 2
    # ...
```

Full output: [`table-sakila_ms-film.yaml`](https://github.com/neilotoole/sq/blob/master/site/examples/inspect/table-sakila_ms-film.yaml)

### Time zone {#time-zone}

jq: `.columns[].type_params.time_zone` · object
{.field-meta}

A column type can specify a SQL clause or a named time zone. When present, `time_zone` has
exactly one field.

| Field    | Type   | Meaning                                                                                               |
| -------- | ------ | ----------------------------------------------------------------------------------------------------- |
| `clause` | string | `with_time_zone` for `WITH TIME ZONE`, or `with_local_time_zone` for Oracle's `WITH LOCAL TIME ZONE`. |
| `name`   | string | The zone argument of ClickHouse `DateTime` or `DateTime64`, with case preserved.                      |

DuckDB reports the SQL clause for a `TIMESTAMPTZ` column.

<!-- dprint-ignore -->
```yaml
- name: paid_at
  base_type: TIMESTAMP
  column_type: TIMESTAMP WITH TIME ZONE
  type_params:
    time_zone:
      clause: with_time_zone
```

See the [full DuckDB output](https://github.com/neilotoole/sq/blob/master/site/examples/inspect/table-duck-payment.yaml).

ClickHouse reports the zone name for a `DateTime64` column. The fractional-second precision
stays alongside `time_zone`, even when it is zero.

<!-- dprint-ignore -->
```yaml
- name: received_at
  base_type: DateTime64
  column_type: DateTime64(0, 'America/Denver')
  type_params:
    datetime_precision: 0
    time_zone:
      name: America/Denver
```

See the [full ClickHouse output](https://github.com/neilotoole/sq/blob/master/site/examples/inspect/table-sakila_ch-events.yaml).

The field describes the declaration. Postgres `timestamp(3) without time zone` reports only
`datetime_precision: 3`. SQL Server `datetimeoffset` and MySQL `timestamp` also omit `time_zone`,
even though their values can carry an offset or depend on the session's zone. Databricks
`timestamp` and `timestamp_ntz` also omit the field.

To list columns with either form, including domains, look at the underlying type when present.

```shell
$ sq inspect @src.tbl --json | jq '.columns[] | (.underlying_type // .).type_params.time_zone as $z | select($z) | {column: .name, time_zone: $z}'
```

## Foreign keys

jq: `.fk.outgoing[]`, `.fk.incoming[]` · object
{.field-meta}

The [`fk`](#table-fk) field has two lists:

- `outgoing`: the foreign keys declared on this table, which reference other tables.
- `incoming`: the foreign keys declared on other tables, which reference this table.

Each foreign key within a schema appears twice, in `outgoing` of the table that declares it and in
`incoming` of the table it references. In the [example](#example), `film_actor_film_id_fkey`
appears in `film`'s `incoming` list, and also in `film_actor`'s `outgoing` list. `fk` is not present
when the table has no foreign keys in either direction. If a table has a foreign key that points to
itself, the key is in both of that table's lists.

On Postgres, different tables can use the same constraint name. Within a schema, use
the pair `table` and `name` to identify a foreign key. For
[references to other schemas](#foreign-key-differences), inspect the declaring
table's `outgoing` list.

Each entry has the same fields, whichever list it's in:

| Field         | Type             | Description                                                                                                |
| ------------- | ---------------- | ---------------------------------------------------------------------------------------------------------- |
| `name`        | string           | The constraint name.                                                                                       |
| `table`       | string           | The table that declares the foreign key. For an `incoming` entry, this is the other table. Always present. |
| `columns`     | array of strings | The columns in `table` that hold the reference, in key order. Always present.                              |
| `ref_catalog` | string           | The catalog of the referenced table, when it differs from `table`'s catalog.                               |
| `ref_schema`  | string           | The schema of the referenced table, when it differs from `table`'s schema.                                 |
| `ref_table`   | string           | The referenced table. Always present.                                                                      |
| `ref_columns` | array of strings | The referenced columns, in the same order as `columns`. Always present.                                    |
| `on_delete`   | string           | The action on `DELETE` of a referenced row, such as `CASCADE`, `RESTRICT`, `SET NULL` or `NO ACTION`.      |
| `on_update`   | string           | The action on `UPDATE` of a referenced row.                                                                |

In SQLite, a foreign key can leave out the referenced columns, as in `REFERENCES film`. `sq` then
reports the primary key of the referenced table. If that table doesn't exist, has no primary key, or
is a virtual table, the entry in `ref_columns` is an empty string.

For example, Postgres `film` references `language`, and `film_actor` references `film`:

```shell {output=yaml}
$ sq inspect @sakila/pg.film --yaml
# ...
fk:
  outgoing:
    - name: film_language_id_fkey
      table: film
      columns:
        - language_id
      ref_table: language
      ref_columns:
        - language_id
      on_delete: RESTRICT
      on_update: CASCADE
    # ...
  incoming:
    - name: film_actor_film_id_fkey
      table: film_actor
      columns:
        - film_id
      ref_table: film
      ref_columns:
        - film_id
      on_delete: RESTRICT
      on_update: CASCADE
    # ...
```

Full output: [`table-sakila_pg-film.yaml`](https://github.com/neilotoole/sq/blob/master/site/examples/inspect/table-sakila_pg-film.yaml)

To list every foreign key in a source, see the [cookbook](/docs/cookbook#list-foreign-keys).

### Differences between databases {#foreign-key-differences}

- **ClickHouse and Cassandra** don't have foreign keys, so there's no `fk`.
- **`on_delete` and `on_update`:** Oracle reports only `on_delete`. DuckDB reports neither.
- **References to other schemas:** these appear in `outgoing`, with `ref_schema`. But `incoming` has
  only the foreign keys that are declared in the schema you're inspecting. DuckDB doesn't allow
  foreign keys between schemas.
- **BigQuery** reports `incoming` only when you inspect the whole source, not one table.

## Unique constraints

jq: `.unique_constraints[]` · object
{.field-meta}

Each entry in [`unique_constraints`](#table-unique_constraints) is one `UNIQUE` constraint. The
primary key isn't listed here: see [`primary_key`](#column-primary_key).

| Field     | Type             | Description                                                              |
| --------- | ---------------- | ------------------------------------------------------------------------ |
| `name`    | string           | The constraint name.                                                     |
| `table`   | string           | The table the constraint is on. Always present.                          |
| `columns` | array of strings | The columns the constraint covers, in declaration order. Always present. |

```shell {output=yaml}
$ sq inspect @sakila/my.rental --yaml
# ...
unique_constraints:
  - name: rental_date
    table: rental
    columns:
      - rental_date
      - inventory_id
      - customer_id
  # ...
```

Full output: [`table-sakila_my-rental.yaml`](https://github.com/neilotoole/sq/blob/master/site/examples/inspect/table-sakila_my-rental.yaml)

## Check constraints

jq: `.check_constraints[]` · object
{.field-meta}

Each entry in [`check_constraints`](#table-check_constraints) is one `CHECK` constraint.

| Field    | Type   | Description                                                                                                                                             |
| -------- | ------ | ------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `name`   | string | The constraint name.                                                                                                                                    |
| `table`  | string | The table the constraint is on. Always present.                                                                                                         |
| `clause` | string | The constraint's expression, as the database reports it. It's database-specific. Always present, but empty if the database doesn't let the user see it. |

```shell {output=yaml}
$ sq inspect @sakila/ms.film --yaml
# ...
check_constraints:
  - name: CHECK_special_features
    table: film
    clause: ([special_features] IS NULL OR [special_features] like '%Trailers%' OR [special_features] like '%Commentaries%' OR [special_features] like '%Deleted Scenes%' OR [special_features] like '%Behind the Scenes%')
  - name: CHECK_special_rating
    table: film
    clause: ([rating]='NC-17' OR [rating]='R' OR [rating]='PG-13' OR [rating]='PG' OR [rating]='G')
  # ...
```

Full output: [`table-sakila_ms-film.yaml`](https://github.com/neilotoole/sq/blob/master/site/examples/inspect/table-sakila_ms-film.yaml)

## Triggers

jq: `.triggers[]` · object
{.field-meta}

Each entry in [`triggers`](#table-triggers) is one trigger on the table.

| Field        | Type             | Description                                                                                                                            |
| ------------ | ---------------- | -------------------------------------------------------------------------------------------------------------------------------------- |
| `name`       | string           | The trigger name. Always present.                                                                                                      |
| `table`      | string           | The table the trigger is on. Always present.                                                                                           |
| `timing`     | string           | When the trigger fires relative to the event: `BEFORE`, `AFTER` or `INSTEAD OF`.                                                       |
| `events`     | array of strings | The events that fire the trigger: `INSERT`, `UPDATE` or `DELETE`. Some databases allow more than one.                                  |
| `enabled`    | boolean          | Whether the trigger is enabled. Not present on databases that can't disable a trigger, such as MySQL and SQLite.                       |
| `definition` | string           | The trigger's definition, as the database reports it. It's database-specific. Not present if the database doesn't let the user see it. |

For example, a Postgres trigger on `film`:

```shell {output=yaml}
$ sq inspect @sakila/pg.film --yaml
# ...
triggers:
  # ...
  - name: last_updated
    table: film
    timing: BEFORE
    events:
      - UPDATE
    enabled: true
    definition: CREATE TRIGGER last_updated BEFORE UPDATE ON film FOR EACH ROW EXECUTE FUNCTION last_updated()
  # ...
```

Full output: [`table-sakila_pg-film.yaml`](https://github.com/neilotoole/sq/blob/master/site/examples/inspect/table-sakila_pg-film.yaml)

## Indexes

jq: `.indexes[]` · object
{.field-meta}

Each entry in [`indexes`](#table-indexes) is one index on the table.

| Field     | Type             | Description                                                                                                                       |
| --------- | ---------------- | --------------------------------------------------------------------------------------------------------------------------------- |
| `name`    | string           | The index name. Always present.                                                                                                   |
| `table`   | string           | The table the index is on. Always present.                                                                                        |
| `columns` | array of strings | One entry per key position, in key order. An expression key position, such as `lower(title)`, is an empty string. Always present. |
| `unique`  | boolean          | `true` if the index enforces uniqueness. Always present.                                                                          |
| `primary` | boolean          | `true` if the index backs the table's primary key.                                                                                |
| `type`    | string           | The database's name for the index type, such as `BTREE`, `HASH`, `GIN` or `NONCLUSTERED`.                                         |

For example, the index that backs Postgres `film`'s primary key, and an index on `title`:

```shell {output=yaml}
$ sq inspect @sakila/pg.film --yaml
# ...
indexes:
  - name: film_pkey
    table: film
    columns:
      - film_id
    unique: true
    primary: true
    type: BTREE
  # ...
  - name: idx_title
    table: film
    columns:
      - title
    unique: false
    type: BTREE
```

Full output: [`table-sakila_pg-film.yaml`](https://github.com/neilotoole/sq/blob/master/site/examples/inspect/table-sakila_pg-film.yaml)

Databases differ in which indexes they report. Postgres, MySQL, SQL Server and SQLite include the
indexes that back the primary key and unique constraints. But a SQLite `INTEGER PRIMARY KEY` column
doesn't have an index. Oracle leaves out the indexes it names itself, and DuckDB reports only indexes
made with `CREATE INDEX`. `sq` also leaves out an index whose key positions are all expressions, such
as an index on just `lower(title)`. To find primary keys and unique constraints on any database, use
[`primary_key`](#column-primary_key) and [`unique_constraints`](#unique-constraints) instead. To list
the indexes in a source that aren't unique, see the
[cookbook](/docs/cookbook#list-non-unique-indexes).

## Layout

jq: `.layout` · object
{.field-meta}

The [`layout`](#table-layout) field describes how the database arranges the table's rows. It's
not present when the table has neither a sort order nor partitioning. Only ClickHouse and
Cassandra report it so far.

| Field          | Type             | Description                                                                           |
| -------------- | ---------------- | ------------------------------------------------------------------------------------- |
| `sort_order`   | array of objects | The order the database keeps the rows in, one entry per key position, in key order.   |
| `partitioning` | object           | How the table is split into partitions. Not present when the table isn't partitioned. |

Each `sort_order` entry (`.layout.sort_order[]`) has:

| Field       | Type   | Description                                                                   |
| ----------- | ------ | ----------------------------------------------------------------------------- |
| `column`    | string | The column, when the key position is a plain column.                          |
| `expr`      | string | The expression, when the key position is an expression, such as `toDate(ts)`. |
| `direction` | string | `asc` or `desc`. Always present.                                              |
| `nulls`     | string | Where nulls sort, `first` or `last`, when the database reports it.            |

`partitioning` (`.layout.partitioning`) has:

| Field             | Type             | Description                                                                                     |
| ----------------- | ---------------- | ----------------------------------------------------------------------------------------------- |
| `method`          | string           | How rows are assigned to partitions: `range`, `list`, `hash`, `key` or `value`. Always present. |
| `count`           | integer          | The number of partitions, where the database fixes it, as for hash partitioning.                |
| `keys`            | array of objects | The partition key positions, each with `column` or `expr` as in `sort_order`. Always present.   |
| `subpartitioning` | object           | How each partition is split again, with the same fields as `partitioning`.                      |

```shell {output=yaml}
$ sq inspect @sakila/ch.film --yaml
# ...
layout:
  sort_order:
    - column: film_id
      direction: asc
```

Full output: [`table-sakila_ch-film.yaml`](https://github.com/neilotoole/sq/blob/master/site/examples/inspect/table-sakila_ch-film.yaml)

In ClickHouse, a MergeTree table's sorting key (its `ORDER BY`) gives `sort_order`, and its
partition key gives `partitioning`. For example, create a table that isn't part of Sakila:

```sql
CREATE TABLE visits (ts DateTime, user_id UInt64, event String)
ENGINE = MergeTree PARTITION BY toYYYYMM(ts) ORDER BY (user_id, toDate(ts));
```

```shell {output=yaml}
$ sq inspect @sakila/ch.visits --yaml
# ...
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

The method is `value` because ClickHouse makes one partition for each value of the key. In rare
cases, `sq` can't read the direction of a sorting key, and leaves out `sort_order`. So a table
without it can still have a sorting key.

In Cassandra, a table's partition key gives `partitioning`, also with the method `value`. Its
clustering columns give `sort_order`, which is the order of the rows within each partition.
