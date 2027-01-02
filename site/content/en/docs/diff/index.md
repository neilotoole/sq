---
title: Diff
description: Compare tables or whole databases, by structure or by rows.
lead: ""
draft: false
images:
weight: 1230
toc: true
url: /docs/diff
---

[`sq diff`](/docs/cmd/diff) shows what's different between two tables, or between two databases. Use
it to compare staging with production, to check that a copy is complete, or to see what a migration
changed.

For example, compare the rows of the `actor` table in two databases:

```shell {output=diff}
$ sq diff @sakila/prod.actor @sakila/staging.actor --data
--- @sakila/prod.actor
+++ @sakila/staging.actor
@@ -1,5 +1,4 @@
 1  PENELOPE  GUINESS       2006-02-15T04:34:33Z
-2  NICK      WAHLBERG      2006-02-15T04:34:33Z
 3  ED        CHASE         2006-02-15T04:34:33Z
 4  JENNIFER  DAVIS         2006-02-15T04:34:33Z
 5  JOHNNY    LOLLOBRIGIDA  2006-02-15T04:34:33Z
@@ -197,4 +197,5 @@
 197  REESE  WEST     2006-02-15T04:34:33Z
 198  MARY   KEITEL   2006-02-15T04:34:33Z
 199  JULIA  FAWCETT  2006-02-15T04:34:33Z
-200  THORA  TEMPLE   2006-02-15T04:34:33Z
+200  THORA  KELLY    2006-02-15T04:34:33Z
+201  LIAM   FARRELL  2006-02-15T04:34:33Z
```

Lines with `-` are from the first table, and lines with `+` are from the second. The other lines are
the same in both, and show you where the change is. Here, staging is missing actor `2`, has a
different last name for actor `200`, and has an extra actor, `201`.

If there's no difference, `sq diff` prints nothing.

The two tables can be in different kinds of database, or in files. For example, compare a Postgres
table with a CSV file that you exported from it. For a CSV file, the table's name is `data`:

```shell
$ sq diff @sakila/prod.actor @actor.data --data
```

Use `--data` here, because the structure is almost always different. Some rows can also look different
when they aren't: see [Files and other kinds of database](#files-and-other-kinds-of-database).

Give `sq diff` two tables or two sources, and not one of each.

