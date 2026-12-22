---
title: Diff
description: Diff
lead: ""
draft: false
images:
weight: 1050
toc: true
url: /docs/diff
---

[`sq diff`](/docs/cmd/diff) compares metadata, or row data, for sources, or individual tables.

![sq diff source default](sq_diff_src_default.png)

`sq diff` takes as arguments either a pair of sources ("source diff"), or
a pair of tables ("table diff"). For our examples, we'll use a pair of
Postgres databases, `@sakila/prod` and `@sakila/staging`.

{{< alert icon="🐥" >}}
`sq diff` is in beta release. There is still work to be done with performance,
scalability, and testing. It is likely that the implementation will change
based upon user feedback. If you find a bug, please open an
[issue](https://github.com/neilotoole/sq/issues/new/choose).
General feedback can be left on the [diff discussion](https://github.com/neilotoole/sq/discussions/238).
{{< /alert >}}

Use flags to specify the elements you want to compare. The available elements are:

- `--overview`: source metadata, without schema (source diff only)
- `--dbprops`: database/server properties (source diff only)
- `--schema`: schema structure, for database or individual table
- `--counts`: show row counts when using `--schema`
- `--data`: row data values
- `--all`: all of the above

{{< alert icon="👉" >}}
Note that you can combine flags:

```shell
# Longhand
$ sq diff @sakila/staging @sakila/prod --overview --dbprops --schema

# Shorthand
$ sq diff @sakila/staging @sakila/prod -OBS
```

{{< /alert >}}

## Default behavior

For table diff, the default behavior is to diff table schema and row counts.
Table row data is not compared.

```shell
# Diff the "address" table in staging vs prod.
$ sq diff @sakila/staging.address @sakila/prod.address
```

![sq diff table default](sq_diff_table_default.png)

In the example above, we see that the row counts differ, and also that
the table structure is different: the column `zip_code` in `@sakila/staging`
is named `postal_code` in `@sakila/prod`.

For source diff, the default behavior is to diff the
source overview, schema, and table row counts. Table row data is not compared.

```shell
$ sq diff @sakila/staging @sakila/prod
```

![sq diff source default](sq_diff_src_default.png)

## Exit status

In a script, use the exit status to tell a difference from a failure. It's `0` if there's no
difference, `1` if there is one, and `2` if `sq diff` reports an error.

```shell
sq diff @sakila/prod.actor @sakila/staging.actor --data > actor.diff
case $? in
  0) echo "No differences" ;;
  1) echo "Rows differ: see actor.diff" ;;
  *) echo "The comparison failed" ;;
esac
```

## `--data`

To compare row data, use the `--data` (`-d`) flag.

```shell
# Diff the rows of the "actor" table in staging vs prod.
$ sq diff @sakila/staging.actor @sakila/prod.actor --data
```

![sq diff table data](sq_diff_table_data.png)

### Row matching

When both tables have a primary key with the same key columns on each side, and every key column
is an integer that can't be NULL, `sq diff` matches rows by key. A row whose key is in only one
table is shown as added (`+`) or removed (`-`), and a row whose key is in both tables but whose
values differ is shown as changed.

For example, if staging is missing actor `2`, only that row is reported, and the rows after it
still line up:

```shell
$ sq diff @sakila/prod.actor @sakila/staging.actor --data -U1
--- @sakila/prod.actor
+++ @sakila/staging.actor
@@ -1,3 +1,2 @@
 1  PENELOPE  GUINESS   2006-02-15T04:34:33Z
-2  NICK      WAHLBERG  2006-02-15T04:34:33Z
 3  ED        CHASE     2006-02-15T04:34:33Z
```

Otherwise, rows are compared by position: the first row of each table, then the second, and so
on. That works when the tables differ only in place, but a single inserted or deleted row puts
every following row out of step, and they are all reported as different. Likewise, two tables
that hold the same rows in a different order, such as a copy of a table that was loaded in a
different order, are reported as different. (`sq` sorts two [ClickHouse tables](#clickhouse-tables)
first to avoid this.) When tables compared by position differ, and both have rows, the output ends
with a note:

```text
… (no usable primary key; rows aligned by position, so an insert, a delete, or the same rows in a different order show as changes)
```

#### ClickHouse tables

When both tables are in ClickHouse and have the same columns in the same order, `sq` sorts each one
by its columns before comparing. The same rows then line up, whatever order they're stored in.

`sq` leaves a column out of the sort in two cases:

- ClickHouse can't sort by the column's type.
- The column's type differs between the two tables, such as `Enum8` in one and `String` in the
  other, because the two types can sort the same values in a different order. A column whose types
  differ only by `Nullable` or `LowCardinality` is still sorted. So is one that holds integers in
  both tables, or floating-point numbers, decimals, dates, or dates with times in both.

Rows that differ only in a column left out of the sort stay in the order a MergeTree table stores
them, so they line up only if both tables store them in the same order. Rows that differ only in
values that ClickHouse sorts as equal, such as `[-0]` and `[0]` in an `Array(Float64)` column, can
come out in any order.

If both tables were sorted alike by every column, the note no longer mentions rows in a different
order. It mentions a changed value that moves a row instead, because the changed row sorts to a new
place, which puts the rows between its old and new places out of step:

```text
… (no usable primary key; rows sorted, then aligned by position, so an insert, a delete, or a changed value that moves a row shows as changes)
```

If the sort of a ClickHouse table that has rows fails, such as when it exceeds a server limit, or
`sq` can't fetch the table's metadata, which gives the order, `sq diff` reports an error and exits
2, rather than compare unsorted rows.

#### Missing or unreadable tables

A table that exists in only one of the sources is treated as empty. When one of the tables has no
rows, the other's rows are shown as removed or added, with no note. If the table exists in neither
source, `sq diff` reports an error and exits 2. It does the same if a source lists the table but
can't read it, such as a SQLite view whose underlying table was dropped, with or without `--data`.

A table you have no privileges on can look the same as a table that doesn't exist. On SQL Server
and ClickHouse, `sq diff` reports the permission error. Postgres leaves such a table out of the
catalog that `sq diff` reads, so by default it's treated as absent; with `--data`, `sq diff` queries
the table, and reports the permission error. On Oracle, querying the table fails with the same
error as for a missing table, so it's treated as absent with or without `--data`.

### `--stop`

In early releases, `sq diff --data` would compare every row in the table. Most
often this wasn't desired. After the first 500 differing rows or so, you probably
got the idea; the next 999,500 rows of terminal output weren't really helping.

Now diff will stop after N differences, where N is controlled by the `--stop`
(`-n`) flag, or the [`diff.stop`](/docs/config/#diffstop) config setting. The
default is `3`. If there are more differences than that, the output ends with a note saying so:

```text
… (stopped after 3 differences; more exist)
```

To decide whether more differences exist, `sq` keeps reading for up to 1,000 rows after the last
one shown. If it doesn't find another difference in that range, it stops reading anyway, and the
note says the rest of the table wasn't compared:

```text
… (stopped after 3 differences; remaining rows not compared)
```

```shell
# Show the first 5 differing rows.
$ sq diff @sakila/staging.actor @sakila/prod.actor --data --stop 5

# Show only the first differing row, using the -n shorthand.
$ sq diff @sakila/staging.actor @sakila/prod.actor --data -n1

# You can still diff all rows using --stop 0.
$ sq diff @sakila/staging.actor @sakila/prod.actor --data --stop 0
```

### `--format`

Use the `--format` (`-f`) flag with `--data` to specify the row data output format.

![sq diff table data format](sq_diff_table_data_jsonl.png)

The default is `text`. The available formats are: `text`, `csv`, `tsv`,`json`,
`jsona`, `jsonl`, `markdown`, `html`, `xml`, `yaml`.

You can change the
default via [`sq config set diff.data.format`](/docs/config/#diffdataformat).

Datetime and time values that have fractional seconds are printed with them, such as
`2024-01-01T12:00:00.1Z`, so that a change of less than a second shows. If you've set
[`format.datetime`](/docs/config/#formatdatetime) or [`format.time`](/docs/config/#formattime),
that format is used instead.

A row that changed but prints the same in both tables, such as a time that changed by less than the
format shows, is still reported: `sq diff` exits 1. The `text`, `csv` and `tsv` formats print the
row as removed and added. The other formats do the same, but leave out the unchanged rows around
it, and can leave it out too if the two tables' columns differ in name or type, or if the same
part of the diff has a removed row and an added row that print the same.

{{< alert icon="👉" >}}
The `--format` flag only works in conjunction with row data diff (`--data`). Metadata
diff (e.g. `--schema`) is currently always output in YAML.
{{< /alert >}}

## `--schema`

Use `--schema` (`-S`) to compare only schema/structure. This applies both
to source diff and table diff.

```shell
# Compare the structure of every table/view in staging vs prod.
$ sq diff @sakila/staging @sakila/prod --schema
```

![sq diff source schema](sq_diff_src_schema.png)

### `--counts`

Use `--counts` (`-N`) in conjunction with `--schema` to also see row counts.

```shell
# Show schema for each table, and row counts.
$ sq diff @sakila/staging @sakila/prod --schema --counts

# Shorthand
$ sq diff @sakila/staging @sakila/prod -SN
```

## `--overview`

Use `--overview` (`-O`) to diff high-level source metadata. This flag applies
only to source diff. It compares
the source definitions (handle, driver, location), as well as some high-level
information about the database (product, version, etc.).

```shell
$ sq diff @sakila/staging @sakila/prod --overview
```

![sq diff source overview](sq_diff_src_overview.png)

## `--dbprops`

Use `--dbprops` (`-B`) to diff database/server properties. Applies only to source diff.

```shell
$ sq diff @sakila/staging @sakila/prod --dbprops
```

![sq diff dbprops](sq_diff_src_dbprops.png)

## `--all`

Use `--all` (`-a`) to diff every element in both sources. Use with caution with
large tables.

```shell
$ sq diff @sakila/staging @sakila/prod --all
```

## `--unified` (lines)

You can control the number of surrounding lines using the `--unified` (`-U`) flag.
The default is `3`.

```shell
# Don't show any surrounding lines
$ sq diff @sakila/staging.actor @sakila/prod.actor --data -U0

# Show 5 surrounding lines
$ sq diff @sakila/staging.actor @sakila/prod.actor --data -U5
```

![sq diff unified](sq_diff_unified.png)

You can set the default number of lines
via [`sq config set diff.lines`](/docs/config/#difflines).

{{< alert icon="👉" >}}
The `--unified` flag could easily have been named `--lines` or such, but we
stick with `--unified` for alignment with the familiar `diff` and `git diff` commands.
{{< /alert >}}
