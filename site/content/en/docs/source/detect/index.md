---
title: Detect
description: Detect driver type, headers, and column kinds
lead: ""
draft: false
images: []
weight: 1111
toc: true
url: /docs/source/detect
# Sources links to this page. It isn't in the sidebar, or in the previous and next links.
docs_navigation: false
---

In an ideal world, all data is strongly typed, and there's no ambiguity.
Take a DB source:

```shell
$ sq add postgres://sakila@localhost/sakila -p --handle @sakila/pg <<< $PASSWD
```

The [driver type](/docs/concepts/#driver-type) is known (`postgres`),
each of the tables in the DB has
a distinct name (e.g. `actor`), and each column in the table has a distinct
name (`actor_id`) and type (`INTEGER`), as well as other attributes such
as nullability.

However, this doesn't hold for all sources. In particular, it's not
the case for some file-based sources such as `CSV`. Let's say we add a CSV file:

```shell
$ sq add ./actor.csv
```

That CSV file may contain the same values as the Postgres `actor` table, but
being an untyped text-based format, the CSV data doesn't have all the goodness
of the Postgres table. `sq` uses various "detectors" to bridge that gap.

## Driver type

When you [add](/docs/source/#add) a file-based source, `sq` generally works out the driver type for
you. If it can't, or you want to be explicit, use the `--driver` flag, such as `--driver=csv`.

```shell
# Auto-detected
$ sq add ./sakila.db --handle @sakila/sl3
@sakila/sl3  sqlite3  sakila.db
```

This command does the same, but names the driver type:

```shell
# Explicit
$ sq add --driver=sqlite3 ./sakila.db --handle @sakila/sl3
@sakila/sl3  sqlite3  sakila.db
```

`sq` has driver-type detection for [SQLite](/docs/drivers/sqlite),
[DuckDB](/docs/drivers/duckdb), [Excel](/docs/drivers/xlsx),
the three [JSON](/docs/drivers/json/) variants
([JSON](/docs/drivers/json/#json), [JSONA](/docs/drivers/json/#json-array), [JSONL](/docs/drivers/json/#json-lines)),
and [CSV](/docs/drivers/csv)/[TSV](/docs/drivers/csv).

If a file or URL has an extension that `sq` knows, such as `.csv` or `.xlsx`, `sq` goes by that.
Otherwise, it looks at the content. From its content, `sq` doesn't recognize a CSV or TSV file that
has only one column, or only two columns with fewer than three rows, so use `--driver` to add a file
like that if its name doesn't end in `.csv` or `.tsv`.

Piped data doesn't have a file name, so `sq` always looks at its content. If it can't detect the
driver type, or gets it wrong, use `--ingest.driver`. For example, this CSV has only two rows:

```shell
$ printf 'name,score\nalice,90\n' | sq inspect .data
sq: unable to detect type of stdin

$ printf 'name,score\nalice,90\n' | sq inspect .data --ingest.driver csv
NAME  TYPE   ROWS  COLS
data  table  1     name, score
```

## Header row

A [CSV](/docs/drivers/csv) or [Excel](/docs/drivers/xlsx) file doesn't say whether its first row is
a header row or data, so `sq` has to work it out. Take two distinct CSV files, `actor_header.csv`:

```text
actor_id,first_name,last_name,last_update
1,PENELOPE,GUINESS,2006-02-15T04:34:33Z
2,NICK,WAHLBERG,2006-02-15T04:34:33Z
```

and `actor_no_header.csv`:

```text
1,PENELOPE,GUINESS,2006-02-15T04:34:33Z
2,NICK,WAHLBERG,2006-02-15T04:34:33Z
```

`sq` looks at a sample of the data, and compares each value in the first row with the values below
it. If a value doesn't fit its column, such as the text `actor_id` above a column of numbers, the
first row is a header.

If every column is text, or holds [UUIDs](#uuid-detection), there's no such mismatch to find. `sq`
then takes the first row as a header, unless one of its values looks like data. That's a value that:

- is blank, or a null marker such as `NULL` or `N/A`,
- is longer than 100 characters,
- appears again in the same column of the sample,
- is a number, boolean, date, time, UUID, email address or URL (in a date, only English month names
  are recognized), or
- has no letters, such as `01/02/2024` or `$5.00`.

In any other case, `sq` reads the first row as data.

- For `actor_header.csv`, `sq` takes the column names from the first row.
- For `actor_no_header.csv`, `sq` generates the column names `A`, `B`, `C` and so on. You can
  [configure](/docs/config/#ingestcolumnrename) the generated names.

`sq` can miss a header row if:

- every column is text, and a column name looks like data by the list above, such as a blank, `2024`,
  `no`, `Y`, `#` or `1 Jan 2024`,
- the columns are empty below the first row, or
- there are only a few rows to sample.

`sq` can also take data for a header, if every column is text and nothing in the first row looks like
data. For example, in a list of countries with no header, the first country becomes the column name,
and is missing from the rows.

If either happens, tell `sq` whether there's a header row:

```shell
# Explicitly specify that a header row exists
$ sq add --ingest.header ./actor_header.csv

# Explicitly specify no header row
$ sq add --ingest.header=false ./actor_no_header.csv
```

{{< alert icon="👉" >}}
If `sq` fails to detect the header row correctly in your data, but it seems
like it should be able to, please
[open an issue](https://github.com/neilotoole/sq/issues/new/choose),
and attach a copy of your data (sanitized
if necessary).
{{< /alert >}}

## Column kind

When ingesting untyped data, `sq` determines a lowest-common-denominator "kind"
for each column, e.g. `int`, `float`, `datetime`, etc. If a kind cannot be
determined, the column typically is treated as `text`. You can think of `sq`'s
"kind" mechanism as an internal, generalized, intermediate column type.

Let's go back to the CSV example:

```text
actor_id,first_name,last_name,last_update
1,PENELOPE,GUINESS,2006-02-15T04:34:33Z
2,NICK,WAHLBERG,2006-02-15T04:34:33Z
```

And [inspect](/docs/inspect) that source:

```shell
$ sq inspect -v @actor.data
NAME  TYPE   ROWS  COLS  NAME         TYPE      PK  AUTO  FK  INDEXES  UNIQUE
data  table  200   4     actor_id     INTEGER
                         first_name   TEXT
                         last_name    TEXT
                         last_update  DATETIME
```

Note the `TYPE` value for each column. This is the type of the column in the
[ingest DB](/docs/concepts/#ingest-db) table that `sq` ingests the CSV data into.
In this case, the ingest DB is actually a SQLite DB, and thus the `TYPE` is
SQLite data type `INTEGER`.

For the equivalent Postgres source, note the different `TYPE` value:

```shell
$ sq inspect @sakila/pg.actor -v
NAME   TYPE   ROWS  COLS  NAME         TYPE                         PK  AUTO  FK  INDEXES              UNIQUE
actor  table  200   4     actor_id     integer                      pk
                          first_name   character varying(45)
                          last_name    character varying(45)                      idx_actor_last_name
                          last_update  timestamp without time zone
```

In the CSV case, the `actor_id` column ultimately maps to SQLite `INTEGER`,
while in Postgres, the type is `integer`. Because `sq` supports multiple backend
DB implementations, there is an internal `sq` representation of data types: _**kind**_.

If we run `inspect` again on the sources, but this time output in YAML, we can see
the kind for each column.

```yaml
# sq inspect --yaml @actor.data
name: data
name_fq: main.data
table_type: table
table_type_db: table
row_count: 200
columns:
  - name: actor_id
    position: 1
    primary_key: false
    base_type: INTEGER
    column_type: INTEGER
    kind: int
    nullable: true
  - name: first_name
    position: 2
    primary_key: false
    base_type: TEXT
    column_type: TEXT
    kind: text
    nullable: true
# [Truncated for brevity]
```

```yaml
# sq inspect --yaml @sakila/pg.actor
name: actor
name_fq: sakila.public.actor
table_type: table
table_type_db: BASE TABLE
row_count: 200
size: 73728
columns:
  - name: actor_id
    position: 1
    primary_key: true
    base_type: integer
    column_type: integer
    kind: int
    nullable: false
    default_value: nextval('public.actor_actor_id_seq'::regclass)
  - name: first_name
    position: 2
    primary_key: false
    base_type: character varying
    column_type: character varying(45)
    type_params:
      length: 45
    kind: text
    nullable: false
  # [Truncated for brevity]
```

Note that although the `column_type` values differ, both sources have the same `kind`
for each column.

### Kinds

`sq` defines a kind for the most common data types.

| Kind       | Example                                |
| ---------- | -------------------------------------- |
| `text`     | `seven`                                |
| `int`      | `7`                                    |
| `float`    | `7.12344556`                           |
| `decimal`  | `7.12`                                 |
| `bool`     | `true`                                 |
| `datetime` | `1977-11-07T17:59:28Z`                 |
| `date`     | `1977-11-07`                           |
| `time`     | `17:59:28`                             |
| `bytes`    | `aHV6emFoCg==`                         |
| `uuid`     | `01234567-89ab-cdef-0123-456789abcdef` |

{{< alert icon="👉" >}}
In addition to the kinds in the table above, there are a handful of other internal
kinds, e.g. `null` and `unknown`, but the end-user
is typically not exposed to them.
{{< /alert >}}

### Kind detection

When `sq` ingests untyped data, it samples multiple values from each column, and rules out the kinds
that don't fit. For example, if a value is `1977-11-07`, the kind can't be `int`, `float` or `bool`.
If the sample is ambiguous, the kind is `text`.

In practice, `sq` runs the sample data through a series of parsing functions. If
a parsing function fails, that kind is eliminated. For some kinds there are
multiple parsing functions to try. In particular, there are many date and time formats
that `sq` can parse.

An identifier such as `001` is detected as `int`, which drops its leading zeros. To keep a CSV
or TSV column as text, name it in
[`driver.csv.text-columns`](/docs/config#drivercsvtext-columns). The
[CSV page](/docs/drivers/csv#column-kind) has an example.

### Number precision

`sq` keeps signed 64-bit integers such as `9007199254740993` exact when reading CSV, TSV, JSON, JSONL
or JSONA. For other numbers, `sq` checks whether converting the value to a floating-point number and
back would change it. If so, `sq` stores the column as `text`.

For example, a column containing `0.1234567890123456789` and `1.5` is stored as text.
Sorting and comparisons on that column use text order, so `10` sorts before `2`.

`sq` starts inserting rows after the [sample](/docs/config#ingestsample-size). If a later value
requires text, earlier rows keep any formatting changes from the initial conversion, such as `1.50`
becoming `1.5`.

### UUID detection

A column is detected as `uuid` if every non-empty value in the
[sample](/docs/config#ingestsample-size) is a UUID in the usual form, with dashes:

| Value                                           | Detected as a UUID           |
| ----------------------------------------------- | ---------------------------- |
| `01234567-89ab-cdef-0123-456789abcdef`          | Yes                          |
| `01234567-89AB-CDEF-0123-456789ABCDEF`          | Yes, and stored in lowercase |
| `0123456789abcdef0123456789abcdef`              | No                           |
| `{01234567-89ab-cdef-0123-456789abcdef}`        | No                           |
| `urn:uuid:01234567-89ab-cdef-0123-456789abcdef` | No                           |

To keep a CSV or TSV column as text, name it in
[`driver.csv.text-columns`](/docs/config#drivercsvtext-columns). Other formats have no option to
turn UUID detection off.

- **Empty values** are ingested as NULL. For CSV and TSV, you can set
  [`driver.csv.empty-as-null`](/docs/config#drivercsvempty-as-null) to `false` to keep them as empty
  strings. They still become NULL if you `--insert` them into a database with a native UUID type.
- **A value after the sample that isn't a UUID**, such as `00123`, changes the column to `text`.
  UUIDs that were already ingested stay in lowercase.

When `sq` creates a table with a `uuid` column, e.g. when ingesting, or on `--insert` into a new
table, it uses these types:

| Database       | Type                       |
| -------------- | -------------------------- |
| Postgres       | `UUID`                     |
| SQL Server     | `UNIQUEIDENTIFIER`         |
| DuckDB         | `UUID`                     |
| ClickHouse     | `UUID`                     |
| SQLite, rqlite | `UUID TEXT COLLATE NOCASE` |
| MySQL, MariaDB | `CHAR(36)`                 |
| Oracle         | `VARCHAR2(36)`             |
| BigQuery       | `STRING`                   |

MariaDB has a native `UUID` type, but `sq` doesn't use it yet.

### Date/time formats

Listed below are the various `datetime`, `date`, and `time` formats
that `sq` can detect. Note that some formats have unlisted variants
to accept timezones, or various degrees
of precision: e.g. RFC3339 can accept second precision (e.g. `2006-01-02T15:04:05`),
all the way down to nanosecond precision (`2006-01-02T15:04:05.999999999Z`).

| Kind       | Example                                                                 | Note                                                                                              |
| :--------- | ----------------------------------------------------------------------- | ------------------------------------------------------------------------------------------------- |
| `datetime` | <code>2006-01-02T15:04:05Z</code>                                       | [RFC3339](https://datatracker.ietf.org/doc/html/rfc3339)                                          |
| `datetime` | <code>Mon&nbsp;Jan&nbsp;2&nbsp;15:04:05&nbsp;2006</code>                | ANSI C                                                                                            |
| `datetime` | <code>Mon&nbsp;Jan&nbsp;&nbsp;2&nbsp;15:04:05&nbsp;MST&nbsp;2006</code> | Unix date                                                                                         |
| `datetime` | <code>Mon&nbsp;Jan&nbsp;02&nbsp;15:04:05&nbsp;-0700&nbsp;2006</code>    | Ruby date                                                                                         |
| `datetime` | <code>02&nbsp;Jan&nbsp;06&nbsp;15:04&nbsp;MST</code>                    | [RFC822](https://datatracker.ietf.org/doc/html/rfc822)                                            |
| `datetime` | <code>Monday,&nbsp;02-Jan-06&nbsp;15:04:05&nbsp;MST</code>              | [RFC850](https://datatracker.ietf.org/doc/html/rfc850)                                            |
| `datetime` | <code>Mon,&nbsp;02&nbsp;Jan&nbsp;2006&nbsp;15:04:05&nbsp;MST</code>     | [RFC1123](https://datatracker.ietf.org/doc/html/rfc1123)                                          |
| `datetime` | <code>Monday,&nbsp;January&nbsp;2,&nbsp;2006</code>                     | Excel long date                                                                                   |
| `datetime` | <code>2006-01-02&nbsp;15:04:05</code>                                   |                                                                                                   |
| `datetime` | <code>01/2/06&nbsp;15:04:05</code>                                      |                                                                                                   |
| `date`     | <code>2006-01-02</code>                                                 |                                                                                                   |
| `date`     | <code>02&nbsp;Jan&nbsp;2006</code>                                      |                                                                                                   |
| `date`     | <code>2006/01/02</code>                                                 |                                                                                                   |
| `date`     | <code>01-02-06</code>                                                   | This is _month-day-year_. Try to avoid this format due to _month-first_ vs _day-first_ confusion. |
| `date`     | <code>01-02-2006</code>                                                 | Also _month-day-year_: try to avoid.                                                              |
| `date`     | <code>02-Jan-2006</code>                                                |                                                                                                   |
| `date`     | <code>2-Jan-2006</code>                                                 |                                                                                                   |
| `date`     | <code>2-Jan-06</code>                                                   |                                                                                                   |
| `date`     | <code>Jan&nbsp;2,&nbsp;2006</code>                                      |                                                                                                   |
| `date`     | <code>Monday,&nbsp;January&nbsp;2,&nbsp;2006</code>                     |                                                                                                   |
| `date`     | <code>Mon,&nbsp;January&nbsp;2,&nbsp;2006</code>                        |                                                                                                   |
| `date`     | <code>Mon,&nbsp;Jan&nbsp;2,&nbsp;2006</code>                            |                                                                                                   |
| `date`     | <code>January&nbsp;2,&nbsp;2006</code>                                  |                                                                                                   |
| `date`     | <code>2/Jan/06</code>                                                   |                                                                                                   |
| `time`     | <code>15:04:05</code>                                                   |                                                                                                   |
| `time`     | <code>15:04</code>&nbsp;                                                |                                                                                                   |
| `time`     | <code>3:04PM</code>                                                     |                                                                                                   |
| `time`     | <code>3:04&nbsp;PM</code>                                               |                                                                                                   |
| `time`     | <code>3:04pm</code>                                                     |                                                                                                   |
| `time`     | <code>3:04&nbsp;pm</code>                                               |                                                                                                   |

#### Time zone abbreviations

In the formats that end in `MST` above, or have it before the year, `sq` knows these abbreviations:

| Abbreviation   | Offset from UTC |
| -------------- | --------------- |
| `UTC`, `GMT`   | 0               |
| `EST`, `EDT`   | -5, -4 hours    |
| `CST`, `CDT`   | -6, -5 hours    |
| `MST`, `MDT`   | -7, -6 hours    |
| `PST`, `PDT`   | -8, -7 hours    |
| `GMT+3`, `+03` | As written      |

`EST` to `PDT` are always the US time zones, as the standard for dates in email,
[RFC822](https://datatracker.ietf.org/doc/html/rfc822), defines them. So `CST` isn't the time in
China or Cuba, and `PST` isn't the time in the Philippines.

If a column has any other abbreviation, such as `IST` or `CET`, its kind is `text`, because many
abbreviations are used for more than one zone: `IST` can be the time in India, Ireland or Israel.

- **If you insert that column into an existing table,** the destination column should be text too. A
  datetime column can reject the values, or, in SQLite, store text that `sq` can't read as a date.
- **If the abbreviation first appears after the [sample](/docs/config#ingestsample-size),** dates
  that were already ingested keep their converted form, such as `2020-01-02 13:14:15-05:00`.

To avoid any doubt, write the offset in the data, such as `Mon, 02 Jan 2006 15:04:05 +0530`.

{{< alert icon="👉" >}}
If a `datetime` format does not specify a timezone/offset, the value is
ingested as [UTC](https://en.wikipedia.org/wiki/Coordinated_Universal_Time).
{{< /alert >}}

{{< alert icon="👉" >}}
Note that these date & time formats are for data ingestion. Date & time
output formats are controlled [by](/docs/config/#formatdatetime)
[config](/docs/config/#formatdate) [options](/docs/config/#formattime).
{{< /alert >}}
