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
table.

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
`<`.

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

| Operator | Description                         |
| -------- | ----------------------------------- |
| `+`      | Add                                 |
| `-`      | Subtract                            |
| `*`      | Multiply                            |
| `/`      | Divide                              |
| `%`      | Remainder (not supported on Oracle) |

Dividing one integer by another depends on the database. For example, `7/2` is `3` on SQLite,
Postgres and SQL Server, but `3.5` on MySQL, ClickHouse and Oracle. To keep the fraction on any of
them, write one of the numbers as a decimal, as in `7/2.0`.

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
[proprietary](#proprietary-functions)
to [SQLite](https://www.sqlite.org/lang_datefunc.html): it won't work with Postgres,
MySQL etc. `sq` passes functions through
to the backend, and some of those functions won't be portable to other data sources.

TLDR: Use [proprietary functions](#proprietary-functions) with caution.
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

On Oracle before 23ai, `group_by` and `having`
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
$ sq '.actor | join(.film_actor, .actor_id) | join(.film, .film_id) | .first_name, .last_name, .title'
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

`sq` can join across two or more data sources. Given three sources:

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

Run with `-v` to see a debug log line at the point each synthesized
alias is assigned (handle, original name, and the synthesized name).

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

Where you put [`unique`](#unique) or a [row range](#row-range) matters.
For example, `count` after `unique` counts the distinct rows, and `where` after a
range filters just the rows in that range. Other segments can share a SQL `SELECT`
and follow SQL clause order. See [limitations](#limitations).

{{< alert icon="👉" >}}
This changed in `v0.58.1`, so an existing query can return a different result. In earlier versions,
`.actor | .first_name | unique | count` returned 200, the number of actors. It now returns 128,
the number of distinct first names.
{{< /alert >}}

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

Swap the last two segments, and the query filters the table before it takes five rows:

```shell
$ sq '.actor | order_by(.actor_id) | where(.actor_id > 3) | .[0:5]'
actor_id  first_name  last_name     last_update
4         JENNIFER    DAVIS         2006-02-15T04:34:33Z
5         JOHNNY      LOLLOBRIGIDA  2006-02-15T04:34:33Z
6         BETTE       NICHOLSON     2006-02-15T04:34:33Z
7         GRACE       MOSTEL        2006-02-15T04:34:33Z
8         MATTHEW     JOHANSSON     2006-02-15T04:34:33Z
```

### Subqueries

Within one `SELECT`, SQL filters rows before applying `LIMIT` and counts rows before
applying `DISTINCT`. To count distinct rows or filter a range, `sq` puts the
`DISTINCT` or `LIMIT` in a subquery. On SQLite, the first two examples above render as follows.

```sql
SELECT count(*) AS "count" FROM (SELECT DISTINCT "first_name" FROM "actor") "actor"
```

```sql
SELECT * FROM (SELECT * FROM "actor" ORDER BY "actor_id" LIMIT 5 OFFSET 0) "actor" WHERE "actor"."actor_id" > 3 ORDER BY "actor"."actor_id"
```

When SQL already applies the operations in the right order, they can share a
`SELECT`. For example, SQL can sort and limit distinct rows in one query.

```shell
$ sq '.actor | .first_name | unique | order_by(.first_name-) | .[0:3]'
first_name
ZERO
WOODY
WILLIAM
```

```sql
SELECT DISTINCT "first_name" FROM "actor" ORDER BY "first_name" DESC LIMIT 3 OFFSET 0
```

{{< alert icon="👉" >}}
Add the [`--render-sql`](/docs/cmd/sq#render-sql) flag to see how `sq` renders a query.
{{< /alert >}}

### Columns of a subquery

A segment that reads from a subquery sees only the columns that the subquery selects.
Any other column is an error:

```shell
$ sq '.actor | .first_name | unique | .actor_id'
sq: invalid query: column {.actor_id} isn't selected by the subquery
```

That includes a `where` or an `order_by` after `unique` that reads a column the `unique`
didn't keep:

```shell
$ sq '.payment | .customer_id | unique | where(.amount > 10)'
sq: invalid query: column {.amount} isn't selected by the subquery
```

To filter the payments, write the `where` before the columns:

```shell
$ sq '.payment | where(.amount > 10) | .customer_id | unique | count'
count
107
```

### Consecutive column selections

When one list of columns immediately follows another, the second list usually
replaces the first. For example, `.actor | .first_name | .last_name` returns
last names. A range **between** the lists changes what the second list can read.

```shell
$ sq '.actor | .actor_id | .[0:3] | .last_name'
sq: invalid query: column {.last_name} isn't selected by the subquery
```

When both lists follow a range, the second can read an alias from the first. If the
alias has the same name as a source column, moving the range can change which
values you get. For example, on SQLite and DuckDB these queries select the
same three actors.

```shell
# The last selection reads the alias.
$ sq '.actor | order_by(.actor_id) | .[0:3] | .first_name:last_name | .last_name'
last_name
PENELOPE
NICK
ED

# The last selection replaces the first and reads the original column.
$ sq '.actor | order_by(.actor_id) | .first_name:last_name | .last_name | .[0:3]'
last_name
GUINESS
WAHLBERG
CHASE
```

Prefer a single column list. Here, use `.first_name:last_name` alone for the
first names or `.last_name` alone for the surnames.

In longer chains after a join and a range, even a change in capitalization
can change which alias survives. If an alias disappears and no column matches,
SQLite can [return the name as a string](https://github.com/neilotoole/sq/issues/1385).
See [#1616](https://github.com/neilotoole/sq/issues/1616) and the
[join examples in #1622](https://github.com/neilotoole/sq/issues/1622#issuecomment-7712667696).

### Joins after a subquery

A [join](#joins) that follows `unique` or a row range joins a table to their rows. `sq`
doesn't look up the joined table's columns, so it can't tell which side has a column that's
written without its table. In the segments that share that join's `SELECT`:

- An unqualified input column, such as `.n`, comes from the rows before the join.
- A column of the joined table names its table, or its [table alias](#table-aliases), as
  in `.c.first_name`.

```shell
# The three customers with the most payments, and their names.
$ sq '.payment | .customer_id, count:n | group_by(.customer_id) | order_by(.n-, .customer_id) | .[0:3] | join(.customer:c, .customer_id) | .customer_id, .c.first_name, .n'
customer_id  first_name  n
148          ELEANOR     46
526          KARL        45
144          CLARA       42
```

A column without a table that the rows before the join aren't known to have is an error:

```shell
$ sq '.payment | .customer_id, count:n | group_by(.customer_id) | order_by(.n-, .customer_id) | .[0:3] | join(.customer:c, .customer_id) | .customer_id, .first_name, .n'
sq: invalid query: column {.first_name} doesn't name its table, in a join after unique or a row range
```

If you selected all columns before `unique` or the range, qualify columns from
the left table too. For example, use `.actor.first_name` here.

```shell
$ sq '.actor | where(.actor_id < 3) | unique | join(.film_actor:fa, .actor_id) | .actor.first_name, count:films | group_by(.actor.first_name) | order_by(.actor.first_name)'
first_name  films
NICK        25
PENELOPE    19
```

In an `order_by`, a `group_by` or a `having`, a name without a table can also be an
[alias](#column-aliases) of the join's columns.

A name that could be more than one column is an error. In a `where` that follows the join's columns,
a name is also an error if the rows before the join have a column with that name, and the join's
columns give the name to a different column.

Here, `customer_id` could be the payments' column or the customer's:

```shell
$ sq '.payment | .customer_id, .amount | unique | join(.customer:c, .customer_id) | .c.customer_id, max(.amount):m | group_by(.customer_id)'
sq: invalid query: column {.customer_id} is ambiguous, in a join after unique or a row range
```

Name the table to say which:

```shell
$ sq '.payment | .customer_id, .amount | unique | join(.customer:c, .customer_id) | .c.customer_id, max(.amount):m | group_by(.c.customer_id) | order_by(.m-, .c.customer_id) | .[0:3]'
customer_id  m
13           11.99
116          11.99
195          11.99
```

When a join follows `unique` or a range, select the columns you need from the join
before the next `unique` or range. Otherwise, two columns could share a name.

```shell
$ sq '.actor | .actor_id | unique | join(.film_actor:fa, .actor_id) | unique | count'
sq: invalid query: a join after unique or a row range selects no columns before {unique}
```

```shell
$ sq '.actor | .actor_id | unique | join(.film_actor:fa, .actor_id) | .actor_id, .fa.film_id | unique | count'
count
5462
```

Keep table qualifiers consistent across a range. Here the join selects `.film_id`
without its table, so `sq` can't tell that it came from `film_actor`. Use `.film_id`
in both places or qualify it in both.

```shell
$ sq '.actor | join(.film_actor, .actor_id) | .actor.actor_id, .film_id | .[0:5] | count(.film_actor.film_id)'
sq: invalid query: column {.film_actor.film_id} isn't selected by the subquery
```

```shell
$ sq '.actor | join(.film_actor, .actor_id) | .actor.actor_id, .film_id | .[0:5] | count(.film_id)'
count("film_id")
5
```

### Sorting

A row range takes its rows in the order of the preceding [`order_by`](#order_by).
Later selections can keep that order even if they omit a sort column.

```shell
$ sq '.actor | .first_name, .last_name | unique | order_by(.first_name-, .last_name) | .[0:3] | .last_name'
last_name
CAGE
HOFFMAN
JOLIE
```

Where the row range, or [`rownum`](#rownum), is in a later `SELECT` than the `order_by`, the sort
columns must reach that `SELECT`. A projection followed by a filter can keep the order even when its
result omits a sort column.

If a segment in between stops a sort column from reaching the range, the query reports an error:

```shell
$ sq '.film | .title, .length | unique | order_by(.length) | .title | unique | .[0:3]'
sq: invalid query: the ordering of {order_by(.length)} can't reach the row range {.[0:3]}: a segment between them doesn't select its columns
```

Where the columns read a table's column and give its name to another result column, an
`order_by` written before the columns sorts on the table's column, and one written after
them sorts on the result column:

```shell
$ sq '.actor | order_by(.actor_id) | 1000-.actor_id:actor_id | .[0:3]'
actor_id
999
998
997
```

```shell
$ sq '.actor | 1000-.actor_id:actor_id | order_by(.actor_id) | .[0:3]'
actor_id
800
801
802
```

A name that only the columns define, such as an aggregate's [alias](#column-aliases),
is that result column where the `order_by` and the columns share a `SELECT`, though the
`order_by` is written first:

```shell
$ sq '.payment | order_by(.n-, .customer_id) | .customer_id, count:n | group_by(.customer_id) | .[0:3]'
customer_id  n
148          46
526          45
144          42
```

After `unique` or a range, define all your sort aliases before `order_by`. In the
next query, `order_by` uses `.f` from the first selection. The second selection
reads from a subquery, so its alias `.l` is unavailable to that `order_by`.

```shell
$ sq '.actor | .first_name, .last_name | unique | .first_name:f, .last_name | order_by(.f-, .l) | .f, .last_name:l | .[0:3]'
sq: invalid query: column {.l} isn't selected by the subquery
```

Give the columns both aliases before the `order_by` instead:

```shell
$ sq '.actor | .first_name, .last_name | unique | .first_name:f, .last_name:l | order_by(.f-, .l) | .[0:3]'
f      l
ZERO   CAGE
WOODY  HOFFMAN
WOODY  JOLIE
```

### Limitations

A query without `unique` or a row range renders as one `SELECT`. In that case,
SQL clause order can change the result you might expect from reading left to right.
See [#1622](https://github.com/neilotoole/sq/issues/1622).

- **Filters.** In `.actor | .actor_id+1:actor_id | where(.actor_id > 200) | count`,
  `where` tests the original ID, so the count is zero. To test the computed value,
  write `where(.actor_id + 1 > 200)` before selecting columns. A `where` after
  [`rownum()`](#rownum) in the same `SELECT` also runs before numbering.
- **Outer joins.** In one `SELECT`, a `where` written before a `right_join` or
  `full_outer_join` still filters the joined rows. It can remove unmatched rows.
  A constant such as `1:k` written before the join also applies to rows the join adds.

Queries with `unique` or a row range have additional limitations.

- **Aliases.** A later selection can replace the one that defined an alias.
  See [consecutive column selections](#consecutive-column-selections).
- **Proprietary aggregates.** If the driver doesn't recognize an aggregate,
  it can read the whole table even after a range. See [proprietary functions](#proprietary-functions).
- **SQL Server.** For `unique` followed by a range, sort by a selected column
  first, as in `.actor | .first_name | unique | order_by(.first_name) | .[0:3]`.
  Omitting `order_by` can cause [error 145](https://github.com/neilotoole/sq/issues/1605).
- **Sorting.** If a second `unique` drops a sort key, the rows can come back in
  any order. A later range or `rownum()` that needs the key reports an error.
  See [sorting](#sorting) and [#1619](https://github.com/neilotoole/sq/issues/1619).
- **Cross-source joins.** Put a [cross-source join](#cross-source-joins) before
  any step that requires a subquery.
- **Joined columns.** After `unique` or a range, qualify columns from the joined table.
  After repeated `unique` steps, a filter can also report a column from the left
  table as ambiguous. Try `where(.actor.actor_id > 198)` in place of
  `where(.actor_id > 198)`. See [joins after a subquery](#joins-after-a-subquery).
- **Selecting every column of a join.** After a range over the whole join, only
  the left table's columns can be qualified. For example, this query fails.

  ```shell
  $ sq '.actor | join(.film_actor, .actor_id) | .[0:5] | where(.film_actor.film_id > 20)'
  sq: invalid query: column {.film_actor.film_id} is ambiguous: the subquery selects all columns of a join
  ```

  Select the columns you need before the range.

  ```shell
  $ sq '.actor | join(.film_actor, .actor_id) | .actor.actor_id, .film_id | .[0:5] | where(.film_id > 20)'
  ```

  This also avoids a problem on MySQL, MariaDB and SQL Server. These databases
  reject subqueries with duplicate column names, such as `actor_id` in this join.

## Functions

`sq` ships a small "standard library" of portable functions that behave
(more or less) the same whether the backing DB is Postgres, MySQL, etc. They
are grouped below by purpose. For functions specific to a single backend, see
[proprietary functions](#proprietary-functions).

### Aggregate functions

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
| [`clickhouse`](/docs/drivers/clickhouse) | native (float)                                | cast result to `Nullable(Decimal(38, 6))` | Rounds to 6 fractional places; overflows beyond 32 integer digits.                                                                           |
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

#### `avg`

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

#### `count`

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

#### `count_unique`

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

#### `max`

`max` returns the maximum value of the column.

```shell
$ sq '.payment | max(.amount)'
max(.amount)
11.99
```

#### `min`

`min` returns the minimum non-null value of the column.

```shell
$ sq '.payment | min(.amount)'
min(.amount)
0
```

#### `sum`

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

| Database                          | Sum of an integer or decimal column                                                                      |
| --------------------------------- | -------------------------------------------------------------------------------------------------------- |
| Postgres, MySQL, DuckDB, BigQuery | Exact.                                                                                                   |
| SQLite, rqlite, Cassandra         | Integers are exact, except above 2^53 on rqlite. Decimals can be slightly off, e.g. `67416.51000000001`. |
| Oracle, ClickHouse, Databricks    | Rounded to 6 decimal places. Fails if the sum has more than 32 digits before the decimal point.          |
| SQL Server                        | The same, except that each value is rounded before it's added.                                           |

A sum of a floating-point column can be slightly off on any database. For how `sq` converts the
result on each database, see [Aggregate functions](#aggregate-functions).

### String functions

These functions test a column against a string and return a boolean, so they're typically used
inside [`where`](#filter-results-where). Most of them look for the exact text you give.
[`like`](#like) and [`ilike`](#ilike) take a pattern instead, with SQL `LIKE` wildcards.

Each case-sensitive function has a case-insensitive version that starts with `i`, such as
[`contains`](#contains) and [`icontains`](#icontains).

#### `contains`

`contains(col, str)` is true when `col` contains `str` as a substring.
Matching is always case-sensitive, regardless of the backend's default
collation. See also: [`startswith`](#startswith), [`endswith`](#endswith).

```shell
$ sq '.actor | where(contains(.first_name, "ANG")) | .first_name, .last_name'
first_name  last_name
ANGELA      HUDSON
ANGELINA    ASTAIRE
ANGELA      WITHERSPOON
```

The second argument must be a quoted string literal. `sq` automatically escapes any `%`, `_` or `|`
in it, so you don't need to think about `LIKE` wildcards.

On SQL Server, `sq` also escapes `[` and `]`, because `LIKE` there treats `[...]` as a character
class. Without this, `contains(.col, "[A-Z]")` would match any uppercase letter instead of the text
`[A-Z]`.

Under the hood, `sq` chooses the right primitive per driver to guarantee
case-sensitive matching:

- **Postgres / DuckDB:** native `LIKE` (already case-sensitive).
- **Oracle:** native `LIKE` (case-sensitive when `NLS_COMP=BINARY`,
  which is Oracle's default; sessions that set `NLS_COMP=LINGUISTIC`
  with a case-insensitive `NLS_SORT` will get case-insensitive
  matching).
- **ClickHouse:** native `position()` function.
- **MySQL:** `LIKE BINARY`, to force byte-level comparison.
- **SQL Server:** `LIKE` with `COLLATE Latin1_General_BIN2`.
- **SQLite:** `instr()` (SQLite's default `LIKE` is ASCII case-insensitive).

An empty pattern matches every non-NULL row, consistent across all
drivers. That is, `contains(.col, "")`, [`startswith`](#startswith) `(.col, "")`,
and [`endswith`](#endswith) `(.col, "")` each behave like `.col IS NOT NULL`.

Unlike jq's polymorphic `contains`, SLQ's `contains` is string-only: it
does not operate on arrays or objects.

For case-insensitive matching, use [`icontains`](#icontains). For
matching user-controlled wildcard patterns (where `%` and `_` are
significant), use [`like`](#like) / [`ilike`](#ilike).

#### `icontains`

`icontains(col, str)` is true when `col` contains `str` as a
substring, **case-insensitively**. The case-sensitive counterpart is
[`contains`](#contains); see that section for escaping behavior
(`%`, `_`, and the engine escape character are auto-escaped before
being bound).

```shell
$ sq '.actor | where(icontains(.first_name, "angela")) | .first_name, .last_name'
first_name  last_name
ANGELA      HUDSON
ANGELA      WITHERSPOON
```

Per-driver implementation:

- **Postgres / DuckDB:** native `ILIKE`.
- **MySQL / Oracle:** `LOWER(col) LIKE LOWER(pat) ESCAPE '|'`,
  via the default renderer (no driver-specific override). Explicit
  lowercasing on both sides keeps the shape portable across
  collation configurations.
- **SQL Server:** `LIKE` with `COLLATE Latin1_General_CI_AS`.
- **SQLite:** `LIKE ... ESCAPE '|'` (SQLite's default LIKE is ASCII
  case-insensitive; non-ASCII characters are not case-folded).
- **ClickHouse:** native `positionCaseInsensitive()`.

An empty pattern matches every non-NULL row, consistent across
drivers, the same as [`contains`](#contains).

#### `startswith`

`startswith(col, str)` is true when `col` begins with `str`. Matching is
always case-sensitive. See [`contains`](#contains) for the per-driver
mechanism and escaping notes.

```shell
$ sq '.actor | where(startswith(.last_name, "MCC")) | .first_name, .last_name'
first_name  last_name
MICHELLE    MCCONAUGHEY
CARY        MCCONAUGHEY
```

For case-insensitive matching, use [`istartswith`](#istartswith). For
matching user-controlled wildcard patterns (where `%` and `_` are
significant), use [`like`](#like) / [`ilike`](#ilike).

#### `istartswith`

`istartswith(col, str)` is true when `col` starts with `str`,
**case-insensitively**. The case-sensitive counterpart is
[`startswith`](#startswith); see [`contains`](#contains) for escaping
behavior.

```shell
$ sq '.actor | where(istartswith(.last_name, "mcc")) | .first_name, .last_name'
first_name  last_name
MICHELLE    MCCONAUGHEY
CARY        MCCONAUGHEY
```

Per-driver implementation mirrors [`icontains`](#icontains); on
ClickHouse, `startsWith()` over `lower()` of both arguments is used. An empty pattern
matches every non-NULL row.

#### `endswith`

`endswith(col, str)` is true when `col` ends with `str`. Matching is always
case-sensitive. See [`contains`](#contains) for the per-driver mechanism
and escaping notes.

```shell
$ sq '.actor | where(endswith(.last_name, "LSON")) | .first_name, .last_name'
first_name  last_name
BETTE       NICHOLSON
WILL        WILSON
```

For case-insensitive matching, use [`iendswith`](#iendswith). For
matching user-controlled wildcard patterns (where `%` and `_` are
significant), use [`like`](#like) / [`ilike`](#ilike).

#### `iendswith`

`iendswith(col, str)` is true when `col` ends with `str`,
**case-insensitively**. The case-sensitive counterpart is
[`endswith`](#endswith); see [`contains`](#contains) for escaping
behavior.

```shell
$ sq '.actor | where(iendswith(.last_name, "lson")) | .first_name, .last_name'
first_name  last_name
BETTE       NICHOLSON
WILL        WILSON
```

Per-driver implementation mirrors [`icontains`](#icontains); on
ClickHouse, `endsWith()` over `lower()` of both arguments is used. An empty pattern
matches every non-NULL row.

#### `like`

`like(col, pattern)` exposes raw `LIKE`-pattern matching, where `%`
matches any sequence and `_` matches any single character. Unlike
[`contains`](#contains) and friends, wildcards in `pattern` are
**not** auto-escaped: the user controls them. `pattern` may be either
a quoted string literal or a column selector. See [Column as pattern](#column-as-pattern) below.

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

Matching is case-sensitive on Postgres, DuckDB, MySQL (`LIKE BINARY`),
SQL Server (`COLLATE Latin1_General_BIN2`), and ClickHouse. **Oracle** is
case-sensitive under its default `NLS_COMP=BINARY` setting; sessions that
set `NLS_COMP=LINGUISTIC` with a case-insensitive `NLS_SORT` get
case-insensitive matching, the same caveat as [`contains`](#contains).

**SQL Server character classes:** On SQL Server, `LIKE` treats `[...]` as a character class, and
`like` and `ilike` pass the pattern through unchanged. So `like(.col, "[abc]")` matches a single
character: `a`, `b` or `c`. On every other driver, it matches the text `[abc]`. To match literal
text on any database, use [`contains`](#contains).

**SQLite quirk:** SQLite's default `LIKE` is ASCII case-insensitive,
so on SQLite `like` behaves the same as [`ilike`](#ilike) for ASCII
input. This matches SQLite's standard semantics rather than
overriding them globally via `PRAGMA case_sensitive_like`.
Non-ASCII characters are not case-folded, the same caveat as
[`icontains`](#icontains).

**Literal wildcards:** To match a literal `%` or `_`, use [`contains`](#contains), which escapes
them for you. `like` and `ilike` don't add an `ESCAPE` clause, so `|` is an ordinary character in
the pattern.

Each database's own escape rules still apply. For example, a backslash (`\`) in a pattern is an
escape on MySQL, unless the session sets the `NO_BACKSLASH_ESCAPES` SQL mode.

An empty pattern matches only empty strings (`col = ''`), not every
non-NULL row, in contrast with [`contains`](#contains) `(.col, "")`.
That difference is intentional and matches standard SQL `LIKE`
semantics.

##### Column as pattern

The pattern argument can be a column selector instead of a quoted
string literal, enabling column-vs-column matching:

```shell
$ sq '.actor | where(ilike(.first_name, .last_name))'
$ sq '.events | where(like(.message, .pattern))'
```

This is useful for matching stored rules against incoming data, and for similar lookups.

- **Wildcards** (`%` and `_`) in the pattern column work as they do in a literal pattern. `sq` can't
  escape them, since it doesn't know the values until the query runs.
- **A NULL** in the pattern column excludes the row, as in standard SQL.

The [`contains`](#contains) family stays literal-only by design. Its
auto-escape of wildcards in the user pattern is performed at SLQ-render
time over a known string; extending it to a column RHS would require
emitting per-driver SQL-level escaping (e.g. nested `REPLACE` chains)
that's out of scope for v1.

#### `ilike`

`ilike(col, pattern)` is the case-insensitive counterpart to
[`like`](#like). `%` and `_` are wildcards in `pattern` and are not
auto-escaped. As with `like`, `pattern` may be either a quoted string
literal or a column selector.

```shell
$ sq '.actor | where(ilike(.last_name, "pen%")) | .first_name, .last_name'
first_name  last_name
GARY        PENN
RICHARD     PENN

$ sq '.actor | where(ilike(.first_name, .last_name))'
```

Per-driver implementation:

- **Postgres / DuckDB:** native `ILIKE`.
- **MySQL / Oracle:** `LOWER(col) LIKE LOWER(pat)`.
- **SQL Server:** `LIKE` with `COLLATE Latin1_General_CI_AS`.
- **SQLite:** plain `LIKE` (already ASCII-CI by default).
- **ClickHouse:** native `ILIKE`.

As with [`like`](#like), each database's own escape rules apply. To match a literal `%` or `_`, use
[`icontains`](#icontains), which escapes them for you. To use a column as the pattern, see [Column as pattern](#column-as-pattern).

### Other functions

#### `catalog`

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

#### `schema`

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

#### `rownum`

`rownum` returns the one-indexed row number of the current row.

```shell
$ sq '.actor | rownum(), .first_name | order_by(.first_name)'
rownum()  first_name
1         ADAM
2         ADAM
3         AL
```

For predictable numbering, use [`order_by`](#order_by) with a unique sort key.
To number just the rows in a [range](#row-range), sort before the range and
put `rownum()` after it.

```shell
$ sq '.actor | order_by(.actor_id) | .[2:5] | rownum():rn, .actor_id'
rn  actor_id
1   3
2   4
3   5
```

When `rownum()` runs in a [subquery](#subqueries), an `order_by` in the outer
query sorts the rows after they've been numbered.

Keep these limitations in mind when numbering rows.

- On MySQL and MariaDB, rows can be numbered before they're sorted if the query also uses `group_by`,
  or if the server is older than MySQL 8.0.2 or MariaDB 10.2. To number the sorted rows, put a range
  such as `.[0:]` between `order_by` and `rownum()`.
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

### Proprietary functions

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
