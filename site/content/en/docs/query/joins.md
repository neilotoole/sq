---
title: Query joins
linkTitle: Joins
description: How to join tables in sq, in one source or across several
lead: ""
draft: false
images: []
weight: 1211
toc: true
tocEndLevel: 4
url: /docs/query/joins
---

Use `join` to combine two or more tables, from one source or from several. For an introduction, see
[Joins](/docs/query#joins) in the Query Guide.

The general form is `join(.table, condition)`. The examples on this page use the
[Sakila](https://github.com/neilotoole/sq/blob/master/docs/SAKILA.md) sample database.

## Join conditions

If both tables have a column with the same name, give just the column:

```shell
$ sq '.actor | join(.film_actor, .actor_id)'
```

This matches the rows where `actor_id` is equal. In SQL, it's:

```sql
SELECT * FROM "actor" INNER JOIN "film_actor" ON "actor"."actor_id" = "film_actor"."actor_id"
```

If the columns have different names, write a comparison, and name the table of each column:

```shell
$ sq '.store
    | join(.staff, .store.manager_staff_id == .staff.staff_id)
    | .store.store_id, .staff.first_name, .staff.last_name'
store_id  first_name  last_name
1         Mike        Hillyer
2         Jon         Stephens
```

With more than two tables, a column on its own is compared with the table just before the join. If
the column is in an earlier table, write the comparison. Here, `address_id` is in `customer`, not in
`rental`:

```shell
$ sq '.customer
    | join(.rental, .customer_id)
    | join(.address, .customer.address_id == .address.address_id)
    | count'
count
16044
```

The condition can be any [expression](/docs/query#operators). For example, this query matches only
payments of more than 11:

```shell
$ sq '.rental
    | join(.payment, .rental.rental_id == .payment.rental_id && .payment.amount > 11)
    | .rental.rental_id, .payment.amount
    | order_by(.rental.rental_id)
    | .[0:3]'
rental_id  amount
106        11.99
2166       11.99
3973       11.99
```

It becomes the `ON` clause of the SQL:

```sql
SELECT "rental"."rental_id", "payment"."amount" FROM "rental"
INNER JOIN "payment"
    ON "rental"."rental_id" = "payment"."rental_id" AND "payment"."amount" > 11
ORDER BY "rental"."rental_id" LIMIT 3 OFFSET 0
```

A cross join, `xjoin`, has no condition. It matches every row of one table with every row of the
other:

```shell
$ sq '.film:f | xjoin(.language:l) | .f.title, .l.name'
```

## Join types

`join` is an inner join: it returns only the rows that have a match in both tables. To also keep
rows without a match, use an outer join. `ljoin` keeps every row of the left table (the one before
the join), `rjoin` every row of the right table, and `fojoin` every row of both.

For example, this query uses `ljoin` to keep every film, and then `where` to pick out the ones that
aren't in the inventory:

```shell
$ sq '.film
    | ljoin(.inventory, .film_id)
    | where(.inventory.inventory_id == null)
    | .film.title
    | order_by(.film.title)
    | .[0:3]'
title
ALICE FANTASIA
APOLLO TEEN
ARGONAUTS TOWN
```

On ClickHouse, this finds nothing unless you
[change a setting](/docs/drivers/clickhouse#outer-joins), because the columns of a row without a
match aren't null.

Each type has a short name and a longer synonym. `NATURAL JOIN` isn't supported[^1].

| Join type | Synonym            | SQL                | Notes                                                                   |
| --------- | ------------------ | ------------------ | ----------------------------------------------------------------------- |
| `join`    | `inner_join`       | `INNER JOIN`       | <small>A plain SQL `JOIN` is actually an `INNER JOIN`</small>           |
| `ljoin`   | `left_join`        | `LEFT JOIN`        |                                                                         |
| `lojoin`  | `left_outer_join`  | `LEFT OUTER JOIN`  |                                                                         |
| `rjoin`   | `right_join`       | `RIGHT JOIN`       |                                                                         |
| `rojoin`  | `right_outer_join` | `RIGHT OUTER JOIN` |                                                                         |
| `fojoin`  | `full_outer_join`  | `FULL OUTER JOIN`  | <small>Not supported in [MySQL or MariaDB](/docs/drivers/mysql)</small> |
| `xjoin`   | `cross_join`       | `CROSS JOIN`       | <small>Doesn't take a predicate, e.g. `xjoin(.film_actor)`</small>      |

[^1]: `NATURAL JOIN` is not implemented, for several reasons. It's not universally
    supported (e.g. [SQL Server](/docs/drivers/sqlserver)). It's considered an [anti-pattern](https://stackoverflow.com/a/6039758) by some.
    And in testing, it doesn't always work consistently from one DB to the other, leading to user surprise.
    That said, it's possible this decision will be reconsidered based on [user feedback](https://github.com/neilotoole/sq/issues/new/choose).

## Table aliases

Give a table a shorter name by writing `:alias` after it, with no whitespace. It works like a
[column alias](/docs/query#column-aliases):

```shell
$ sq '.actor:a
    | join(.film_actor:fa, .a.actor_id == .fa.actor_id)
    | join(.film:f, .fa.film_id == .f.film_id)
    | .a.first_name, .a.last_name, .f.title'
```

To join a table to itself, you need aliases. For example, to find actors who share a last name:

```shell
$ sq '.actor:a
    | join(.actor:b, .a.last_name == .b.last_name && .a.actor_id < .b.actor_id)
    | .a.last_name, .a.first_name:first, .b.first_name:second
    | order_by(.a.last_name, .a.actor_id, .b.actor_id)
    | .[0:3]'
last_name  first      second
AKROYD     CHRISTIAN  KIRSTEN
AKROYD     CHRISTIAN  DEBBIE
AKROYD     KIRSTEN    DEBBIE
```

If tables in different sources have the same name, `sq` can
[tell them apart](#same-name-tables-across-sources) without aliases.

## Cross-source joins

Given three sources:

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

[Piped data](/docs/query#stdin) can take part in a join too, as in the
[example](/docs/query#cross-source-joins) in the Query Guide.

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

### Same-name tables across sources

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

## Ambiguous columns

There are two scenarios where column name ambiguity can cause trouble: in
the query, and in the result set.

Both `actor` and `film_actor` have an `actor_id` column. Selecting `.actor_id`
without naming its table fails on most databases. On Postgres, the error looks like this.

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

## Joins after a subquery

A join that follows `unique` or a row range has extra rules about naming columns. See
[Joins after a subquery](/docs/query/segment-order#joins-after-a-subquery).
