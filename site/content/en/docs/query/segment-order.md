---
title: Query segment order
linkTitle: Segment order
description: How the order of segments affects the result of an sq query
lead: ""
draft: false
images: []
weight: 1214
toc: true
tocEndLevel: 4
url: /docs/query/segment-order
---

Where you put [`unique`](/docs/query#unique) or a [row range](/docs/query#row-range) in a query
matters. The segments after it work on the rows that it returns. So `count` after `unique` counts
the distinct rows, and `where` after a range filters only the rows in that range.

The order of the other segments usually doesn't matter. `sq` combines them into one SQL `SELECT`,
and the database does the filtering, grouping and sorting in SQL's own order. For the cases where
that gives a result you might not expect, see [Limitations](#limitations).

```shell
# Count the distinct first names.
$ sq '.actor | .first_name | unique | count'
count
128
```

{{< alert icon="👉" >}}
Before `v0.58.1`, that query returned 200, the number of actors. If you wrote a query for an earlier
version, and it has a segment after `unique` or a row range, check its result.
{{< /alert >}}

```shell
# Take the first five actors, then filter those five.
$ sq '.actor | order_by(.actor_id) | .[0:5] | where(.actor_id > 3)'
actor_id  first_name  last_name     last_update
4         JENNIFER    DAVIS         2006-02-15T04:34:33Z
5         JOHNNY      LOLLOBRIGIDA  2006-02-15T04:34:33Z
```

Swap the last two segments, and the query filters the whole table, then takes the first five rows of
what's left:

```shell
$ sq '.actor | order_by(.actor_id) | where(.actor_id > 3) | .[0:5]'
actor_id  first_name  last_name     last_update
4         JENNIFER    DAVIS         2006-02-15T04:34:33Z
5         JOHNNY      LOLLOBRIGIDA  2006-02-15T04:34:33Z
6         BETTE       NICHOLSON     2006-02-15T04:34:33Z
7         GRACE       MOSTEL        2006-02-15T04:34:33Z
8         MATTHEW     JOHANSSON     2006-02-15T04:34:33Z
```

## Subqueries

In one SQL `SELECT`, the database always filters rows before it applies `LIMIT`, and counts rows
before it applies `DISTINCT`. To do those steps the other way around, `sq` puts the `DISTINCT` or
`LIMIT` in a subquery, and the rest of the query reads from that. This is the SQL for the first two
examples above, on SQLite:

```sql
SELECT count(*) AS "count" FROM (SELECT DISTINCT "first_name" FROM "actor") "actor"
```

```sql
SELECT * FROM (SELECT * FROM "actor" ORDER BY "actor_id" LIMIT 5 OFFSET 0) "actor" WHERE "actor"."actor_id" > 3 ORDER BY "actor"."actor_id"
```

If SQL's own order already matches the query, `sq` doesn't need a subquery. For example, one
`SELECT` can find the distinct rows, sort them, and take the first three:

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

## Columns of a subquery

If you select columns before `unique` or a range, the segments after it can use only those columns.
Any other column is an error:

```shell
$ sq '.actor | .first_name | unique | .actor_id'
sq: invalid query: column {.actor_id} isn't selected by the subquery
```

The same applies to a column in a `where` or an `order_by`:

```shell
$ sq '.payment | .customer_id | unique | where(.amount > 10)'
sq: invalid query: column {.amount} isn't selected by the subquery
```

To filter the payments by amount, put the `where` before the column selection:

```shell
$ sq '.payment | where(.amount > 10) | .customer_id | unique | count'
count
107
```

## Consecutive column selections

If you select columns twice in a row, the second selection usually replaces the first. For example,
`.actor | .first_name | .last_name` returns last names.

With a range **between** the two selections, the second can use only the columns in the first:

```shell
$ sq '.actor | .actor_id | .[0:3] | .last_name'
sq: invalid query: column {.last_name} isn't selected by the subquery
```

If both selections come after a range, the second can use an alias from the first. Take care if the
alias is also the name of a column in the table. These two queries read the same three actors, but
return different names (tested on SQLite and DuckDB):

```shell
# .last_name is the alias from the first selection.
$ sq '.actor | order_by(.actor_id) | .[0:3] | .first_name:last_name | .last_name'
last_name
PENELOPE
NICK
ED

# .last_name is the table's own column.
$ sq '.actor | order_by(.actor_id) | .first_name:last_name | .last_name | .[0:3]'
last_name
GUINESS
WAHLBERG
CHASE
```

To avoid the problem, select columns only once: `.first_name:last_name` for the first names, or
`.last_name` for the last names.

With more than two selections after a join and a range, it's harder to predict which aliases you can
still use. Even the capitalization of a name can matter. If an alias is no longer available, and no
column has that name, SQLite can
[return the name itself as a string](https://github.com/neilotoole/sq/issues/1385), instead of an
error. See [#1616](https://github.com/neilotoole/sq/issues/1616) and the
[join examples in #1622](https://github.com/neilotoole/sq/issues/1622#issuecomment-7712667696).

## Joins after a subquery

You can [join](/docs/query/joins) a table to the rows that `unique` or a row range returns. After
such a join, how you write a column tells `sq` where it comes from:

- For a column of the rows before the join, write just its name, such as `.n`.
- For a column of the joined table, include the table's name or its
  [alias](/docs/query/joins#table-aliases), as in `.c.first_name`.

This applies until the next `unique` or range.

```shell
# The three customers with the most payments, and their names.
$ sq '.payment
    | .customer_id, count:n
    | group_by(.customer_id)
    | order_by(.n-, .customer_id)
    | .[0:3]
    | join(.customer:c, .customer_id)
    | .customer_id, .c.first_name, .n'
customer_id  first_name  n
148          ELEANOR     46
526          KARL        45
144          CLARA       42
```

If you leave out the table's name, `sq` looks for the column only in the rows before the join. It's
an error if the column isn't there:

```shell
$ sq '.payment
    | .customer_id, count:n
    | group_by(.customer_id)
    | order_by(.n-, .customer_id)
    | .[0:3]
    | join(.customer:c, .customer_id)
    | .customer_id, .first_name, .n'
sq: invalid query: column {.first_name} doesn't name its table, in a join after unique or a row range
```

If you didn't select any columns before `unique` or the range, include the table's name for columns
of the first table too, such as `.actor.first_name` here:

```shell
$ sq '.actor
    | where(.actor_id < 3)
    | unique
    | join(.film_actor:fa, .actor_id)
    | .actor.first_name, count:films
    | group_by(.actor.first_name)
    | order_by(.actor.first_name)'
first_name  films
NICK        25
PENELOPE    19
```

In an `order_by`, a `group_by` or a `having`, a name without a table can also be an
[alias](/docs/query#column-aliases) from the column selection after the join.

If a name could mean more than one column, it's an error. Here, `.customer_id` could be the column
from the payments or the one from `customer`:

```shell
$ sq '.payment
    | .customer_id, .amount
    | unique
    | join(.customer:c, .customer_id)
    | .c.customer_id, max(.amount):m
    | group_by(.customer_id)'
sq: invalid query: column {.customer_id} is ambiguous, in a join after unique or a row range
```

To say which one you mean, include the table's name or alias:

```shell
$ sq '.payment
    | .customer_id, .amount
    | unique
    | join(.customer:c, .customer_id)
    | .c.customer_id, max(.amount):m
    | group_by(.c.customer_id)
    | order_by(.m-, .c.customer_id)
    | .[0:3]'
customer_id  m
13           11.99
116          11.99
195          11.99
```

If there's another `unique` or range after the join, select the columns you need before it.
Otherwise, the rows could have two columns with the same name, so it's an error:

```shell
$ sq '.actor | .actor_id | unique | join(.film_actor:fa, .actor_id) | unique | count'
sq: invalid query: a join after unique or a row range selects no columns before {unique}
```

```shell
$ sq '.actor
    | .actor_id
    | unique
    | join(.film_actor:fa, .actor_id)
    | .actor_id, .fa.film_id
    | unique
    | count'
count
5462
```

Write a column the same way before and after a range. This query selects `.film_id` before the
range, but uses `.film_actor.film_id` after it, and `sq` can't tell that they're the same column:

```shell
$ sq '.actor
    | join(.film_actor, .actor_id)
    | .actor.actor_id, .film_id
    | .[0:5]
    | count(.film_actor.film_id)'
sq: invalid query: column {.film_actor.film_id} isn't selected by the subquery
```

Either `.film_id` or `.film_actor.film_id` works, if you use it in both places:

```shell
$ sq '.actor
    | join(.film_actor, .actor_id)
    | .actor.actor_id, .film_id
    | .[0:5]
    | count(.film_id)'
count("film_id")
5
```

## Sorting

A row range takes its rows in the order of the [`order_by`](/docs/query#order_by) before it. The
result usually stays in that order, even if you then leave out a column that you sorted by:

```shell
$ sq '.actor
    | .first_name, .last_name
    | unique
    | order_by(.first_name-, .last_name)
    | .[0:3]
    | .last_name'
last_name
CAGE
HOFFMAN
JOLIE
```

It's different if you leave out the column between the `order_by` and the range. If there's also a
`unique` between them, the range can no longer tell what order the rows should be in, so it's an
error. The same goes for [`rownum`](/docs/query/functions#rownum):

```shell
$ sq '.film | .title, .length | unique | order_by(.length) | .title | unique | .[0:3]'
sq: invalid query: the ordering of {order_by(.length)} can't reach the row range {.[0:3]}: a segment between them doesn't select its columns
```

An alias can have the same name as a column of the table. In that case, an `order_by` before the
column selection sorts by the table's column, and an `order_by` after it sorts by the alias. Here,
the first query sorts by the actor's ID, and the second by the calculated value:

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

If the table has no column with the alias's name, an `order_by` can use the
[alias](/docs/query#column-aliases) even before the column selection that defines it:

```shell
$ sq '.payment
    | order_by(.n-, .customer_id)
    | .customer_id, count:n
    | group_by(.customer_id)
    | .[0:3]'
customer_id  n
148          46
526          45
144          42
```

That doesn't always work after `unique` or a range, so define the aliases before the `order_by`
there. In this query, `.l` is defined too late for the `order_by` to use it:

```shell
$ sq '.actor
    | .first_name, .last_name
    | unique
    | .first_name:f, .last_name
    | order_by(.f-, .l)
    | .f, .last_name:l
    | .[0:3]'
sq: invalid query: column {.l} isn't selected by the subquery
```

Instead, define both aliases before the `order_by`:

```shell
$ sq '.actor
    | .first_name, .last_name
    | unique
    | .first_name:f, .last_name:l
    | order_by(.f-, .l)
    | .[0:3]'
f      l
ZERO   CAGE
WOODY  HOFFMAN
WOODY  JOLIE
```

## Limitations

If a query has no `unique` or row range, `sq` turns it into one `SELECT`. The database does the
steps in SQL's order, which can differ from the order you wrote them in
([#1622](https://github.com/neilotoole/sq/issues/1622)):

- **Filters.** In `.actor | .actor_id+1:actor_id | where(.actor_id > 200) | count`,
  `where` tests the table's `actor_id`, not the calculated one, so the count is zero. To test the
  calculated value, write `where(.actor_id + 1 > 200)`.
- **Row numbers.** A `where` after [`rownum()`](/docs/query/functions#rownum) still filters the rows
  before they're numbered.
- **Outer joins.** A `where` before a `right_join` or `full_outer_join` filters the rows after
  they're joined, so it can remove rows that have no match. A constant that you select before the
  join, such as `1:k`, also has its value in the rows that have no match.

Queries that do have `unique` or a row range have these limitations:

- **Aliases.** If you select columns again, an alias from the earlier selection may no longer be
  available. See [Consecutive column selections](#consecutive-column-selections).
- **Proprietary aggregates.** An aggregate function that `sq` doesn't know about can read the whole
  table, even after a range. See
  [Proprietary functions](/docs/query/functions#proprietary-functions).
- **SQL Server.** If a range follows `unique`, sort by one of the selected columns first, as in
  `.actor | .first_name | unique | order_by(.first_name) | .[0:3]`. Without the `order_by`, the
  query can fail with [error 145](https://github.com/neilotoole/sq/issues/1605).
- **Sorting.** If you leave out a column that you sorted by, and then use `unique` again, the rows
  can come back in any order. A range or `rownum()` after that is an error. See [Sorting](#sorting)
  and [#1619](https://github.com/neilotoole/sq/issues/1619).
- **Cross-source joins.** Put a [cross-source join](/docs/query/joins#cross-source-joins) before any
  `unique` or range.
- **Joined columns.** If you use `unique` more than once, a filter can report a column of the first
  table as ambiguous. Include the table's name, as in `where(.actor.actor_id > 198)`. See
  [Joins after a subquery](#joins-after-a-subquery).
- **Selecting every column of a join.** If you don't select any columns between a join and a range,
  then after the range you can't use the joined table's name. For example, this query fails:

  ```shell
  $ sq '.actor | join(.film_actor, .actor_id) | .[0:5] | where(.film_actor.film_id > 20)'
  sq: invalid query: column {.film_actor.film_id} is ambiguous: the subquery selects all columns of a join
  ```

  Instead, select the columns you need before the range:

  ```shell
  $ sq '.actor | join(.film_actor, .actor_id) | .actor.actor_id, .film_id | .[0:5] | where(.film_id > 20)'
  ```

  On MySQL, MariaDB and SQL Server, you need to do this anyway. They don't allow a subquery that has
  two columns with the same name, such as `actor_id` in this join.
