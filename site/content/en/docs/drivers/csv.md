---
title: "CSV & friends"
description: "CSV & friends"
draft: false
images: []
weight: 4050
toc: true
url: /docs/drivers/csv
---

The `sq` CSV driver implements connectivity for [CSV](https://en.wikipedia.org/wiki/Comma-separated_values)
and variants, such as [TSV](https://en.wikipedia.org/wiki/Tab-separated_values), pipe-delimited, etc..

Note that the CSV data sources are read-only. That is to say, while you can query the CSV
source as if it were a SQL table, you cannot insert values into the CSV source.

## Add source

When adding a CSV source via [`sq add`](/docs/cmd/add), the location string is simply the filepath.
For example:

```shell
$ sq add ./actor.csv
@actor_csv  csv  actor.csv
```

You can also pass an absolute filepath (and, in fact, any relative path is expanded to
an absolute path when saved to `sq`'s config).

Usually you can omit the `--driver=csv` flag, because `sq` will inspect the file contents
and [detect](/docs/detect/#driver-type) that it's a CSV file. However, it's safer to
explicitly specify the flag.

```shell
sq add --driver=csv ./actor.csv
```

The same is true for TSV files. You can specify the driver explicitly:

```shell
$ sq add ./actor.tsv --driver=tsv
@actor_tsv  tsv  actor.tsv
```

But, if you omit the driver, `sq` can generally figure out that it's a TSV file.

```shell
sq add ./actor.tsv
```

{{< alert icon="👉" >}}
CSV is a [document source](/docs/source#document-source) and thus its data
is [ingested](/docs/source#ingest) and [cached](/docs/source#cache).

Note also that a CSV source is read-only; you can't [insert](/docs/output#insert)
values into the source.
{{< /alert >}}

## Monotable

`sq` considers CSV to be a _monotable_ data source (unlike, say, a Postgres data source, which
obviously can have many tables). Like all other `sq` monotable sources,
the source's data is accessed via the synthetic `.data` table. For example:

```shell
$ sq @actor_csv.data
actor_id  first_name   last_name     last_update
1         PENELOPE     GUINESS       2006-02-15T04:34:33Z
2         NICK         WAHLBERG      2006-02-15T04:34:33Z
```

## Delimiters

It's common to encounter delimiters other than comma. TSV (tab) is the most common, but other
variants exist, e.g. pipe (`a|b|c`). Use the `--driver.csv.delim` flag to specify
the delimiter. Because the delimiter is often a shell token (e.g. `|`), the `delim` option
accepts text aliases. For example:

```shell
sq add ./actor.csv --driver.csv.delim=pipe
```

The aliases are:

| Delim    | Value                     |
| -------- | ------------------------- |
| `comma`  | `,`                       |
| `space`  | <code>&nbsp;</code>       |
| `pipe`   | <code>&vert;</code>       |
| `tab`    | <code>&nbsp;&nbsp;</code> |
| `colon`  | `:`                       |
| `semi`   | `;`                       |
| `period` | `.`                       |

The option also accepts a single ASCII character, other than a double quote, CR or LF. Quote it
if it's a shell token:

```shell
sq add ./actor.csv '--driver.csv.delim=|'
```

Note:

- `comma` is the default. You generally never need to specify this.
- `tab` is the delimiter for TSV files. Because this is such a common variant, `sq` allows
  you to specify `--driver=tsv` instead. But usually `sq` will
  [detect](/docs/detect/#driver-type) that it's a TSV file.
  If no `driver.csv.delim` is set in the base config, the following are equivalent:

  ```shell
  $ sq add --driver=tsv ./actor.tsv
  $ sq add --driver=csv --driver.csv.delim=tab ./actor.tsv
  $ sq add ./actor.tsv
  ```

- The `tsv` driver honors `--driver.csv.delim`,
  [`--driver.csv.empty-as-null`](/docs/config/#drivercsvempty-as-null) and
  [`--driver.csv.text-columns`](/docs/config/#drivercsvtext-columns), and `sq add` saves them
  with a TSV source. For a TSV source, the delimiter defaults to `tab`, not `comma`.
- A `driver.csv.delim` value set in the base config, with `sq config set driver.csv.delim`,
  applies to TSV sources as well as CSV sources. To change the delimiter for CSV files only,
  set it on each source with `sq config set --src`.

## Header row

CSV files will often have a header row containing column names. If the sheet
doesn't have a header row, by default `sq` will name the columns `A`, `B`, `C`, etc.
(Note that the column naming behavior is [configurable](/docs/config/#ingestcolumnrename).)

Generally, `sq` will automatically [detect](/docs/detect)
whether or not the first row of a CSV file is a header row. If the header row detection
is having difficulty with your CSV file, you can explicitly specify that a
header row is present (or not) via [`--ingest.header`](/docs/config/#ingestheader).

```shell
# Explicitly specify that a header row exists
$ sq add --ingest.header ./actor_header.csv

# Explicitly specify no header row
$ sq add --ingest.header=false ./actor_no_header.csv
```

### Duplicate columns

If the header row has duplicate column names, the later columns are renamed.
For example, these columns:

```text
actor_id, first_name, actor_id
```

become:

```text
actor_id, first_name, actor_id_1
```

The renaming behavior is configurable via [`ingest.column.rename`](/docs/config#ingestcolumnrename).

## Column kind

When ingesting a CSV file, `sq` attempts to detect the data ["kind"](/docs/detect/#column-kind)
of each column (`int`, `float`, `text`, etc.). Thus a CSV date string such as `1989-11-09`
becomes a date in the backing DB, a number string becomes an int or float,
and various date & time values are parsed
into an appropriate DB type. See the [column kind section](/docs/detect/#column-kind)
for more on this mechanism.

If you plan to join on an ID, check whether `sq` preserves leading zeros.
For example, save these five rows as `inventory.csv`.

```csv
ExternalID,Quantity,Item
001,6,Bolt
1,14,Nut
010,6,Washer
10,14,Screw
9876543210987654,8,Pin
```

Inspect the column kinds, then query the rows to see the values after ingest.

```shell
sq inspect --json < inventory.csv
sq --json '.data' < inventory.csv
```

`sq inspect` reports `int` for both `ExternalID` and `Quantity`. The quantities
are unchanged, but `001` and `1` both become `1`, and `010` and `10` both become
`10`. That leaves only three distinct IDs across five rows. A join on `ExternalID`
would match both the bolt and the nut for ID `1`.

To keep the IDs as they are in the file, name the column in
[`driver.csv.text-columns`](/docs/config/#drivercsvtext-columns). That column is ingested as
`text`, and the kinds of the other columns are still detected.

```shell
sq inspect --json --driver.csv.text-columns=ExternalID < inventory.csv
sq --json --driver.csv.text-columns=ExternalID '.data' < inventory.csv
```

Now `ExternalID` is `text` and holds all five IDs, while `Quantity` is still `int`. To name
several columns, separate them with commas. To set the option on a source you've already added:

```shell
sq config set --src @inventory driver.csv.text-columns ExternalID
```

A name must match a column name exactly, after `ingest.column.rename`, and can't contain a
comma. Naming a column that isn't in the file is an error. So set the option on the source it
applies to, as above, rather than in the base config or as a flag on a query that reads other
CSV sources, which have different columns.
