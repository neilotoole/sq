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

These functions work on every database that `sq` supports, and give results that are as alike as
`sq` can make them. This page notes the differences that remain. To call a function that only your
database has, see [Proprietary functions](#proprietary-functions).

## Aggregate functions

An aggregate function calculates one value from many rows. Where possible, `sq` returns the same
type of value on every database:

| Function                                           | Result type        | Notes                                                                       |
| -------------------------------------------------- | ------------------ | --------------------------------------------------------------------------- |
| [`avg`](#avg)                                      | `float`            | An average of intervals is `text`. Databricks has [other exceptions](#avg). |
| [`sum`](#sum)                                      | `decimal`          | How exact it is depends on the database. See [`sum`](#sum).                 |
| [`count`](#count), [`count_unique`](#count_unique) | `int`              |                                                                             |
| [`max`](#max), [`min`](#min)                       | same as the column | `sq` doesn't convert the result.                                            |

{{< alert icon="👉" >}}
`avg` returns a `float` so that the average of a column of integers can have a fractional part.
`sum` returns a `decimal` because a float could lose precision.
{{< /alert >}}

In [JSON](/docs/output/#json) and [YAML](/docs/output/#yaml), a `decimal` is
a quoted string by default, so `sum(.actor_id)` is `"20100"`. That way, a program that
reads the output can't lose digits by treating the value as a float. To get a number without quotes,
use [`--format.decimal=number`](/docs/output/#decimal).

Databases differ most on `avg` and `sum`. To return the same type everywhere, `sq` adds a cast to
the SQL on some databases. On others, it runs the function as is, and converts the value that comes
back. This table shows what `sq` does on each database, and how that affects a sum:

| Driver                                   | `avg`                               | `sum`                                     | How exact the sum is                                                                                            |
| ---------------------------------------- | ----------------------------------- | ----------------------------------------- | --------------------------------------------------------------------------------------------------------------- |
| [`postgres`](/docs/drivers/postgres)     | cast result to `DOUBLE PRECISION`   | cast result to `NUMERIC`                  | Exact.                                                                                                          |
| [`mysql`](/docs/drivers/mysql)           | cast result to `DOUBLE`             | cast result to `DECIMAL(65, 30)`          | Exact, to 30 decimal places.                                                                                    |
| [`sqlite3`](/docs/drivers/sqlite)        | no cast; already a float            | no cast; `sq` converts the value          | Integers are exact. SQLite adds other numbers as floats, so the sum can be slightly off.                        |
| [`rqlite`](/docs/drivers/rqlite)         | no cast; already a float            | no cast; `sq` converts the value          | The same as `sqlite3`, but an integer sum above 2^53 can also be slightly off.                                  |
| [`sqlserver`](/docs/drivers/sqlserver)   | cast each value to `FLOAT`          | cast each value to `DECIMAL(38, 6)`       | Each value is rounded to 6 decimal places before it's added.                                                    |
| [`clickhouse`](/docs/drivers/clickhouse) | no cast; already a float            | cast result to `Nullable(Decimal(38, 6))` | Cut off after 6 decimal places, not rounded. Fails if the sum has more than 32 digits before the decimal point. |
| [`oracle`](/docs/drivers/oracle)         | cast result to `BINARY_DOUBLE`      | cast result to `NUMBER(38, 6)`            | Rounded to 6 decimal places. Fails if the sum has more than 32 digits before the decimal point.                 |
| [`duckdb`](/docs/drivers/duckdb)         | no cast; already a float            | no cast; `sq` converts the value          | Integers and decimals are exact. A sum of a `DOUBLE` column can be slightly off.                                |
| [`databricks`](/docs/drivers/databricks) | cast a `DECIMAL` result to `DOUBLE` | cast result to `DECIMAL(38, 6)`           | Rounded to 6 decimal places. Fails if the sum has more than 32 digits before the decimal point.                 |
| [`bigquery`](/docs/drivers/bigquery)     | cast result to `FLOAT64`            | cast result to `BIGNUMERIC`               | Integers and decimals are exact.                                                                                |
| [`cassandra`](/docs/drivers/cassandra)   | no cast; already a float            | no cast; `sq` converts the value          | The same as `sqlite3`, because `sq` uses SQLite for the calculation.                                            |

{{< alert icon="⚠️" >}}
The types that `avg` and `sum` return may change in a future version. The proposals are in
[#845](https://github.com/neilotoole/sq/discussions/845). They include a config option for the type,
functions such as `int(x)` and `decimal(x)` to convert a value, and making division (`/`) work the
same on every database.
{{< /alert >}}

### `avg`

`avg` returns the average of all non-null values of the column.

```shell
$ sq '.actor | avg(.actor_id)'
avg(.actor_id)
100.5
```

The average of a column of numbers is a `float`, which holds about 15 to 17 significant digits. The
average of a column of intervals is `text`.

On Databricks, the average of a `DECIMAL` column is a `float` only if you select the average by
itself. If you use it in an expression, such as `avg(.amount) + 1`, the result has the type that
Databricks gives it. To get the average as a decimal, use Databricks' own function, `_avg(.amount)`.

{{< alert icon="👉" >}}
In SQL Server's own SQL, the average of a column of integers is an integer, so the average of `1` to
`200` is `100`. `sq` converts each value to a float first, so `avg` returns `100.5`.
{{< /alert >}}

### `count`

Without an argument, `count` returns the number of rows.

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

With a column as its argument, `count` returns the number of rows in which that column isn't null.
With [`group_by`](/docs/query#group_by), it does so for each group.

```shell
# Count the rows that have a first name
$ sq '.actor | count(.first_name)'
```

You can also supply an alias:

```shell
$ sq '.actor | count:quantity'
quantity
200
```

With parentheses, `count` and `count_unique` can also be used in an expression. The bare
`count` can't.

```shell
$ sq '.actor | .first_name, count | group_by(.first_name) | having(count(.actor_id) > 3)'
```

### `count_unique`

`count_unique` returns the number of different values in a column, ignoring nulls. It takes exactly
one column.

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

`max` returns the largest value in the column, ignoring nulls.

```shell
$ sq '.payment | max(.amount)'
max(.amount)
11.99
```

### `min`

`min` returns the smallest value in the column, ignoring nulls.

```shell
$ sq '.payment | min(.amount)'
min(.amount)
0
```

### `sum`

`sum` adds up the values in the column, ignoring nulls. If there are no rows, the result is null.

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
| SQL Server                        | Each value is rounded to 6 decimal places before it's added. Fails if the sum has more than 32 digits before the decimal point. |

A sum of a floating-point column can be slightly off on any database. For how `sq` converts the
result on each database, see [Aggregate functions](#aggregate-functions).

## String functions

These functions test a column against a string and return a boolean, so they're typically used
inside [`where`](/docs/query#filter-results-where).

On Oracle versions before 23ai, they work only as a condition, in `where`, `having` or a join. You
can't select the result, or compare it with `true` or `false`.

| Case-sensitive              | Case-insensitive              | True when                                   |
| --------------------------- | ----------------------------- | ------------------------------------------- |
| [`contains`](#contains)     | [`icontains`](#icontains)     | The column contains the text                |
| [`startswith`](#startswith) | [`istartswith`](#istartswith) | The column starts with the text             |
| [`endswith`](#endswith)     | [`iendswith`](#iendswith)     | The column ends with the text               |
| [`like`](#like)             | [`ilike`](#ilike)             | The column matches a pattern with wildcards |

The first three rows look for the exact text you give. `sq` escapes any `%`, `_` or other wildcard
in it. An empty string matches every row where the column isn't null.

Give the text or the pattern as a quoted string, or as a
[variable](/docs/query#predefined-variables). With a variable, you don't need to escape a quote or a
backslash for `sq`:

```shell
$ sq --arg text ANG '.actor | where(contains(.first_name, $text)) | .first_name, .last_name'
first_name  last_name
ANGELA      HUDSON
ANGELINA    ASTAIRE
ANGELA      WITHERSPOON
```

The variable must be a string. A number, a boolean or null from `--argjson` is an error.

The column should hold text. On Postgres, DuckDB, ClickHouse and SQL Server, a number, date or boolean
column is an error. SQLite, rqlite, MySQL, MariaDB and Oracle convert the value to text, but not all in
the same way: `0.99` is `.99` on Oracle, so `startswith(.rental_rate, "0.")` doesn't match it. To match
the text of another type of column, use [`sq sql`](/docs/cmd/sql) with a `CAST`.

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
  `like(.col, "50\\%")` matches the text `50%`. In a variable, use one, as in `--arg p '50\%'`.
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

- **SQLite, rqlite and Cassandra** ignore case only for the letters A to Z, so `é` doesn't match
  `É`. `like` is case-insensitive there, the same as `ilike`.
- **ClickHouse** also ignores case only for A to Z, except in `ilike`.
- **MySQL and MariaDB** can ignore accents too in the case-insensitive functions, so that `e`
  matches `é`. That depends on the collation.
- **Oracle** matches without regard to case if the session sets `NLS_COMP=LINGUISTIC` with a
  case-insensitive `NLS_SORT`. That isn't the default.

## Other functions

### `catalog`

`catalog` returns the name of the [catalog](/docs/concepts#schema--catalog) that the query uses. See
also [`schema`](#schema).

```shell
# Postgres source
$ sq 'catalog()'
catalog()
sakila
```

If you set a catalog with `--src.schema catalog.schema`, `catalog` returns that one.

```shell
# Use a different catalog and schema
$ sq --src.schema postgres.information_schema 'catalog(), schema()'
catalog()  schema()
postgres   information_schema
```

Not every database lets you choose a catalog. The
[driver comparison](/docs/drivers#schema-and-catalog) shows which ones do. Some databases don't
have catalogs, so `catalog` returns a fixed name:

- On MySQL, it returns `def`, the catalog name that MySQL lists for every schema in
  `INFORMATION_SCHEMA.SCHEMATA`.
- On SQLite and rqlite, it returns `default`.

### `schema`

`schema` returns the name of the [schema](/docs/concepts#schema--catalog) that the query uses. See
also [`catalog`](#catalog).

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

`rownum` returns the number of each row in the result, starting from 1.

```shell
$ sq '.actor | rownum(), .first_name | order_by(.first_name)'
rownum()  first_name
1         ADAM
2         ADAM
3         AL
```

To get the same numbers each time, use [`order_by`](/docs/query#order_by) with columns that no two
rows share, such as an ID.
To number just the rows in a [range](/docs/query#row-range), sort before the range and
put `rownum()` after it.

```shell
$ sq '.actor | order_by(.actor_id) | .[2:5] | rownum():rn, .actor_id'
rn  actor_id
1   3
2   4
3   5
```

If `unique` or a range comes after `rownum()`, an `order_by` after that sorts rows that already have
their numbers. It doesn't number them again.

`rownum()` has these limitations:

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

To number the rows from 0, subtract 1 from `rownum()`.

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
through to the database. For example:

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

A database's own aggregate functions work too. In this query, SQLite's `_group_concat` joins the
names of the first three actors:

```shell
$ sq '.actor | order_by(.actor_id) | .[0:3] | _group_concat(.first_name):names'
names
PENELOPE,NICK,ED
```

`sq` has a list of each database's aggregate functions. If a function isn't on the list, `sq`
doesn't know that it's an aggregate, and a row range before it can be applied too late: the function
reads the whole table, not just the range. If that happens, write the query in SQL with [`sq
sql`](/docs/cmd/sql), and put the range in a subquery.

On a Cassandra source, these are SQLite functions, because `sq` uses SQLite for the parts of a query
that CQL can't do. To call a CQL function, use [`sq sql`](/docs/cmd/sql).
