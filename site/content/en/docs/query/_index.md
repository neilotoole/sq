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
and executes the query against that database. For [Parquet](/docs/drivers/parquet), DuckDB queries
the file directly instead. The main exception is
[Cassandra](/docs/drivers/cassandra#queries), which doesn't use SQL.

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
$ sq '@sakila/pg | .actor | where(.actor_id < 10) | .first_name, .last_name | .[0:3]'
first_name  last_name
PENELOPE    GUINESS
NICK        WAHLBERG
ED          CHASE
```

You can probably guess what's going on above. This query has 5 _segments_:

| Handle       | Table    | Filter                  | Column(s)                 | Row Range |
| ------------ | -------- | ----------------------- | ------------------------- | --------- |
| `@sakila/pg` | `.actor` | `where(.actor_id < 10)` | `.first_name, .last_name` | `.[0:3]`  |

A query on a table starts with the source's [handle](/docs/concepts#handle), such as `@sakila/pg`,
and then the table, such as `.actor`. You can leave out the handle to use the
[active source](/docs/source#active-source). Each segment after that does one thing. You can list
columns with commas, as in `.first_name, .last_name`, but a filter, a join, a sort or a row range
needs its own segment.

Ultimately the SLQ query is translated to a SQL query, which is executed
against the `@sakila/pg` source (which in this example is a [Postgres](/docs/drivers/postgres)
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

### Multiline queries and comments

SLQ supports comments in both single-line and multiline queries. Use `#` to add a comment
at the end of a line or on a line of its own.

```shell
$ sq '@sakila/pg.actor | .[0:2]  # First two actors'
```

For longer queries, you can split the query across multiple lines and annotate individual segments.

```shell
$ sq '@sakila/pg                # Select the data source
    | .actor                    # Select the table
    | where(.actor_id < 10)     # Keep actors with IDs below 10
    | .first_name, .last_name   # Select the columns to display
    | .[0:3]                    # Return the first three rows'
```

Leave a space or tab before an inline comment. A `#` inside a string literal or quoted identifier
is treated as ordinary text.

## Shorthand

You can write the handle and the table name together, as one segment. Both of these queries list all
the rows of the `actor` table:

```shell
# Longhand
$ sq '@sakila/pg | .actor'

# Shorthand
$ sq '@sakila/pg.actor'
```

If the query doesn't contain spaces or characters that are special to your shell, such as `|` or
`(`, you can omit the quotes:

```shell
$ sq @sakila/pg.actor
```

If the query is against the [active source](/docs/cmd/src), then you don't even
need to specify the handle.

```shell
$ sq .actor
```

{{< alert icon="👉" >}}
You can override the [active source](/docs/source#active-source)
for the current query using the [`--src`](/docs/source#source-override) flag, or override the source's
[catalog and/or schema](/docs/concepts#schema--catalog) using [`--src.schema`](/docs/source#override-the-schema),
or even combine the two.

```shell
# Query @sakila/pg instead of the active source.
$ sq --src @sakila/pg '.actor'

# Query using the "public" schema of the active source's current catalog.
$ sq --src.schema public '.actor'

# Query using the "public" schema of the active source's "inventory" catalog.
$ sq --src.schema inventory.public '.products'

# Query using the "public" schema of @sakila/pg's "inventory" catalog.
$ sq --src @sakila/pg --src.schema inventory.public '.products'
```

{{< /alert >}}

## Stdin

Data piped into `sq` becomes a source with the handle `@stdin`. You don't need to
[`sq add`](/docs/cmd/add) it, and it isn't saved to your config. Its tables depend on the format:

| Format                                  | Tables                            |
| --------------------------------------- | --------------------------------- |
| CSV, TSV, JSON, JSONA, JSONL or Parquet | One table, `.data`                |
| Excel workbook                          | One table per sheet that has data |
| SQLite or DuckDB database file          | The database's own tables         |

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
[`--src`](/docs/source#source-override), or if the first table in a [join](#cross-source-joins)
comes from another source.

When you pipe in a SQLite or DuckDB database, [`--src.schema`](/docs/source#override-the-schema)
sets the schema of `@stdin`. If you also use `--src`, or the query reads another source instead, it
sets the schema of that source.

`sq` detects the format of the piped data. If it can't, or it gets the format wrong, specify the
driver with `--ingest.driver`. The driver must be one that reads files: a document driver such as
`csv` or `json`, or `sqlite3` or `duckdb`.

For example, `sq` doesn't detect piped CSV or TSV data that has only one column, or only two
columns with fewer than three rows:

```shell
$ printf 'name,score\nalice,90\n' | sq --ingest.driver csv '.data'
name   score
alice  90
```

As with any CSV or TSV data, `sq` can get the [header row](/docs/source/detect#header-row) wrong. If every
column is text, it can take the first row of data for a header. If your data has no header, add
`--ingest.header=false`, and `sq` names the columns `A`, `B`, and so on:

```shell
$ printf 'alice,Paris\nbob,Oslo\n' | sq --ingest.driver csv --ingest.header=false '.data'
A      B
alice  Paris
bob    Oslo
```

## Filter results (`where`)

Use `where` to keep only the rows that match a condition.

```shell
$ sq '.actor | .first_name, .last_name | where(.first_name == "TOM")'
first_name  last_name
TOM         MCKELLEN
TOM         MIRANDA
```

`sq` translates it into a SQL `WHERE` clause:

```sql
SELECT "first_name", "last_name" FROM "actor" WHERE "first_name" = 'TOM'
```

To filter on more than one condition, combine them in a single `where` with
[`&&` or `||`](#operators). A second `where` is an error, unless it comes after `unique` or a row
range. See [segment order](#segment-order).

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

To combine conditions, use `&&` (and) or `||` (or).

```shell
$ sq '.actor | where(.actor_id <= 2 || .actor_id == 105)'
actor_id  first_name  last_name  last_update
1         PENELOPE    GUINESS    2006-02-15T04:34:33Z
2         NICK        WAHLBERG   2006-02-15T04:34:33Z
105       SIDNEY      CROWE      2006-02-15T04:34:33Z
```

Use `!` (not) to negate a condition. It applies only to what comes right after it, so put a
comparison in parentheses:

```shell
# Count the actors whose first name doesn't contain "ANG".
$ sq '.actor | where(!contains(.first_name, "ANG")) | count'
count
197

$ sq '.actor | where(!(.actor_id > 2))'
actor_id  first_name  last_name  last_update
1         PENELOPE    GUINESS    2006-02-15T04:34:33Z
2         NICK        WAHLBERG   2006-02-15T04:34:33Z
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

Or use the column itself as the condition. Put `!` before it for the opposite.

```shell
$ sq '.people | where(.is_alive)'
name         is_alive
Kaiser Soze  true

$ sq '.people | where(!.is_alive)'
name        is_alive
Kubla Khan  false
```

On most databases, this also works for an integer column, where zero is false. Stricter databases,
such as Postgres and BigQuery, accept only a boolean column.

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
| `~`      | Bitwise not, as in `~.actor_id`       |

Dividing one integer by another depends on the database. For example, `7/2` is `3` on SQLite,
Postgres and SQL Server, but `3.5` on MySQL, ClickHouse and Oracle. To keep the fraction on any of
them, write one of the numbers as a decimal, as in `7/2.0`.

For a positive number, `~` returns a negative one: `~5` is `-6`. On ClickHouse, the result for an
unsigned column is unsigned too. For example, `~.actor_id` is `65530` for a `UInt16` value of `5`.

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

These segments work on the rows that are left after [`where`](#filter-results-where). Each one
becomes the SQL clause with the same name, except that `unique` becomes `DISTINCT`.

### `group_by`

Use `group_by` to [group](https://en.wikipedia.org/wiki/Group_by_(SQL)) rows, for example to get the
total that each customer has paid:

```shell
$ sq '.payment | .customer_id, sum(.amount) | group_by(.customer_id)'
```

This translates into:

```sql
SELECT "customer_id", sum("amount") AS "sum(.amount)" FROM "payment" GROUP BY "customer_id"
```

You can group by more than one column:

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

Use `having` to filter the groups, for example by their total. It must come after
[`group_by`](#group_by).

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

You can also use the total's [alias](#column-aliases). If a column of the table has the same name,
`having` uses the alias, unless you group by that column. This filter uses the total, and not the
amount of each payment:

```shell
$ sq '.payment
    | .customer_id, sum(.amount):amount
    | group_by(.customer_id)
    | having(.amount > 180 && .amount < 195)
    | order_by(.customer_id)'
customer_id  amount
137          194.61
178          194.61
459          186.62
```

<span id="oracle-before-23ai"></span>On Oracle before 23ai, `group_by`
[can't use a column alias](/docs/drivers/oracle#column-aliases-before-23ai).

### `order_by`

Use `order_by` to sort the rows, in ascending order unless you say otherwise.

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

To choose the order, write `+` (ascending) or `-` (descending) after the column:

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

A range that ends before it starts, such as `.[5:2]`, returns no rows.

Any number in the range can be a [variable](#numbers-booleans-and-null), set with `--argjson`. This
is useful for getting one page of results at a time:

```shell
$ sq --argjson from 2 --argjson to 5 '.actor | .actor_id, .first_name | order_by(.actor_id) | .[$from:$to]'
actor_id  first_name
3         ED
4         JENNIFER
5         JOHNNY
```

The variable must be a whole number of zero or more. A string is an error, so `--arg` doesn't work
here.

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

You can also give an alias to the result of a function or a calculation.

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

An alias can be the same as an SLQ keyword, such as `count`, `sum` or `where`, and doesn't need
quotes. For example, `sum(.amount):sum` works. An alias can't be a
[variable](#predefined-variables), such as `$x`.

## Whitespace names

If a table or column name has whitespace, surround the name in quotes.

```shell
$ sq '.actor | ."first name", ."last name"'
$ sq '."film actor" | .actor_id'
```

## Select literal

You can add a column that has the same fixed value in every row:

```shell
# Postgres source
$ sq '.actor | .first_name, "X", .last_name'
first_name  X  last_name
PENELOPE    X  GUINESS
NICK        X  WAHLBERG
```

The column is named after its value, so you may want to give it an alias:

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
If the query doesn't reference a handle (such as `@sakila/pg`), the
[active source](/docs/cmd/src) is used. If there's no active source,
such as immediately after a new install, `sq` falls back to using
a temporary DB, typically SQLite.
{{< /alert >}}

To print just the answer, without the column name, add `--no-header` (`-H`):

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

Use `--arg` to pass a value to a query. For example, `--arg first TOM` sets `$first` to `TOM`. The
value is always a string, so `--arg id 38` sets `$id` to `"38"`. To pass a number, a boolean or
null, use [`--argjson`](#numbers-booleans-and-null).

This flag form may look unusual: the name and the value are separate, and you repeat the flag for
each variable. It's designed to match [jq's `--arg`](https://jqlang.org/manual/#--arg).

```shell
$ sq --arg first TOM '.actor | where(.first_name == $first)'
actor_id  first_name  last_name  last_update
38        TOM         MCKELLEN   2006-02-15T04:34:33Z
42        TOM         MIRANDA    2006-02-15T04:34:33Z
```

`sq` puts the value into the SQL, and escapes any quotes in it. Add
[`--render-sql`](/docs/cmd/sq#render-sql) to see the SQL without running the query:

```shell {output=sql}
$ sq --render-sql --arg last "O'Hara" '.actor | where(.last_name == $last)'
SELECT * FROM "actor" WHERE "last_name" = 'O''Hara'
```

The value can come from a shell variable. Put double quotes around the variable, in case its value
has a space:

```shell
$ TITLE='ACADEMY DINOSAUR'
$ sq --arg title "$TITLE" '.film | where(.title == $title) | .film_id, .title, .rating'
film_id  title             rating
1        ACADEMY DINOSAUR  PG
```

To pass more than one value, repeat `--arg`:

```shell
$ sq --arg first TOM --arg last MIRANDA '.actor | where(.first_name == $first && .last_name == $last)'
actor_id  first_name  last_name  last_update
42        TOM         MIRANDA    2006-02-15T04:34:33Z
```

### Numbers, booleans and null

Use `--argjson` to pass a JSON value, as with [jq's `--argjson`](https://jqlang.org/manual/#--argjson).
The variable then means the same as that value typed into the query:

```shell
$ sq --argjson max 3 '.actor | where(.actor_id < $max) | .actor_id, .first_name'
actor_id  first_name
1         PENELOPE
2         NICK
```

With `--render-sql`, you can see that the SQL has the number `3`, and not the string `'3'`:

```shell {output=sql}
$ sq --render-sql --argjson max 3 '.actor | where(.actor_id < $max) | .actor_id, .first_name'
SELECT "actor_id", "first_name" FROM "actor" WHERE "actor_id" < 3
```

Use `--argjson` for a number, even where `--arg` seems to work. Many databases convert the string that
`--arg` passes when they compare it with a number, but not always. Depending on the database, you can
get an error, or the wrong rows.

| Value             | Example                   | In the query                                                     |
| ----------------- | ------------------------- | ---------------------------------------------------------------- |
| Number            | `--argjson n -1.50`       | `-1.50`, passed to the database unchanged.                       |
| `true` or `false` | `--argjson active true`   | `true`                                                           |
| `null`            | `--argjson v null`        | `null`, so `$v == .x` and `.x == $v` find [nulls](#null-values). |
| String            | `--argjson first '"TOM"'` | `"TOM"`, the same as `--arg first TOM`                           |

In a [row range](#row-range), the number must be a whole number, and `sq` puts it into the SQL as an
integer. For example, `2e1` becomes `20`.

A JSON array or object is an error, and so is a value that isn't valid JSON.

You can use `--arg` and `--argjson` together. If you set the same variable twice, the first value is
used.

## Joins

Use `join` to combine tables. For example, to get the films that each actor appears in, join `actor`
to `film_actor`, and then to `film`:

```shell
$ sq '.actor
    | join(.film_actor, .actor_id)
    | join(.film, .film_id)
    | .first_name, .last_name, .title
    | .[0:3]'
first_name  last_name  title
PENELOPE    GUINESS    ACADEMY DINOSAUR
PENELOPE    GUINESS    ANACONDA CONFESSIONS
PENELOPE    GUINESS    ANGELS LIFE
```

Each `join` names a column that links two tables: `actor_id` is in both `actor` and `film_actor`, and
`film_id` is in both `film_actor` and `film`. If the linking columns have different names, write a
comparison instead:

```shell
$ sq '.store
    | join(.staff, .store.manager_staff_id == .staff.staff_id)
    | .store.store_id, .staff.first_name, .staff.last_name'
store_id  first_name  last_name
1         Mike        Hillyer
2         Jon         Stephens
```

If you select or filter on a column that's in more than one of the tables, say which table you mean,
as in `.actor.actor_id`. Otherwise, the column is <span id="ambiguous-columns"></span>[ambiguous](/docs/query/joins#ambiguous-columns).

### Cross-source joins

<span id="join"></span>You can also join tables from different sources, such as a CSV file and a Postgres
database:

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

`sq` copies both tables to a temporary database to join them, so cross-source joins are best
suited to smaller tables.

### More about joins

The [Joins page](/docs/query/joins) covers these in more detail:

- <span id="join-predicate"></span><span id="unary-join-predicate"></span><span id="multiple-join-predicates"></span><span id="no-join-predicate"></span>[Join conditions](/docs/query/joins#join-conditions)
- <span id="join-types"></span><span id="join-examples"></span>[Join types](/docs/query/joins#join-types),
  such as left joins
- <span id="table-aliases"></span>[Table aliases](/docs/query/joins#table-aliases)
- [Cross-source joins](/docs/query/joins#cross-source-joins), including
  <span id="same-name-tables-across-sources"></span>[tables with the same name](/docs/query/joins#same-name-tables-across-sources)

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

Where you put the other segments usually makes no difference: the database filters rows first, then
groups them, then sorts them. If a query with `unique` or a range gives an error or a result you
don't expect, see the [Segment order page](/docs/query/segment-order), which covers:

- <span id="subqueries"></span><span id="columns-of-a-subquery"></span>How `sq` uses [subqueries](/docs/query/segment-order#subqueries), and
  [which columns they pass on](/docs/query/segment-order#columns-of-a-subquery)
- <span id="consecutive-column-selections"></span>Selecting columns [more than once](/docs/query/segment-order#consecutive-column-selections)
- <span id="joins-after-a-subquery"></span>[Joins after a subquery](/docs/query/segment-order#joins-after-a-subquery)
- <span id="sorting"></span>[Sorting](/docs/query/segment-order#sorting)
- <span id="limitations"></span>[Limitations](/docs/query/segment-order#limitations)

## Functions

These functions work on every database. Each one links to its details on the
[Functions page](/docs/query/functions), which groups them into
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
`strftime`, write an underscore before its name. See [proprietary functions](/docs/query/functions#proprietary-functions).
