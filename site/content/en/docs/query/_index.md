---
title: Query Guide
description: Guide to sq's query language
lead: ""
draft: false
images: []
weight: 1210
toc: true
tocEndLevel: 4
url: /docs/query
sidebar_skip: true
docs_navigation: true
card_list: false
section_nav: true
section_nav_index: Query Guide
---

`sq` implements a [jq](https://jqlang.github.io/jq/)-style query language, formally
known as [`SLQ`](https://github.com/neilotoole/sq/tree/master/grammar).

Behind the scenes, nearly all `sq` queries execute against a SQL database. This is true even for
[document sources](/docs/source#document-source) such as [CSV](/docs/drivers/csv)
or [XLSX](/docs/drivers/xlsx). For those document
sources, `sq` loads the source data into an [ingest database](/docs/source#ingest),
and executes the query against that database.

{{< alert icon="👉" >}}
You can always bypass `sq`'s query language
and execute database-native SQL queries using the [`sq sql`](/docs/cmd/sql) command.
{{< /alert >}}

{{< alert icon="👉" >}}
The `sq` query command has many flags. See the [`sq`](/docs/cmd/sq) command reference
for details.
{{< /alert >}}

## Fundamentals

Let's take a look at a query that shows the main elements.

```shell
$ sq '@sakila_pg | .actor | where(.actor_id < 10) | .first_name, .last_name | .[0:3]'
first_name  last_name
PENELOPE    GUINESS
NICK        WAHLBERG
ED          CHASE
```

You can probably guess what's going on above. This query has 5 _segments_:

| Handle       | Table    | Filter                  | Column(s)                 | Row Range |
| ------------ | -------- | ----------------------- | ------------------------- | --------- |
| `@sakila_pg` | `.actor` | `where(.actor_id < 10)` | `.first_name, .last_name` | `.[0:3]`  |

Ultimately the SLQ query is translated to a SQL query, which is executed
against the `@sakila_pg` source (which in this example is a [Postgres](/docs/drivers/postgres)
database). The generated SQL query will look something like:

```sql
SELECT "first_name", "last_name" FROM "actor"
WHERE "actor_id" < 10
LIMIT 3 OFFSET 0
```

{{< alert icon="👉" >}}
To see the SQL that `sq` generates for a query, without executing it, add the
[`--render-sql`](/docs/cmd/sq#render-sql) flag.
{{< /alert >}}

[Cassandra](/docs/drivers/cassandra#queries) doesn't use SQL. `sq` sends it CQL, and runs what CQL
can't do in SQLite. By default, `sq` refuses a query, such as a join, that has to read a whole
table, unless the query returns every row or only counts them.

### Multiline queries and comments

SLQ supports comments in both single-line and multiline queries. Use `#` to add a comment
at the end of a line or on a line of its own.

```shell
sq '@sakila_pg.actor | .[0:2]  # First two actors'
```

For longer queries, you can split the query across multiple lines and annotate individual segments.

```shell
sq '@sakila_pg                  # Select the data source
    | .actor                    # Select the table
    | where(.actor_id < 10)     # Keep actors with IDs below 10
    | .first_name, .last_name   # Select the columns to display
    | .[0:3]                    # Return the first three rows'
```

Leave a space or tab before an inline comment. A `#` inside a string literal or quoted identifier
is treated as ordinary text.

## Shorthand

For a single-table query, you can concatenate the handle and table name.
In this example, we list all the rows of the `actor` table.

```shell
# Longhand
$ sq '@sakila_pg | .actor'

# Shorthand
$ sq '@sakila_pg.actor'
```

If the query only has a single segment and doesn't contain any shell delimiters
or control chars, you can omit the quotes:

```shell
$ sq @sakila_pg.actor
```

If the query is against the [active source](/docs/cmd/src), then you don't even
need to specify the handle.

```shell
$ sq .actor
```

{{< alert icon="👉" >}}
You can override the [active source](/docs/source#active-source)
for the current query using the [`--src`](/docs/source#source-override) flag, or override the source's
[catalog and/or schema](/docs/concepts#schema--catalog) using [`--src.schema`](/docs/source#source-override),
or even combine the two.

```shell
# Query @sakila_pg instead of the active source.
$ sq --src @sakila_pg '.actor'

# Query using the "public" schema of the active source's current catalog.
$ sq --src.schema public '.actor'

# Query using the "public" schema of the active source's "inventory" catalog.
$ sq --src.schema inventory.public '.products'

# Query using the "public" schema of @sakila_pg's "inventory" catalog.
$ sq --src @sakila_pg --src.schema inventory.public '.products'
```

{{< /alert >}}

## Stdin

Data piped into `sq` becomes a source with the handle `@stdin`. You don't need to
[`sq add`](/docs/cmd/add) it, and it isn't saved to your config. Its tables depend on the format:

| Format                         | Tables                            |
| ------------------------------ | --------------------------------- |
| CSV, TSV, JSON, JSONA or JSONL | One table, `.data`                |
| Excel workbook                 | One table per sheet that has data |
| SQLite or DuckDB database file | The database's own tables         |

```shell
$ cat actor.csv | sq '@stdin.data | .first_name, .last_name | .[0:3]'
first_name  last_name
PENELOPE    GUINESS
NICK        WAHLBERG
ED          CHASE
```

While data is piped in, `@stdin` is the [active source](/docs/source#active-source),
so you can leave off the handle:

```shell
$ cat actor.csv | sq '.data | .first_name, .last_name | .[0:3]'
```

Use the `@stdin` handle, as in `@stdin.data`, if you set a different active source with
[`--src`](/docs/source#source-override), or if the leftmost table in a [join](#cross-source-joins)
comes from another source.

Like a query without a handle, [`--src.schema`](/docs/source#source-override) applies to the active
source. So when a SQLite or DuckDB database is piped in, `--src.schema` applies to `@stdin`, unless
you give `--src`, or the query reads another source instead.

`sq` detects the format of the piped data. If it can't, or it gets the format wrong, specify the
driver with `--ingest.driver`. The driver must be one that reads files: a document driver such as
`csv` or `json`, or `sqlite3` or `duckdb`.

For example, `sq` doesn't detect a CSV or TSV file with only one or two columns:

```shell
$ printf 'name,score\nalice,90\nbob,85\n' | sq --ingest.driver csv '.data'
name   score
alice  90
bob    85
```

As with any CSV or TSV data, `sq` can [miss a header row](/docs/detect#header-row), for example when
every column is text. It then names the columns `A`, `B`, and so on. Add `--ingest.header` to use
the first row as the header:

```shell
$ printf 'name,city\nalice,Paris\nbob,Oslo\n' | sq --ingest.driver csv --ingest.header '.data'
name   city
alice  Paris
bob    Oslo
```

## Filter results (`where`)

Use the `where()` mechanism to filter results.

```shell
$ sq '.actor | .first_name, .last_name | where(.first_name == "TOM")'
first_name  last_name
TOM         MCKELLEN
TOM         MIRANDA
```

Ultimately a filter is translated into a SQL `WHERE` clause such as:

```sql
SELECT "first_name", "last_name" FROM "actor" WHERE "first_name" = 'TOM'
```

Use `&&` to require both conditions in a single `where`. Two `where` segments
in one SQL `SELECT` cause an error. See [segment order](#segment-order) for how
`where` interacts with a row range.

{{< alert icon="👉" >}}
For interoperability with jq, you can use the
[`select()`](https://jqlang.github.io/jq/manual/v1.6/#select(boolean_expression))
synonym:

```shell
$ sq '.actor | select(.first_name == "TOM")'
```

For discussion of `where()` vs `select()`, see this [issue](https://github.com/neilotoole/sq/issues/254).
{{< /alert >}}

## Operators

The typical comparison operators are available in expressions:

```shell
$ sq '.actor | where(.actor_id < 3)'
actor_id  first_name  last_name  last_update
1         PENELOPE    GUINESS    2006-02-15T04:34:33Z
2         NICK        WAHLBERG   2006-02-15T04:34:33Z
```

| Operator | Description              |
| -------- | ------------------------ |
| `==`     | Equal to                 |
| `!=`     | Not equal to             |
| `<`      | Less than                |
| `<=`     | Less than or equal to    |
| `>`      | Greater than             |
| `>=`     | Greater than or equal to |

You can use boolean operators (`&&`, `||`) to combine expressions.

```shell
$ sq '.actor | where(.actor_id <= 2 || .actor_id == 105)'
actor_id  first_name  last_name  last_update
1         PENELOPE    GUINESS    2006-02-15T04:34:33Z
2         NICK        WAHLBERG   2006-02-15T04:34:33Z
105       SIDNEY      CROWE      2006-02-15T04:34:33Z
```

There's no "not" operator. Use the opposite comparison instead, such as `!=` for `==`, or `>=` for
`<`. For a [string function](/docs/query/functions#string-functions), compare the result with
`false`, except on [SQL Server](https://github.com/neilotoole/sq/issues/2379):

```shell
# Count the actors whose first name doesn't contain "ANG".
$ sq '.actor | where(contains(.first_name, "ANG") == false) | count'
count
197
```

### Null values

Compare with `null` to find rows where a column has no value, or `!= null` for rows where it has one.
For example, these rentals haven't been returned:

```shell
$ sq '.rental | where(.return_date == null) | .rental_id, .customer_id, .return_date | order_by(.rental_id) | .[0:2]'
rental_id  customer_id  return_date
11496      155          NULL
11541      335          NULL
```

`sq` renders the comparison as SQL `IS NULL` or `IS NOT NULL`.

### Boolean values

For boolean and boolean-like (`bit`, `int`) columns, you can compare using `true` and `false` literals.

```shell
$ sq '.people | where(.is_alive == false)'
name        is_alive
Kubla Khan  false

$ sq '.people | where(.is_alive == true)'
name         is_alive
Kaiser Soze  true
```

### Arithmetic

You can use arithmetic in a filter, or to compute a column:

```shell
$ sq '.actor | where(.actor_id % 100 == 0) | .actor_id, .first_name'
actor_id  first_name
100       SPENCER
200       THORA

$ sq '.film | .title, .rental_rate * 2:double_rate | .[0:2]'
title             double_rate
ACADEMY DINOSAUR  1.98
ACE GOLDFINGER    9.98
```

| Operator | Description                           |
| -------- | ------------------------------------- |
| `+`      | Add                                   |
| `-`      | Subtract                              |
| `*`      | Multiply                              |
| `/`      | Divide                                |
| `%`      | Remainder (not on Oracle or BigQuery) |

Dividing one integer by another depends on the database. For example, `7/2` is `3` on SQLite,
Postgres and SQL Server, but `3.5` on MySQL, ClickHouse and Oracle. To keep the fraction on any of
them, write one of the numbers as a decimal, as in `7/2.0`.

For a remainder on Oracle or BigQuery, call the database's own `mod` function, as in
`_mod(.actor_id, 100)`. See [proprietary functions](/docs/query/functions#proprietary-functions).

### Parentheses

Use parentheses to group expressions.

```shell
$ sq '.actor | where(.actor_id <= 2 || (.actor_id > 100 && .first_name == "GROUCHO"))'
actor_id  first_name  last_name  last_update
1         PENELOPE    GUINESS    2006-02-15T04:34:33Z
2         NICK        WAHLBERG   2006-02-15T04:34:33Z
106       GROUCHO     DUNST      2006-02-15T04:34:33Z
172       GROUCHO     WILLIAMS   2006-02-15T04:34:33Z
```

## Grouping and sorting

These constructs shape the result set after filtering. Like
[`where`](#filter-results-where), each maps to a SQL clause: `group_by` and
`having` to `GROUP BY` / `HAVING`, `order_by` to `ORDER BY`, and `unique` to
`DISTINCT`.

### `group_by`

Use `group_by` to [group](https://en.wikipedia.org/wiki/Group_by_(SQL)) results.

```shell
$ sq '.payment | .customer_id, sum(.amount) | group_by(.customer_id)'
```

This translates into:

```sql
SELECT "customer_id", sum("amount") AS "sum(.amount)" FROM "payment" GROUP BY "customer_id"
```

You can use multiple terms in `group_by`:

```shell
$ sq '.payment | .customer_id, .staff_id, sum(.amount) | group_by(.customer_id, .staff_id)'
```

You can also use functions inside `group_by`. For example, to group the payment
amount by month:

```shell
$ sq '.payment | _strftime("%Y/%m", .payment_date), sum(.amount) | group_by(_strftime("%Y/%m", .payment_date))'
strftime("%Y/%m",.payment_date)  sum(.amount)
2005/05                         4824.43
2005/06                         9631.880000000001
```

That translates into:

```sql
SELECT strftime('%Y/%m', "payment_date") AS "strftime(""%Y/%m"",.payment_date)",
       sum("amount") AS "sum(.amount)" FROM "payment"
GROUP BY strftime('%Y/%m', "payment_date")
```

In practice, you probably want to use [column aliases](#column-aliases):

```shell
$ sq '.payment | _strftime("%Y/%m", .payment_date):month, sum(.amount):amount | group_by(.month)'
month    amount
2005/05  4824.43
2005/06  9631.880000000001
```

{{< alert icon="👉" >}}
Note the `_strftime` function in the example above, and in particular note the
leading underscore. That function is
[proprietary](/docs/query/functions#proprietary-functions)
to [SQLite](https://www.sqlite.org/lang_datefunc.html): it won't work with Postgres,
MySQL etc. `sq` passes functions through
to the backend, and some of those functions won't be portable to other data sources.

TLDR: Use [proprietary functions](/docs/query/functions#proprietary-functions) with caution.
{{< /alert >}}

{{< alert icon="👉" >}}
You can also use the `gb` synonym for brevity.

```shell
$ sq '.payment | .customer_id, sum(.amount) | gb(.customer_id)'
```

{{< /alert >}}

### `having`

Use `having` to filter results after grouping. It must always be preceded
by [`group_by`](#group_by).

```shell
$ sq '.payment
    | .customer_id, sum(.amount)
    | group_by(.customer_id)                            # Total by customer
    | having(sum(.amount) > 180 && sum(.amount) < 195)  # Filter the totals
    | order_by(.customer_id)'
customer_id  sum(.amount)
137          194.61
178          194.61
459          186.62
```

That renders to something like:

```sql
SELECT "customer_id", sum("amount") AS "sum(.amount)" FROM "payment"
GROUP BY "customer_id" HAVING sum("amount") > 180 AND sum("amount") < 195
ORDER BY "customer_id"
```

<span id="oracle-before-23ai"></span>On Oracle before 23ai, `group_by` and `having`
[can't use a column alias](/docs/drivers/oracle#column-aliases-before-23ai).

### `order_by`

Use `order_by` to sort results.

```shell
$ sq '.actor | order_by(.first_name)'
actor_id  first_name  last_name  last_update
71        ADAM        GRANT      2006-02-15T04:34:33Z
132       ADAM        HOPPER     2006-02-15T04:34:33Z
```

This translates to:

```sql
SELECT * FROM "actor" ORDER BY "first_name"
```

Change the sort order by appending `+` (ascending) or `-` (descending)
to the column selector:

```shell
$ sq '.actor | order_by(.first_name+, .last_name-)'
actor_id  first_name  last_name  last_update
132       ADAM        HOPPER     2006-02-15T04:34:33Z
71        ADAM        GRANT      2006-02-15T04:34:33Z
```

That query becomes:

```sql
SELECT * FROM "actor" ORDER BY "first_name" ASC, "last_name" DESC
```

{{< alert icon="👉" >}}
For interoperability with jq, you can use the
[`sort_by`](https://jqlang.github.io/jq/manual/v1.6/#sort,sort_by(path_expression))
synonym:

```shell
$ sq '.actor | sort_by(.first_name)'
```

And there's also the `ob` synonym for brevity:

```shell
$ sq '.actor | ob(.first_name)'
```

{{< /alert >}}

### `unique`

`unique` removes duplicate rows. When you select several columns, the combination of
their values determines whether two rows are duplicates.

```shell
# Return only unique first names
$ sq '.actor | .first_name | unique'
```

`unique` maps to the SQL `DISTINCT` keyword:

```sql
SELECT DISTINCT "first_name" FROM "actor"
```

Use `unique | count` to count the distinct rows. See [segment order](#segment-order).

{{< alert icon="👉" >}}
You can also use the `uniq` synonym:

```shell
$ sq '.actor | .first_name | uniq'
```

{{< /alert >}}

## Row range

The row range `.[start:end]` includes `start` and stops just before `end`. Row
indexes start at zero. Use [`order_by`](#order_by) with a unique sort key before
the range to make the choice of rows predictable.

```shell
$ sq '.actor | order_by(.actor_id) | .[3]'      # Fourth row
$ sq '.actor | order_by(.actor_id) | .[0:3]'    # First three rows
$ sq '.actor | order_by(.actor_id) | .[:3]'     # Same as .[0:3]
$ sq '.actor | order_by(.actor_id) | .[100:]'   # Skip the first 100 rows
```

For example, `.actor | order_by(.actor_id) | .[2:5]` skips two rows and takes
three. On SQLite, `sq` renders this SQL.

```sql
SELECT * FROM "actor" ORDER BY "actor_id" LIMIT 3 OFFSET 2
```

To filter or count just those three rows, put `where` or `count` after the range.
See [segment order](#segment-order).

## Column aliases

You can give an alias to a column expression using `.name:alias`.
For example:

```shell
$ sq '.actor | .first_name:given_name, .last_name:family_name'
given_name   family_name
PENELOPE     GUINESS
NICK         WAHLBERG
```

On the backend, `sq` uses the SQL `column AS alias` construct. The query
above would be rendered into SQL like this:

```sql
SELECT "first_name" AS "given_name", "last_name" AS "family_name" FROM "actor"
```

The alias must be written right after the column, with no whitespace around the colon:

```shell
$ sq '.actor | .first_name :given_name'
sq: syntax error at line 1, col 22: unexpected whitespace before ':'

  .actor | .first_name :given_name
                       ~
```

This works for any type of column expression, including functions.

```shell
$ sq '.actor | count():quantity'
quantity
200
```

If your table has [spaces in column names](#whitespace-names), you can give the
columns shorter names.

```shell
$ sq '.actor | ."first name":first_name, ."last name":last_name'
first_name  last_name
PENELOPE    GUINESS
NICK        WAHLBERG
```

But note that the alias itself can contain whitespace if desired. Simply
enclose the alias in double quotes.

```shell
$ sq '.actor | .first_name:"First Name"'
First Name
PENELOPE
NICK
```

An SLQ keyword, such as `count`, `sum` or `where`, works as a bare alias, as in
`sum(.amount):sum`.
An [argument](#predefined-variables) reference such as `$x` can't be used as
an alias, however.

## Whitespace names

If a table or column name has whitespace, surround the name in quotes.

```shell
$ sq '.actor | ."first name", ."last name"'
$ sq '."film actor" | .actor_id'
```

## Select literal

You can select a literal as a column value:

```shell
# Postgres source
$ sq '.actor | .first_name, "X", .last_name'
first_name  X  last_name
PENELOPE    X  GUINESS
NICK        X  WAHLBERG
```

You may want to alias the literal column:

```shell
$ sq '.actor | .first_name, "X":middle_name, .last_name'
first_name  middle_name  last_name
PENELOPE    X            GUINESS
NICK        X            WAHLBERG
```

## Select expression

In addition to literals, you can also select expressions. If the
expression does not refer to any column or table, you can omit
the table selector, and use `sq` as a calculator.

```shell
$ sq 1+2
1+2
3
```

{{< alert icon="👉" >}}
If the query doesn't reference a handle (such as `@sakila_pg`), the
[active source](/docs/cmd/src) is used. If there's no active source,
such as immediately after a new install, `sq` falls back to using
a temporary DB, typically SQLite.
{{< /alert >}}

Calculator mode is probably better with `--no-header` (`-H`).

```shell
$ sq -H 1 + 2 + 3
6
```

Use parentheses to group expressions.

```shell
$ sq '(1+2)*3'
(1+2)*3
9
```

You can alias an expression if desired.

```shell
$ sq '((1+2)*3):answer'
answer
9
```

## Predefined variables

The `--arg` flag passes a value to `sq` as a predefined variable. If you
run `sq` with `--arg foo bar`, then `$foo` is available in the query and
has the value `bar`. Note that the value will be treated as a string,
so `--arg foo 123` will bind `$foo` to `"123"`.

```shell
$ sq --arg first TOM '.actor | where(.first_name == $first)'
actor_id  first_name  last_name  last_update
38        TOM         MCKELLEN   2006-02-15T04:34:33Z
42        TOM         MIRANDA    2006-02-15T04:34:33Z
```

This is particularly useful when dealing with values that contain
whitespace, shell tokens, long strings, etc..

```shell
# Value containing single-quote
$ sq --arg last "O'Toole" '.actor | where(.last_name == $last)'

# Value containing double-quote
sq --arg first 'Elvis "The King"' '.actor | where(.first_name == $first)'
```

It's common to combine `sq --arg` with shell variables:

```shell
$ LAST_NAME=MIRANDA
$ sq --arg last "$LAST_NAME" '.actor | where(.last_name == $last)'
actor_id  first_name  last_name  last_update
42        TOM         MIRANDA    2006-02-15T04:34:33Z
```

Note that you can supply multiple variables:

```shell
$ sq --arg first TOM --arg last MIRANDA '.actor | where(.first_name == $first && .last_name == $last)'
actor_id  first_name  last_name  last_update
42        TOM         MIRANDA    2006-02-15T04:34:33Z
```

## Joins

Use the `join` construct to [join](https://en.wikipedia.org/wiki/Join_(SQL))
two or more tables. You can join tables in a
single data source, or across data sources. That is, you can join a Postgres table
and a CSV file, or an Excel worksheet and a JSON file, etc.

Given our Sakila dataset, let's say we want to get the names of the films
that each actor appears in. The relevant tables here are `actor`, `film_actor`,
and `film`.

In SQL, the join would look like:

```sql
SELECT first_name, last_name, title
FROM actor a
    INNER JOIN film_actor fa ON a.actor_id = fa.actor_id
    INNER JOIN film f ON fa.film_id = f.film_id
```

The most terse `sq` query to express this is:

```shell
$ sq '.actor | join(.film_actor, .actor_id) | join(.film, .film_id) | .first_name, .last_name, .title | .[0:3]'
first_name  last_name  title
PENELOPE    GUINESS    ACADEMY DINOSAUR
PENELOPE    GUINESS    ANACONDA CONFESSIONS
PENELOPE    GUINESS    ANGELS LIFE
```

The general form of a join is:

```shell
join_type(.table, predicate_expression)
```

### Join types

The usual SQL join types are supported, except `NATURAL JOIN`[^1]. Each join
type has a short form and a synonym, e.g. `fojoin` and `full_outer_join`. You can use
either form in your query.

| Join type | Synonym            | SQL                | Notes                                                              |
| --------- | ------------------ | ------------------ | ------------------------------------------------------------------ |
| `join`    | `inner_join`       | `INNER JOIN`       | <small>A plain SQL `JOIN` is actually an `INNER JOIN`</small>      |
| `ljoin`   | `left_join`        | `LEFT JOIN`        |                                                                    |
| `lojoin`  | `left_outer_join`  | `LEFT OUTER JOIN`  |                                                                    |
| `rjoin`   | `right_join`       | `RIGHT JOIN`       |                                                                    |
| `rojoin`  | `right_outer_join` | `RIGHT OUTER JOIN` |                                                                    |
| `fojoin`  | `full_outer_join`  | `FULL OUTER JOIN`  | <small>Not supported in [MySQL](/docs/drivers/mysql)</small>       |
| `xjoin`   | `cross_join`       | `CROSS JOIN`       | <small>Doesn't take a predicate, e.g. `xjoin(.film_actor)`</small> |

[^1]: `NATURAL JOIN` is not implemented, for several reasons. It's not universally
    supported (e.g. [SQL Server](/docs/drivers/sqlserver)). It's considered an [anti-pattern](https://stackoverflow.com/a/6039758) by some.
    And in testing, it doesn't always work consistently from one DB to the other, leading to user surprise.
    That said, it's possible this decision will be reconsidered based on [user feedback](https://github.com/neilotoole/sq/issues/new/choose).

### Join predicate

The join predicate is an expression that renders to the SQL `JOIN ... ON x` term.

Let's take our terse example from above.

```shell
$ sq '.actor | join(.film_actor, .actor_id) | join(.film, .film_id) | .first_name, .last_name, .title'
```

The most explicit form of that query would be (linebreaks added for legibility):

```shell
$ sq '.actor
| join(.film_actor, .actor.actor_id == .film_actor.actor_id)
| join(.film, .film_actor.film_id == .film.film_id)
| .actor.first_name, .actor.last_name, .film.title'
```

The query above is obviously needlessly verbose.

### Table aliases

We can use _table aliases_ to make the query more legible:

```shell
$ sq '.actor:a
| join(.film_actor:fa, .a.actor_id == .fa.actor_id)
| join(.film:f, .fa.film_id == .f.film_id)
| .a.first_name, .a.last_name, .f.title'
```

Table aliases work like [column aliases](#column-aliases).

Aliases also serve to disambiguate
[cross-source joins](#cross-source-joins) where participants happen
to share a table name; see
[Same-name tables across sources](#same-name-tables-across-sources)
below.

Note that table aliases aren't
restricted to join scenarios. You can generally use them anywhere you reference a table,
although it's often somewhat pointless:

```shell
# No table alias
$ sq '.actor | .first_name, .last_name'

# With table alias
$ sq '.actor:a | .a.first_name, .a.last_name'
```

### Unary join predicate

In the common case where tables are joined on equality of
identically-named columns, you can simply specify the column name.

```shell
# Explicit column equality predicate
$ sq '.actor | join(.film_actor, .actor.actor_id == .film_actor.actor_id)'

# Much better!
$ sq '.actor | join(.film_actor, .actor_id)'
```

This form is logically equivalent to SQL's `USING(col)` mechanism, although
`sq` chooses to render it using the explicit equality comparison `ON tbl1.col = tbl2.col`.

### Multiple join predicates

The join predicate is an expression, and can feature an arbitrary number
of terms. For example:

```shell
$ sq '.tbl1 | join(.tbl2, .tbl1.col1 == .tbl2.col1 && .tbl1.col2 != .tbl2.col2)'
```

This would render to:

```sql
SELECT * FROM "tbl1" INNER JOIN "tbl2"
    ON "tbl1"."col1" = "tbl2"."col1"
    AND "tbl1"."col2" != "tbl2"."col2"
```

Like any `sq` expression, you can add parentheses if desired.

```shell
$ sq '.tbl1 | join(.tbl2, (.tbl1.col1 == .tbl2.col1) && (.tbl1.col2 != .tbl2.col2))'
```

### No join predicate

`CROSS JOIN` is the odd man out, in that it doesn't take a predicate.

```shell
$ sq '.film:f | xjoin(.language:l) | .f.title, .l.name'
```

### Cross-source joins

<span id="join"></span>`sq` can join across two or more data sources. Given three sources:

- `@sakila/pg12` (Postgres)
- `@sakila/my8` (MySQL)
- `@sakila/ms17` (Microsoft SQL Server)

You can join them as follows:

```shell
$ sq '@sakila/pg12.actor
| join(@sakila/my8.film_actor, .actor_id)
| join(@sakila/ms17.film, .film_id)
| .first_name, .last_name, .title'
```

If there's an active source (`@sakila/pg12` in this example),
you don't need to qualify the left (first) table:

```shell
$ sq '.actor
| join(@sakila/my8.film_actor, .actor_id)
| join(@sakila/ms17.film, .film_id)
| .first_name, .last_name, .title'
```

If the handle is omitted from any join table reference, the table's
source is assumed to be that of the leftmost table.

```shell
$ sq '@sakila/pg12.actor
| join(@sakila/my8.film_actor, .actor_id)
| join(.film, .film_id)
| .first_name, .last_name, .title'
```

In the example above, the `.film` table's source is taken
to be the same as the `@sakila/pg12.actor`
table's source, i.e. `@sakila/pg12`.

With `@sakila/pg12` as the active source, this query is equivalent to the above:

```shell
$ sq '.actor
| join(@sakila/my8.film_actor, .actor_id)
| join(.film, .film_id)
| .first_name, .last_name, .title'
```

[Piped data](#stdin) can take part in a join too. Here a CSV file on stdin is
joined with a table in `@sakila/pg12`:

```shell
$ cat actor.csv | sq '@stdin.data
    | join(@sakila/pg12.film_actor, .actor_id)  # Match CSV actors to films
    | order_by(.data.actor_id, .film_id)        # Sort by the CSV actor ID
    | .first_name, .last_name, .film_id
    | .[0:3]'
first_name  last_name  film_id
PENELOPE    GUINESS    1
PENELOPE    GUINESS    23
PENELOPE    GUINESS    25
```

{{< alert icon="👉" >}}
How do cross-source joins work?

The implementation is very basic (and could be dramatically enhanced).
Given a two-source join:

1. `sq` copies the full contents of the left table to the [join DB](/docs/concepts#join-db).
2. `sq` copies the full contents of the right table to the join DB.
3. `sq` executes the query against the join DB.

Given that this naive implementation performs a full copy of both tables, cross-source joins
are only suitable for smaller datasets.

From a [Cassandra](/docs/drivers/cassandra#full-table-scans) table, `sq` copies only the rows and
columns that the query needs.
{{< /alert >}}

#### Same-name tables across sources

When two sources contribute tables with the same name, the join DB
can only hold one table by that name. `sq` resolves this automatically:
the first occurrence keeps its bare name, and subsequent ones get a
numeric-suffixed alias (`actor`, `actor_2`, `actor_3`, ...).

```shell
$ sq '@src1.actor | join(@src2.actor, .actor_id) | .actor.first_name'
```

`sq` runs this SQL in the join DB:

```sql
SELECT "actor"."first_name"
FROM "actor"
INNER JOIN "actor_2" ON "actor"."actor_id" = "actor_2"."actor_id"
```

Both tables have a `first_name` column, so the query has to say which one it means. Here, `.actor`
is the table from `@src1`. See [ambiguous columns](#ambiguous-columns).

The same applies when both names differ only in case. `sq` treats
`Actor` and `actor` as colliding because the join DB (SQLite) compares
identifier names case-insensitively even when double-quoted.

If you have already given each participant a distinct
[table alias](#table-aliases), that wins and no rename happens:

```shell
$ sq '@src1.actor:a | join(@src2.actor:b, .a.actor_id == .b.actor_id) | .a.first_name'
```

But two participants in the same cross-source join cannot share an
explicit alias. The following is rejected up front:

```shell
$ sq '@src1.actor:x | join(@src2.actor:x, .x.actor_id == .x.actor_id) | .first_name'
sq: cross-source join: duplicate table alias "x"
```

Give them different aliases to fix.

### Ambiguous columns

There are two scenarios where column name ambiguity can cause trouble: in
the query, and in the result set.

Both `actor` and `film_actor` have an `actor_id` column. Selecting `.actor_id`
without naming its table fails. On Postgres, the error looks like this.

```shell
$ sq '.actor | join(.film_actor, .actor_id) | .first_name, .actor_id'
sq: ... ERROR: column reference "actor_id" is ambiguous (SQLSTATE 42702)
```

The solution here is to qualify the `.actor_id` column, using either the
table name, or table alias (if specified).

```shell
# Explicitly specify the column's table
$ sq '.actor | join(.film_actor, .actor_id) | .first_name, .actor.actor_id'

# Same, but using table alias
$ sq '.actor:a | join(.film_actor, .actor_id) | .first_name, .a.actor_id'
```

If you do want the column values from both tables, you can use a column alias:

```shell
$ sq '.actor:a | join(.film_actor:fa, .actor_id)
| .first_name, .a.actor_id:a_actor, .fa.actor_id:fa_actor'
first_name  a_actor  fa_actor
PENELOPE    1        1
```

What happens if you don't use a column alias?

```shell
$ sq '.actor:a | join(.film_actor:fa, .actor_id) | .first_name, .a.actor_id, .fa.actor_id'
first_name  actor_id  actor_id_1
PENELOPE    1         1
```

`sq` automatically renames duplicate column names in the result set. Thus the
second `actor_id` column becomes `actor_id_1`. This is most frequently seen
when executing a `SELECT * FROM tbl1 JOIN tbl2`: note the `actor_id_1` and
`last_update_1` columns.

```shell
$ sq '.actor | join(.film_actor, .actor_id) | .[0:1]'
actor_id  first_name  last_name  last_update           actor_id_1  film_id  last_update_1
1         PENELOPE    GUINESS    2006-02-15T04:34:33Z  1           1        2006-02-15T05:05:03Z
```

The renaming behavior is configurable via the [`result.column.rename`](/docs/config/#resultcolumnrename)
option.

### Join examples

```shell
# INNER JOIN
$ sq '.actor | join(.film_actor, .actor_id)'

# LEFT JOIN
$ sq '.actor | ljoin(.film_actor, .actor_id)'

# LEFT OUTER JOIN
$ sq '.actor | lojoin(.film_actor, .actor_id)'

# RIGHT JOIN
$ sq '.actor | rjoin(.film_actor, .actor_id)'

# RIGHT OUTER JOIN
$ sq '.actor | rojoin(.film_actor, .actor_id)'

# FULL OUTER JOIN
$ sq '.actor | fojoin(.film_actor, .actor_id)'

# CROSS JOIN
$ sq '.actor | xjoin(.film_actor)'
```

## Segment order

Where you put [`unique`](#unique) or a [row range](#row-range) matters. For example, `count` after
`unique` counts the distinct rows, and `where` after a range filters just the rows in that range.

```shell
# Count the distinct first names.
$ sq '.actor | .first_name | unique | count'
count
128
```

```shell
# Take the first five actors, then filter those five.
$ sq '.actor | order_by(.actor_id) | .[0:5] | where(.actor_id > 3)'
actor_id  first_name  last_name     last_update
4         JENNIFER    DAVIS         2006-02-15T04:34:33Z
5         JOHNNY      LOLLOBRIGIDA  2006-02-15T04:34:33Z
```

Other segments follow the order of the SQL clauses. If a query with `unique` or a range gives an
error or a result you don't expect, see [Segment order](/docs/query/segment-order), which covers:

- <span id="subqueries"></span><span id="columns-of-a-subquery"></span>[Subqueries](/docs/query/segment-order#subqueries), and
  [which columns they pass on](/docs/query/segment-order#columns-of-a-subquery)
- <span id="consecutive-column-selections"></span>[Consecutive column selections](/docs/query/segment-order#consecutive-column-selections)
- <span id="joins-after-a-subquery"></span>[Joins after a subquery](/docs/query/segment-order#joins-after-a-subquery)
- <span id="sorting"></span>[Sorting](/docs/query/segment-order#sorting)
- <span id="limitations"></span>[Limitations](/docs/query/segment-order#limitations)

## Functions

These functions work on every database. Each one links to its details, which are grouped into
<span id="aggregate-functions"></span>[aggregate functions](/docs/query/functions#aggregate-functions),
<span id="string-functions"></span>[string functions](/docs/query/functions#string-functions) and
<span id="other-functions"></span>[other functions](/docs/query/functions#other-functions).

| Function                                                                                                   | Result                                                                                                                                                          |
| ---------------------------------------------------------------------------------------------------------- | --------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| <span id="avg"></span>[`avg(.x)`](/docs/query/functions#avg)                                               | Average of the values                                                                                                                                           |
| <span id="count"></span>[`count`](/docs/query/functions#count), [`count(.x)`](/docs/query/functions#count) | Number of rows, or of values that aren't null                                                                                                                   |
| <span id="count_unique"></span>[`count_unique(.x)`](/docs/query/functions#count_unique)                    | Number of distinct values                                                                                                                                       |
| <span id="max"></span>[`max(.x)`](/docs/query/functions#max)                                               | Largest value                                                                                                                                                   |
| <span id="min"></span>[`min(.x)`](/docs/query/functions#min)                                               | Smallest value                                                                                                                                                  |
| <span id="sum"></span>[`sum(.x)`](/docs/query/functions#sum)                                               | Total of the values                                                                                                                                             |
| <span id="contains"></span>[`contains(.x, "text")`](/docs/query/functions#contains)                        | True if the column contains the text                                                                                                                            |
| <span id="icontains"></span>[`icontains(.x, "text")`](/docs/query/functions#icontains)                     | The same, ignoring case                                                                                                                                         |
| <span id="startswith"></span>[`startswith(.x, "text")`](/docs/query/functions#startswith)                  | True if the column starts with the text                                                                                                                         |
| <span id="istartswith"></span>[`istartswith(.x, "text")`](/docs/query/functions#istartswith)               | The same, ignoring case                                                                                                                                         |
| <span id="endswith"></span>[`endswith(.x, "text")`](/docs/query/functions#endswith)                        | True if the column ends with the text                                                                                                                           |
| <span id="iendswith"></span>[`iendswith(.x, "text")`](/docs/query/functions#iendswith)                     | The same, ignoring case                                                                                                                                         |
| <span id="like"></span>[`like(.x, "te%")`](/docs/query/functions#like)                                     | <span id="column-as-pattern"></span>True if the column matches a pattern with wildcards. The pattern can be [a column](/docs/query/functions#column-as-pattern) |
| <span id="ilike"></span>[`ilike(.x, "te%")`](/docs/query/functions#ilike)                                  | The same, ignoring case                                                                                                                                         |
| <span id="catalog"></span>[`catalog()`](/docs/query/functions#catalog)                                     | The default catalog of the connection                                                                                                                           |
| <span id="schema"></span>[`schema()`](/docs/query/functions#schema)                                        | The default schema of the connection                                                                                                                            |
| <span id="rownum"></span>[`rownum()`](/docs/query/functions#rownum)                                        | Row number, starting at 1                                                                                                                                       |

<span id="proprietary-functions"></span>To call a function that's specific to one database, such as SQLite's
`strftime`, prefix its name with an underscore. See [proprietary functions](/docs/query/functions#proprietary-functions).
