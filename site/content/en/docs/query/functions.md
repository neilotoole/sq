---
title: Query functions
linkTitle: Functions
description: The functions you can use in sq queries
lead: ""
draft: false
images: []
weight: 1212
toc: true
tocEndLevel: 4
url: /docs/query/functions
---

`sq` ships a small "standard library" of portable functions that behave
(more or less) the same whether the backing DB is Postgres, MySQL, etc. For functions specific to a single backend, see
[proprietary functions](#proprietary-functions).

## Aggregate functions

`sq` standardizes the result types of aggregate functions where possible.
The tables below show the result kinds and where drivers differ.

Result kind by function:

| Function                                           | Result kind        | Notes                                                                                                                                               |
| -------------------------------------------------- | ------------------ | --------------------------------------------------------------------------------------------------------------------------------------------------- |
| [`avg`](#avg)                                      | `float`            | On Databricks, directly selected decimal averages return `float`, interval averages return `text`, and expressions around `avg()` use native types. |
| [`sum`](#sum)                                      | `decimal`          | Precision depends on the input type and driver. See the table below.                                                                                |
| [`count`](#count), [`count_unique`](#count_unique) | `int`              | Row and value counts are always integers.                                                                                                           |
| [`max`](#max), [`min`](#min)                       | same as the column | No cast; the result kind is inherited from the operand column.                                                                                      |

{{< alert icon="👉" >}}
`avg` generally returns a `float` to preserve fractional results for integer
inputs. `sum` returns a `decimal` to preserve the precision of exact sums. The
[current rationale](https://github.com/neilotoole/sq/discussions/845) may still
change (see below).
{{< /alert >}}

In [JSON](/docs/output/#json) and [YAML](/docs/output/#yaml), a `decimal` is
rendered as a quoted string by default (so `sum(.actor_id)` is `"20100"`, not a
bare number), which is precision-safe. Use
[`--format.decimal=number`](/docs/output/#decimal) to render bare numbers instead.

`avg` and `sum` are where backends differ most. To keep the surfaced type
uniform, `sq` injects a SQL cast, or, where a cast can't help, pins the kind.
The mechanism and any fidelity caveat vary by driver:

| Driver                                   | `avg`                                         | `sum`                                     | Fidelity notes                                                                                                                               |
| ---------------------------------------- | --------------------------------------------- | ----------------------------------------- | -------------------------------------------------------------------------------------------------------------------------------------------- |
| [`postgres`](/docs/drivers/postgres)     | cast result to `DOUBLE PRECISION`             | cast result to unconstrained `NUMERIC`    | Sum is exact; full scale preserved.                                                                                                          |
| [`mysql`](/docs/drivers/mysql)           | cast result to `DOUBLE`                       | cast result to `DECIMAL(65, 30)`          | Full scale preserved (MySQL maxima).                                                                                                         |
| [`sqlite3`](/docs/drivers/sqlite)        | native (float)                                | kind pinned, no SQL cast                  | A sum over a non-integer column is computed in float, so small drift is possible.                                                            |
| [`rqlite`](/docs/drivers/rqlite)         | native (float)                                | kind pinned, no SQL cast                  | As `sqlite3`, plus a very large integer sum (beyond 2^53) can drift over the HTTP API.                                                       |
| [`sqlserver`](/docs/drivers/sqlserver)   | cast operand to `FLOAT`                       | cast operand to `DECIMAL(38, 6)`          | Operand cast avoids integer-division truncation and overflow; the sum rounds per row at 6 places.                                            |
| [`clickhouse`](/docs/drivers/clickhouse) | native (float)                                | cast result to `Nullable(Decimal(38, 6))` | Cut off after 6 fractional places, not rounded; overflows beyond 32 integer digits.                                                          |
| [`oracle`](/docs/drivers/oracle)         | cast result to `BINARY_DOUBLE`                | cast result to `NUMBER(38, 6)`            | Rounds to 6 fractional places; overflows beyond 32 integer digits. `count`, `count_unique`, and `rownum` are pinned to `int`.                |
| [`duckdb`](/docs/drivers/duckdb)         | native (float)                                | kind pinned, no SQL cast                  | Native sum over integer (HUGEINT) and decimal columns is lossless; a `DOUBLE` column's sum is computed in float, so small drift is possible. |
| [`databricks`](/docs/drivers/databricks) | widen projected `DECIMAL` results to `DOUBLE` | cast result to `DECIMAL(38, 6)`           | The sum rounds to 6 fractional places and overflows beyond 32 integer digits.                                                                |
| [`bigquery`](/docs/drivers/bigquery)     | cast result to `FLOAT64`                      | cast result to `BIGNUMERIC`               | Sum is exact for integer and decimal columns.                                                                                                |
| [`cassandra`](/docs/drivers/cassandra)   | native (float)                                | kind pinned, no SQL cast                  | As `sqlite3`, which computes it.                                                                                                             |

{{< alert icon="⚠️" >}}
How `sq` harmonizes numeric types is still evolving. Proposed changes, including
config options such as `result.numeric.type`, portable cast functions like
`decimal(x)`, `int(x)`, and `float(x)`, and normalizing the `/` division
operator, are under discussion in
[#845](https://github.com/neilotoole/sq/discussions/845). The details described
here may change in future versions.
{{< /alert >}}

### `avg`

`avg` returns the average of all non-null values of the column.

```shell
$ sq '.actor | avg(.actor_id)'
avg(.actor_id)
100.5
```

For numeric input, `avg` normally returns a `float`. Postgres, MySQL and Oracle cast the result in
SQL. Averages of day-time and year-month intervals return `text`.

On Databricks, `sq` converts a `DECIMAL` average to `DOUBLE` in SQL, so that later operations such
as `unique` use the converted value:

- This applies to an average that you select directly or in parentheses, and to one passed on from
  an earlier stage.
- An expression such as `avg(.amount) + 1` keeps its Databricks result type.

Converting a decimal to a float can lose precision beyond roughly 15 to 17
significant digits. On Databricks, use `_avg(.amount)` to read the native
decimal result in SLQ, or run native SQL with [`sq sql`](/docs/cmd/sql). The
database may round the average before returning it.

{{< alert icon="👉" >}}
On SQL Server, `AVG` over an integer column natively performs integer division
and truncates (the average of `1` to `200` would be `100`, not `100.5`). `sq`
casts the operand to a float so `avg` returns the true fractional value.
{{< /alert >}}

### `count`

The no-arg `count` function returns the total number of rows.

```shell
$ sq '.actor | count'
count
200
```

That renders to SQL as:

```sql
SELECT count(*) AS "count" FROM "actor"
```

`count()` and `count(*)` are the same as `count`:

```shell
$ sq '.actor | count(*)'
count
200
```

With an argument, `count(.x)` returns a count of the number of times
that `.x` is not null in a group.

```shell
# count of non-null values in col first_name
$ sq '.actor | count(.first_name)'
```

You can also supply an alias:

```shell
$ sq '.actor | count:quantity'
quantity
200
```

### `count_unique`

`count_unique` counts the unique non-null values of a column. It takes exactly one column.

```shell
$ sq '.actor | count_unique(.first_name)'
count_unique(.first_name)
128
```

That renders to SQL as:

```sql
SELECT count(DISTINCT "first_name") AS "count_unique(.first_name)" FROM "actor"
```

### `max`

`max` returns the maximum value of the column.

```shell
$ sq '.payment | max(.amount)'
max(.amount)
11.99
```

### `min`

`min` returns the minimum non-null value of the column.

```shell
$ sq '.payment | min(.amount)'
min(.amount)
0
```

### `sum`

`sum` returns the sum of all non-null values for the column. If there are no
input rows, null is returned.

```shell
# Postgres source
$ sq '.payment | sum(.amount)'
sum(.amount)
67416.51
```

`sum` returns a `decimal` on every database, because a float could lose precision. In JSON output, a
decimal is a quoted string, so `sum(.actor_id)` is `"20100"` rather than a bare number.

How exact the sum is depends on the database:

| Database                          | Sum of an integer or decimal column                                                                                             |
| --------------------------------- | ------------------------------------------------------------------------------------------------------------------------------- |
| Postgres, MySQL, DuckDB, BigQuery | Exact.                                                                                                                          |
| SQLite, rqlite, Cassandra         | Integers are exact, except above 2^53 on rqlite. Decimals can be slightly off, e.g. `67416.51000000001`.                        |
| Oracle, ClickHouse, Databricks    | Rounded to 6 decimal places, or cut off there on ClickHouse. Fails if the sum has more than 32 digits before the decimal point. |
| SQL Server                        | The same, except that each value is rounded before it's added.                                                                  |

A sum of a floating-point column can be slightly off on any database. For how `sq` converts the
result on each database, see [Aggregate functions](#aggregate-functions).

## String functions

These functions test a column against a string and return a boolean, so they're typically used
inside [`where`](/docs/query#filter-results-where).

On SQL Server, they work only as a condition, in `where`, `having` or a join. You can't select the
result, or compare it with `true` or `false`
([#2380](https://github.com/neilotoole/sq/issues/2380)). The same goes for Oracle before 23ai.

| Case-sensitive              | Case-insensitive              | True when                                   |
| --------------------------- | ----------------------------- | ------------------------------------------- |
| [`contains`](#contains)     | [`icontains`](#icontains)     | The column contains the text                |
| [`startswith`](#startswith) | [`istartswith`](#istartswith) | The column starts with the text             |
| [`endswith`](#endswith)     | [`iendswith`](#iendswith)     | The column ends with the text               |
| [`like`](#like)             | [`ilike`](#ilike)             | The column matches a pattern with wildcards |

The first three rows look for the exact text you give, which must be a quoted string. `sq` escapes
any `%`, `_` or other wildcard in it. An empty string matches every row where the column isn't null.

None of these functions accepts a [variable](/docs/query#predefined-variables) set with `--arg`.

Accents and letters outside A to Z can give different results on different databases. See
[case sensitivity by database](#case-sensitivity-by-database).

### `contains`

`contains(col, str)` is true when `col` contains `str`. Matching is case-sensitive.

```shell
$ sq '.actor | where(contains(.first_name, "ANG")) | .first_name, .last_name'
first_name  last_name
ANGELA      HUDSON
ANGELINA    ASTAIRE
ANGELA      WITHERSPOON
```

Unlike jq's `contains`, it works only on strings, not on arrays or objects.

### `icontains`

`icontains(col, str)` is the case-insensitive version of [`contains`](#contains).

```shell
$ sq '.actor | where(icontains(.first_name, "angela")) | .first_name, .last_name'
first_name  last_name
ANGELA      HUDSON
ANGELA      WITHERSPOON
```

### `startswith`

`startswith(col, str)` is true when `col` starts with `str`. Matching is case-sensitive.

```shell
$ sq '.actor | where(startswith(.last_name, "MCC")) | .first_name, .last_name'
first_name  last_name
MICHELLE    MCCONAUGHEY
CARY        MCCONAUGHEY
```

### `istartswith`

`istartswith(col, str)` is the case-insensitive version of [`startswith`](#startswith).

```shell
$ sq '.actor | where(istartswith(.last_name, "mcc")) | .first_name, .last_name'
first_name  last_name
MICHELLE    MCCONAUGHEY
CARY        MCCONAUGHEY
```

### `endswith`

`endswith(col, str)` is true when `col` ends with `str`. Matching is case-sensitive.

```shell
$ sq '.actor | where(endswith(.last_name, "LSON")) | .first_name, .last_name'
first_name  last_name
BETTE       NICHOLSON
WILL        WILSON
```

### `iendswith`

`iendswith(col, str)` is the case-insensitive version of [`endswith`](#endswith).

```shell
$ sq '.actor | where(iendswith(.last_name, "lson")) | .first_name, .last_name'
first_name  last_name
BETTE       NICHOLSON
WILL        WILSON
```

### `like`

`like(col, pattern)` matches a pattern in which `%` stands for any text, and `_` for any single
character. Matching is case-sensitive, except on SQLite, rqlite and Cassandra sources, and in some
[Oracle sessions](#case-sensitivity-by-database).

```shell
$ sq '.actor | where(like(.last_name, "PEN%")) | .first_name, .last_name'
first_name  last_name
GARY        PENN
RICHARD     PENN

$ sq '.actor | where(like(.last_name, "W__D")) | .first_name, .last_name'
first_name  last_name
UMA         WOOD
FAY         WOOD
```

An empty pattern matches only empty strings, as in SQL.

To match a literal `%` or `_`, use [`contains`](#contains). `like` and `ilike` pass the pattern to
the database unchanged, so the database's own rules apply to other characters:

- On SQL Server, `[...]` is a character class. For example, `like(.col, "[abc]")` matches `a`, `b`
  or `c`. On other databases, it matches the text `[abc]`.
- On Postgres, MySQL, MariaDB, ClickHouse, Databricks and BigQuery, a backslash (`\`) is an escape
  character. On MySQL and MariaDB, that's unless the session sets the `NO_BACKSLASH_ESCAPES` SQL
  mode. In a quoted string, `sq` needs two backslashes for each one. For example,
  `like(.col, "50\\%")` matches the text `50%`.
- On MySQL and MariaDB, `_` in `like` matches one byte, not one character. A letter such as `É`
  takes two bytes in UTF-8, so it needs two underscores. `ilike` matches it with one.

#### Column as pattern

With `like` and `ilike`, the pattern can be a column instead of a quoted string. This is useful for
matching data against stored rules.

```shell
$ sq '.events | where(like(.message, .pattern))'
```

`%` and `_` in the pattern column are wildcards. A row whose pattern is null doesn't match.

### `ilike`

`ilike(col, pattern)` is the case-insensitive version of [`like`](#like).

```shell
$ sq '.actor | where(ilike(.last_name, "pen%")) | .first_name, .last_name'
first_name  last_name
GARY        PENN
RICHARD     PENN
```

### Case sensitivity by database

`sq` uses different SQL on each database, to make the results as alike as it can:

| Database                  | Case-sensitive                                     | Case-insensitive                                                      |
| ------------------------- | -------------------------------------------------- | --------------------------------------------------------------------- |
| Postgres, DuckDB          | `LIKE`                                             | `ILIKE`                                                               |
| MySQL, MariaDB            | `LIKE BINARY`                                      | `LIKE` on `LOWER()` of both                                           |
| SQL Server                | `LIKE` with `COLLATE Latin1_General_BIN2`          | `LIKE` with `COLLATE Latin1_General_CI_AS`                            |
| Oracle, Databricks        | `LIKE`                                             | `LIKE` on `LOWER()` of both                                           |
| ClickHouse                | `position()`, `startsWith()`, `endsWith()`, `LIKE` | `positionCaseInsensitive()`, the others on `lower()` of both, `ILIKE` |
| BigQuery                  | `STRPOS()`, `STARTS_WITH()`, `ENDS_WITH()`, `LIKE` | The same, on `LOWER()` of both                                        |
| SQLite, rqlite, Cassandra | `instr()`, `substr()`                              | `LIKE`                                                                |

These are the differences you might see:

- **SQLite, rqlite and Cassandra** ignore case only for the letters A to Z, so `é` doesn't match `É`.
  `like` is case-insensitive there, the same as `ilike`.
- **ClickHouse** also ignores case only for A to Z, except in `ilike`.
- **MySQL and MariaDB** can ignore accents too in the case-insensitive functions, so that `e` matches
  `é`. That depends on the collation.
- **Oracle** matches without regard to case if the session sets `NLS_COMP=LINGUISTIC` with a
  case-insensitive `NLS_SORT`. That isn't the default.

## Other functions

### `catalog`

`catalog` returns the default [catalog](/docs/concepts#schema--catalog) of the DB connection.
See also: [`schema`](#schema).

```shell
# Postgres source
$ sq 'catalog()'
catalog()
sakila
```

`catalog` honors the `--src.schema` flag, when used in
the `catalog.schema` form. For example:

```shell
# Override both catalog and schema via the catalog.schema form
$ sq --src.schema postgres.information_schema 'catalog(), schema()'
catalog()  schema()
postgres   information_schema
```

However, not every driver can switch catalog this way. See the
[driver comparison](/docs/drivers#schema-and-catalog) for which ones can. Some drivers also report a
placeholder catalog:

- MySQL treats catalog and schema as somewhat
  [interchangeable](https://dev.mysql.com/doc/connector-odbc/en/connector-odbc-usagenotes-functionality-catalog-schema.html).
  It's a mess. But, looking into `INFORMATION_SCHEMA.SCHEMATA`, MySQL lists `CATALOG_NAME` as
  `def` (for `default`). Thus, with a MySQL source, `catalog()` returns the value of
  `CATALOG_NAME`, i.e. `def`.
- SQLite doesn't support catalogs at all. Nor does it implement `INFORMATION_SCHEMA`. Rather
  than return `NULL` or an empty string, `sq`'s SQLite and rqlite drivers choose to implement
  `catalog()` by returning the string `default`.

### `schema`

`schema` returns the default [schema](/docs/concepts#schema--catalog) of the DB connection.
See also: [`catalog`](#catalog).

```shell
# Postgres source
$ sq 'schema()'
schema()
public

# Switch to SQL Server source
$ sq src @sakila/ms19
$ sq 'schema()'
schema()
dbo
```

If you set a schema with `--src.schema`, or with the source's `schema` field, `schema` returns that
one.

```shell
# Postgres source
$ sq src @sakila/pg12
$ sq --src.schema information_schema 'schema()'
schema()
information_schema

# SQL Server source
$ sq src @sakila/ms19
$ sq --src.schema information_schema 'schema()'
schema()
INFORMATION_SCHEMA
```

On [SQL Server](/docs/drivers/sqlserver#native-sql-and-the-default-schema), this doesn't change the
default schema that native SQL uses.

### `rownum`

`rownum` returns the one-indexed row number of the current row.

```shell
$ sq '.actor | rownum(), .first_name | order_by(.first_name)'
rownum()  first_name
1         ADAM
2         ADAM
3         AL
```

For predictable numbering, use [`order_by`](/docs/query#order_by) with a unique sort key.
To number just the rows in a [range](/docs/query#row-range), sort before the range and
put `rownum()` after it.

```shell
$ sq '.actor | order_by(.actor_id) | .[2:5] | rownum():rn, .actor_id'
rn  actor_id
1   3
2   4
3   5
```

When `rownum()` runs in a [subquery](/docs/query/segment-order#subqueries), an `order_by` in the outer
query sorts the rows after they've been numbered.

Keep these limitations in mind when numbering rows.

- On MySQL and MariaDB, rows can be numbered before they're sorted, for example in a query with a
  join or `group_by` ([#1631](https://github.com/neilotoole/sq/issues/1631)). If the order matters,
  use the database's `row_number()` function with [`sq sql`](/docs/cmd/sql). It needs MySQL 8.0 or
  MariaDB 10.2:

  ```shell
  $ sq sql 'SELECT row_number() OVER (ORDER BY actor_id) AS rn, first_name FROM actor ORDER BY rn LIMIT 2'
  rn  first_name
  1   PENELOPE
  2   NICK
  ```

- A sort expression such as `_random()` can run twice and give different values
  for numbering and display ([#1756](https://github.com/neilotoole/sq/issues/1756)).

For zero-based row numbers, subtract 1 from `rownum()`.

```shell
$ sq '.actor | rownum()-1, .first_name | order_by(.first_name)'
rownum()-1  first_name
0           ADAM
1           ADAM
2           AL
```

You can also give the result a column alias.

```shell
$ sq '.actor | rownum()-1:index, .first_name | order_by(.first_name)'
index  first_name
0       ADAM
1       ADAM
2       AL
```

## Proprietary functions

To call a database-specific function, prefix its name with an underscore. `sq` passes the function
through to the database. For a Cassandra source, that's SQLite. To call a CQL function, use
[`sq sql`](/docs/cmd/sql).

Each driver tells `sq` which functions aggregate rows or read a window. For example, the SQLite
driver recognizes `_group_concat` as an aggregate. In this query, `sq` selects the first three
actors in a subquery before concatenating their names:

```shell
$ sq '.actor | order_by(.actor_id) | .[0:3] | _group_concat(.first_name):names'
names
PENELOPE,NICK,ED
```

`sq` treats unrecognized functions as scalars. If the driver doesn't recognize
an aggregate, the database can apply the range to the aggregate result. In
that case, use [`sq sql`](/docs/cmd/sql) with the range in a subquery.

Here are examples of scalar functions on different databases.

```shell
# SQLite "strftime"
$ sq '@sakila/sqlite.payment | _strftime("%m", .payment_date)'

# MySQL "date_format"
$ sq '@sakila/mysql.payment | _date_format(.payment_date, "%m")'

# Postgres "date_trunc"
$ sq '@sakila/postgres.payment | _date_trunc("month", .payment_date)'

# SQL Server "month"
$ sq '@sakila/sqlserver.payment | _month(.payment_date)'
```
