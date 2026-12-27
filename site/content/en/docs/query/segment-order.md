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

Where you put [`unique`](/docs/query#unique) or a [row range](/docs/query#row-range) matters.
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

## Subqueries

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

## Columns of a subquery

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

## Consecutive column selections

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

## Joins after a subquery

A [join](/docs/query/joins) that follows `unique` or a row range joins a table to their rows. `sq`
doesn't look up the joined table's columns, so it can't tell which side has a column that's
written without its table. In the segments that share that join's `SELECT`:

- An unqualified input column, such as `.n`, comes from the rows before the join.
- A column of the joined table names its table, or its [table alias](/docs/query/joins#table-aliases), as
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
[alias](/docs/query#column-aliases) of the join's columns.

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

## Sorting

A row range takes its rows in the order of the preceding [`order_by`](/docs/query#order_by).
Later selections can keep that order even if they omit a sort column.

```shell
$ sq '.actor | .first_name, .last_name | unique | order_by(.first_name-, .last_name) | .[0:3] | .last_name'
last_name
CAGE
HOFFMAN
JOLIE
```

Where the row range, or [`rownum`](/docs/query/functions#rownum), is in a later `SELECT` than the `order_by`, the sort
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

A name that only the columns define, such as an aggregate's [alias](/docs/query#column-aliases),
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

## Limitations

A query without `unique` or a row range renders as one `SELECT`. In that case,
SQL clause order can change the result you might expect from reading left to right.
See [#1622](https://github.com/neilotoole/sq/issues/1622).

- **Filters.** In `.actor | .actor_id+1:actor_id | where(.actor_id > 200) | count`,
  `where` tests the original ID, so the count is zero. To test the computed value,
  write `where(.actor_id + 1 > 200)` before selecting columns. A `where` after
  [`rownum()`](/docs/query/functions#rownum) in the same `SELECT` also runs before numbering.
- **Outer joins.** In one `SELECT`, a `where` written before a `right_join` or
  `full_outer_join` still filters the joined rows. It can remove unmatched rows.
  A constant such as `1:k` written before the join also applies to rows the join adds.

Queries with `unique` or a row range have additional limitations.

- **Aliases.** A later selection can replace the one that defined an alias.
  See [consecutive column selections](#consecutive-column-selections).
- **Proprietary aggregates.** If the driver doesn't recognize an aggregate,
  it can read the whole table even after a range. See [proprietary functions](/docs/query/functions#proprietary-functions).
- **SQL Server.** For `unique` followed by a range, sort by a selected column
  first, as in `.actor | .first_name | unique | order_by(.first_name) | .[0:3]`.
  Omitting `order_by` can cause [error 145](https://github.com/neilotoole/sq/issues/1605).
- **Sorting.** If a second `unique` drops a sort key, the rows can come back in
  any order. A later range or `rownum()` that needs the key reports an error.
  See [sorting](#sorting) and [#1619](https://github.com/neilotoole/sq/issues/1619).
- **Cross-source joins.** Put a [cross-source join](/docs/query/joins#cross-source-joins) before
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