{{< alert icon="🐥" >}}
`sq diff` is in beta. If you find a problem, please
[open an issue](https://github.com/neilotoole/sq/issues/new/choose).
{{< /alert >}}

## Choose what to compare

<span id="--schema"></span><span id="--counts"></span><span id="--overview"></span><span id="--dbprops"></span><span id="--all"></span>

| Flag         | Short | What it compares                                          | Tables | Sources |
| ------------ | ----- | --------------------------------------------------------- | ------ | ------- |
| `--schema`   | `-S`  | Structure, such as columns and types                      | Yes    | Yes     |
| `--counts`   | `-N`  | [Number of rows](#compare-row-counts) in each table       | Yes    | Yes     |
| `--data`     | `-d`  | [The rows themselves](#--data)                            | Yes    | Yes     |
| `--overview` | `-O`  | Source details, such as its location and database version | No     | Yes     |
| `--dbprops`  | `-B`  | Database and server settings                              | No     | Yes     |
| `--all`      | `-a`  | All of the above that apply. It can be slow               | Yes    | Yes     |

If you don't use any of these flags, `sq diff` compares the structure and row counts and, for
sources, the overview. It doesn't compare the rows.

You can combine the flags, except for `--all`. For example, `-SN` compares structure and row counts.

- **`--schema`** compares columns, check constraints, triggers, comments and view definitions. It
  doesn't compare indexes, foreign keys or unique constraints. To see those, use
  [`sq inspect`](/docs/inspect).
- **`--all`** includes the rows, but still stops after 3 differences in each table. To see all of
  them, use `--all --stop 0`.

`--overview` and `--dbprops` work only with two sources. With two tables, they're an error.

## Compare two tables {#default-behavior}

By default, `sq diff` compares the structure of the tables, and how many rows they have:

```shell {output=diff}
$ sq diff @sakila/prod.address @sakila/staging.address
sq diff --schema @sakila/prod.address @sakila/staging.address
--- @sakila/prod.address
+++ @sakila/staging.address
@@ -2,7 +2,7 @@
 name_fq: sakila.public.address
 table_type: table
 table_type_db: BASE TABLE
-row_count: 603
+row_count: 604
 column_count: 8
 columns:
 - name: address_id
@@ -47,7 +47,7 @@
   column_type: smallint
   kind: int
   nullable: false
-- name: postal_code
+- name: zip_code
   position: 6
   primary_key: false
   base_type: character varying
```

Staging has one more row, and its `postal_code` column is named `zip_code`.

If either row count is unknown, as it always is on [Cassandra](/docs/drivers/cassandra#inspect), the
diff leaves out both. Use `--data` to compare the rows.

### Compare row counts

To compare only the number of rows, use `--counts` by itself:

```shell {output=diff}
$ sq diff @sakila/prod.address @sakila/staging.address --counts
sq diff --counts @sakila/prod.address @sakila/staging.address
--- @sakila/prod.address
+++ @sakila/staging.address
@@ -1 +1 @@
-row_count: 603
+row_count: 604
```

With two sources, it compares each table and view. A table that's in only one source shows as a
difference, even if it's empty, as long as its row count is known.

Counting the rows of a large table or a slow view can take a while. By default, `sq diff` compares
the row counts as well as the structure. To compare only the structure, without counting any rows,
use `--schema`.

`sq` doesn't know every row count. Examples are Cassandra tables, views in BigQuery and Databricks,
most views and [some tables](/docs/drivers/clickhouse#row-counts) in ClickHouse, and Postgres
materialized views that [aren't filled](/docs/drivers/postgres#materialized-views). With
`--counts` by itself, an unknown count is an error, even if the table is in only one source.
`sq diff` still prints the other differences, unless something else fails. Then it lists the tables
whose counts are unknown, and its [exit status](#exit-status) is `2`.

Some row counts can be wrong, so `--counts` can miss a difference, or show one that isn't there. Use
`--data` to be sure. For example:

- **BigQuery:** a table's count leaves out rows that were streamed in very recently.
- **ClickHouse:** a table's count can include deleted rows.
- **Oracle:** a table's count comes from its statistics, if it has any, and they can be out of date.
- **SQL Server:** a table's count comes from the database's own records, which aren't always exact.

## Compare two databases

To compare all the tables in two sources, leave out the table names. `sq diff` matches the tables by
name, and prints a separate diff for each one that's different.

```shell {output=diff}
$ sq diff @sakila/prod @sakila/staging --schema --counts -U1
sq diff @sakila/prod.address @sakila/staging.address
--- @sakila/prod.address
+++ @sakila/staging.address
@@ -4,3 +4,3 @@
 table_type_db: BASE TABLE
-row_count: 603
+row_count: 604
 column_count: 8
@@ -49,3 +49,3 @@
   nullable: false
-- name: postal_code
+- name: zip_code
   position: 6
sq diff @sakila/prod.customer_list @sakila/staging.customer_list
--- @sakila/prod.customer_list
+++ @sakila/staging.customer_list
@@ -84,3 +84,3 @@
       a.address,
-      a.postal_code AS "zip code",
+      a.zip_code AS "zip code",
       a.phone,
sq diff @sakila/prod.staff_list @sakila/staging.staff_list
--- @sakila/prod.staff_list
+++ @sakila/staging.staff_list
@@ -77,3 +77,3 @@
       a.address,
-      a.postal_code AS "zip code",
+      a.zip_code AS "zip code",
       a.phone,
```

The renamed column also shows up in two views that use it. [`-U1`](#--unified-lines) shows only one
line around each change.

To compare the settings of the two servers, use `--dbprops`:

```shell {output=diff}
$ sq diff @sakila/prod @sakila/staging --dbprops -U1
sq diff --dbprops @sakila/prod @sakila/staging
--- @sakila/prod
+++ @sakila/staging
@@ -396,3 +396,3 @@
 wal_writer_flush_after: 128
-work_mem: 4096
+work_mem: 8192
 xmlbinary: base64
```

### Check that a copy is complete

Use `--schema` and `--data` together:

```shell
$ sq diff @sakila/prod @sakila/copy --schema --data
```

You need both. By itself, `--data` doesn't show that an empty table is missing, or that a column has
another name. Even together, they don't check [indexes and some constraints](#choose-what-to-compare).

If the databases match, `sq diff` prints nothing, and its [exit status](#exit-status) is `0`. But
some differences don't mean that the copy is wrong:

- **Handles:** the overview includes each source's handle, so two different sources always differ in
  it. That's why the command above doesn't include the overview, as `sq diff` does by default.
- **Database names:** for some databases, such as Postgres, each table's full name includes the name
  of the database. If the two names differ, `--schema` shows every table as different.
- **Row order:** if a table doesn't have an integer primary key, the same rows in another order show
  as changes. See [Row matching](#row-matching).

## Compare rows {#--data}

Use `--data` (`-d`) to compare the rows, as in the first example on this page. With two sources, it
compares each table and view, which can be slow.

Columns are compared in order, whatever their names. To find a column that was renamed or moved, use
`--schema`.

### Limit the number of differences {#--stop}

By default, `sq diff --data` shows the first 3 differences in each table, because that's often enough
to see what's wrong. To change the limit, use the `--stop` (`-n`) flag, or set the
[`diff.stop`](/docs/config/#diffstop) config option.

```shell
# Show only the first difference.
$ sq diff @sakila/prod.actor @sakila/staging.actor --data --stop 1

# Show all differences.
$ sq diff @sakila/prod.actor @sakila/staging.actor --data --stop 0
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

### Choose the row format {#--format}

Use `--format` (`-f`) to print the rows in another format, such as JSON Lines:

```shell {output=diff}
$ sq diff @sakila/prod.actor @sakila/staging.actor --data --format jsonl -U1
--- @sakila/prod.actor
+++ @sakila/staging.actor
@@ -1,3 +1,2 @@
 {"actor_id": 1, "first_name": "PENELOPE", "last_name": "GUINESS", "last_update": "2006-02-15T04:34:33Z"}
-{"actor_id": 2, "first_name": "NICK", "last_name": "WAHLBERG", "last_update": "2006-02-15T04:34:33Z"}
 {"actor_id": 3, "first_name": "ED", "last_name": "CHASE", "last_update": "2006-02-15T04:34:33Z"}
@@ -199,2 +199,3 @@
 {"actor_id": 199, "first_name": "JULIA", "last_name": "FAWCETT", "last_update": "2006-02-15T04:34:33Z"}
-{"actor_id": 200, "first_name": "THORA", "last_name": "TEMPLE", "last_update": "2006-02-15T04:34:33Z"}
+{"actor_id": 200, "first_name": "THORA", "last_name": "KELLY", "last_update": "2006-02-15T04:34:33Z"}
+{"actor_id": 201, "first_name": "LIAM", "last_name": "FARRELL", "last_update": "2006-02-15T04:34:33Z"}
```

If a table has many columns, use `vertical`. It marks the values that changed, instead of the whole
row:

```shell {output=diff}
$ sq diff @sakila/prod.customer @sakila/staging.customer --data --format vertical -U1
--- @sakila/prod.customer
+++ @sakila/staging.customer
@@ -4,3 +4,3 @@ row 1
 last_name    SMITH
-email        MARY.SMITH@sakilacustomer.org
+email        mary@example.com
 address_id   5
```

Some different values look the same in `vertical`, as they do in `text`: binary values of the same
size, for example, both print as `[5 bytes]`. If another value in the row also changed, only that one
is marked. To see every change, use `yaml`.

The formats are `text` (the default), `vertical`, `csv`, `tsv`, `json`, `jsona`, `jsonl`,
`markdown`, `html`, `xml` and `yaml`. To change the default, set the
[`diff.data.format`](/docs/config/#diffdataformat) config option.

In the `vertical`, `json`, `yaml`, `markdown`, `html` and `xml` formats, a row usually takes several
lines, or there are other lines around the rows. So after the line numbers, each `@@` line also gives
the numbers of the rows shown below it. If they're different in the two tables, `left` is the first
table, and `right` is the second. If only one of them is given, such as `row 31 right`, the lines
below show only that table's rows, for example because the row was added. With `-U0`, that can
include part of a changed row that's in both tables:

```shell {output=diff}
$ sq diff @sakila/prod.actor @sakila/staging.actor --data --format yaml -U1
--- @sakila/prod.actor
+++ @sakila/staging.actor
@@ -4,6 +4,2 @@ rows 1-3 left, 1-2 right
   last_update: 2006-02-15T04:34:33Z
-- actor_id: 2
-  first_name: NICK
-  last_name: WAHLBERG
-  last_update: 2006-02-15T04:34:33Z
 - actor_id: 3
@@ -204,3 +204,7 @@ rows 200 left, 199-200 right
   first_name: THORA
-  last_name: TEMPLE
+  last_name: KELLY
   last_update: 2006-02-15T04:34:33Z
+- actor_id: 201
+  first_name: LIAM
+  last_name: FARRELL
+  last_update: 2006-02-15T04:34:33Z
```

Rows are counted from 1, in the order that `sq` compares them. That's the order of the primary key,
if the rows are [matched by key](#matched-by-key).

The format applies only to rows. Other differences, such as those from `--schema`, are always shown
as YAML.

### Changes too small to see

By default, times are printed with any fractional seconds, such as `2024-01-01T12:00:00.1Z`, so that
small changes show. If you've set [`format.datetime`](/docs/config/#formatdatetime) or
[`format.time`](/docs/config/#formattime), that format is used instead, and a changed row can look
the same in both tables. `sq diff` still reports the change:

```shell {output=diff}
$ sq config set format.datetime '%Y-%m-%d %H:%M'
$ sq diff @sakila/prod.event @sakila/staging.event --data
--- @sakila/prod.event
+++ @sakila/staging.event
@@ -1,3 +1,3 @@
-1  2024-01-01 12:00
+1  2024-01-01 12:00
 2  2024-01-02 12:00
 3  2024-01-03 12:00
```

Formats other than `text`, `csv` and `tsv` leave out the unchanged rows around such a change, and
can sometimes leave out the changed row too. The [exit status](#exit-status) is still `1`.

### Files and other kinds of database

If you compare a table with a file, or with a table in another kind of database, the output can show
changes that you don't expect:

- **A file has no primary key,** so its rows are [matched by position](#matched-by-position). If one
  row is missing from the file, every row after it can show as changed.
- **The same value can be stored in different ways.** For example, one database has `true` where
  another has `1`, and an empty string that you export to CSV comes back as `NULL`.
- **Two values can look the same but have different types,** such as a decimal `1.5` and a
  floating-point `1.5`. With `--format jsonl`, you can see the difference: the first is `"1.5"`, in
  quotes.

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
$ sq diff @sakila/prod.actor @sakila/staging.actor --data --stop 1 -U1
--- @sakila/prod.actor
+++ @sakila/staging.actor
@@ -1,3 +1,2 @@
 1  PENELOPE  GUINESS   2006-02-15T04:34:33Z
-2  NICK      WAHLBERG  2006-02-15T04:34:33Z
 3  ED        CHASE     2006-02-15T04:34:33Z
… (stopped after 1 difference; more exist)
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

## Missing or unreadable tables

| Table                                                                                                             | Comparing structure                                             | Comparing rows (`--data`)                                     |
| ----------------------------------------------------------------------------------------------------------------- | --------------------------------------------------------------- | ------------------------------------------------------------- |
| In only one source                                                                                                | Its whole structure shows as removed or added                   | Its rows show as removed or added, up to the [limit](#--stop) |
| In neither source                                                                                                 | Error                                                           | Error                                                         |
| A SQLite or rqlite [virtual table or view](/docs/drivers/sqlite#unreadable-tables-and-views) that `sq` can't read | Compares its definition, and the reason that `sq` can't read it | Error                                                         |

If there's an error, the [exit status](#exit-status) is `2`.

A CSV or JSON file has only one table, `data`. If you compare its structure with a source that has
other tables, that's an error too.

If you don't have permission to read a table, it can look as if the table doesn't exist:

| Database               | Comparing structure (the default) | Comparing row data |
| ---------------------- | --------------------------------- | ------------------ |
| SQL Server, ClickHouse | Permission error                  | Permission error   |
| Postgres               | Treated as missing                | Permission error   |
| Oracle                 | Treated as missing                | Treated as missing |

## Show more or fewer lines {#--unified-lines}

`sq diff` shows 3 unchanged lines before and after each change. To show more or fewer, use the
`--unified` (`-U`) flag, as with `git diff`. To show only the changes, use `-U0`:

```shell {output=diff}
$ sq diff @sakila/prod.actor @sakila/staging.actor --data -U0
--- @sakila/prod.actor
+++ @sakila/staging.actor
@@ -2 +1,0 @@
-2  NICK  WAHLBERG  2006-02-15T04:34:33Z
@@ -200 +200,2 @@
-200  THORA  TEMPLE   2006-02-15T04:34:33Z
+200  THORA  KELLY    2006-02-15T04:34:33Z
+201  LIAM   FARRELL  2006-02-15T04:34:33Z
```

To change the default, set the [`diff.lines`](/docs/config/#difflines) config option.

## Exit status

In a script, use the exit status to tell a difference from a failure. It's `0` if there's no
difference, `1` if there is one, and `2` if `sq diff` reports an error.

```shell
status=0
sq diff @sakila/prod.actor @sakila/staging.actor --data > actor.diff || status=$?
case $status in
  0) echo "No differences" ;;
  1) echo "Rows differ: see actor.diff" ;;
  *) echo "The comparison failed" ;;
esac
```

The `|| status=$?` lets the script continue after a difference, even if it uses `set -e`.

For other commands, see [Errors](/docs/errors).
