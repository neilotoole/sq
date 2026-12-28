---
title: Diff
description: Diff
lead: ""
draft: false
images:
weight: 1250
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
Table row data is not compared. If either row count is unknown, as it always is on
[Cassandra](/docs/drivers/cassandra#inspect), the diff leaves out both: use `--data` to compare the
rows.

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

For other commands, see [Errors](/docs/errors).

## `--data`

To compare row data, use the `--data` (`-d`) flag.

```shell
# Diff the rows of the "actor" table in staging vs prod.
$ sq diff @sakila/staging.actor @sakila/prod.actor --data
```

![sq diff table data](sq_diff_table_data.png)

### Row matching

To compare two tables, `sq diff` first has to decide which rows go together:

| Primary keys                                                                 | How rows are matched                |
| ---------------------------------------------------------------------------- | ----------------------------------- |
| Both tables have the same key columns, and all of them are non-null integers | [By key](#matched-by-key)           |
| Anything else                                                                | [By position](#matched-by-position) |

#### Matched by key

A row whose key is in only one table is shown as removed (`-`) or added (`+`). A row whose key is in
both tables, but whose values differ, is shown as changed.

For example, if staging is missing actor `2`, only that row is reported, and the rows after it
still line up:

```shell {output=diff}
$ sq diff @sakila/prod.actor @sakila/staging.actor --data -U1
--- @sakila/prod.actor
+++ @sakila/staging.actor
@@ -1,3 +1,2 @@
 1  PENELOPE  GUINESS   2006-02-15T04:34:33Z
-2  NICK      WAHLBERG  2006-02-15T04:34:33Z
 3  ED        CHASE     2006-02-15T04:34:33Z
```

#### Matched by position

`sq diff` compares the first row of each table, then the second, and so on. If one table has an
extra row, every row after it is out of step, and is shown as changed. The same happens if the
tables hold the same rows in a different order.

The output ends with a note to tell you that the rows were matched this way:

```text
… (no usable primary key; rows aligned by position, so an insert, a delete, or the same rows in a different order show as changes)
```

#### ClickHouse and BigQuery tables {#clickhouse-tables}

If both tables are in ClickHouse, or both are in BigQuery, and they have the same columns in the
same order, `sq` sorts the rows by every column before comparing them. The same rows then line up,
whatever order they're stored in.

There are some limits:

- **A changed value can move a row.** The rows between its old and new places are then out of step.
  The note says so:

  ```text
  … (no usable primary key; rows sorted, then aligned by position, so an insert, a delete, or a changed value that moves a row shows as changes)
  ```

- **Some columns are left out of the sort.** This happens if the database can't sort by the column's
  type, or if the two tables' types sort differently, such as `Enum8` and `String`. Similar types
  are fine, such as two integer types, or a type and its `Nullable` version. Rows that differ only
  in a left-out column stay in the order they're stored in.
- **Some different values sort as equal**, such as `[-0]` and `[0]` in an `Array(Float64)` column.
  Rows that differ only in such values can come out in any order.
- **The sort can fail**, for example if it exceeds a server limit. `sq diff` then reports an error
  and exits `2`, rather than compare unsorted rows. It does the same if it can't read the table's
  metadata.

#### Missing or unreadable tables

| Table                                                                           | Result                                                                    |
| ------------------------------------------------------------------------------- | ------------------------------------------------------------------------- |
| In only one source                                                              | Treats the missing table as empty: every row is shown as removed or added |
| In neither source                                                               | Reports an error and exits `2`                                            |
| Listed but unreadable, such as a SQLite view whose underlying table was dropped | Reports an error and exits `2`                                            |

If you don't have permission to read a table, it can look as if the table doesn't exist:

| Database               | Comparing schemas (the default) | Comparing row data |
| ---------------------- | ------------------------------- | ------------------ |
| SQL Server, ClickHouse | Permission error                | Permission error   |
| Postgres               | Treated as missing              | Permission error   |
| Oracle                 | Treated as missing              | Treated as missing |

### `--stop`

By default, `sq diff --data` stops after 3 differences, because that's often enough to show what's
wrong. To change the limit, use the `--stop` (`-n`) flag, or set the
[`diff.stop`](/docs/config/#diffstop) config option.

```shell
# Show the first 5 differing rows.
$ sq diff @sakila/staging.actor @sakila/prod.actor --data --stop 5

# Show only the first differing row, using the -n shorthand.
$ sq diff @sakila/staging.actor @sakila/prod.actor --data -n1

# Compare all rows.
$ sq diff @sakila/staging.actor @sakila/prod.actor --data --stop 0
```

If there are more differences, the output ends with a note:

```text
… (stopped after 3 differences; more exist)
```

To find that out, `sq` reads up to 1,000 more rows after the last one shown. If none of them differ,
it doesn't read any further, and the note says that instead:

```text
… (stopped after 3 differences; remaining rows not compared)
```

### `--format`

Use the `--format` (`-f`) flag with `--data` to specify the row data output format.

![sq diff table data format](sq_diff_table_data_jsonl.png)

The default is `text`. The available formats are: `text`, `csv`, `tsv`,`json`,
`jsona`, `jsonl`, `markdown`, `html`, `xml`, `yaml`.

You can change the
default via [`sq config set diff.data.format`](/docs/config/#diffdataformat).

#### Changes too small to see

By default, times are printed with any fractional seconds, such as `2024-01-01T12:00:00.1Z`, so that
small changes show. If you've set [`format.datetime`](/docs/config/#formatdatetime) or
[`format.time`](/docs/config/#formattime), that format is used instead, and a changed row can look
the same in both tables. `sq diff` still reports the change:

```shell {output=diff}
$ sq config set format.datetime '%Y-%m-%d %H:%M'
$ sq diff @prod.event @staging.event --data
--- @prod.event
+++ @staging.event
@@ -1,3 +1,3 @@
-1  2024-01-01 12:00
+1  2024-01-01 12:00
 2  2024-01-02 12:00
 3  2024-01-03 12:00
```

Formats other than `text`, `csv` and `tsv` leave out the unchanged rows around such a change, and
can sometimes leave out the changed row too. The [exit status](#exit-status) is still `1`.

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
