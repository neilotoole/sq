---
title: "BigQuery"
description: "Google BigQuery driver"
draft: false
images: []
weight: 4036
toc: true
url: /docs/drivers/bigquery
---

The `sq` BigQuery driver queries, inspects and writes to
[Google BigQuery](https://cloud.google.com/bigquery). It uses
[Google's Go client](https://github.com/googleapis/google-cloud-go).

{{< alert icon="🐥" >}}
The BigQuery driver is in beta. See [Limitations](#limitations). If you find a bug, please open an
[issue](https://github.com/neilotoole/sq/issues/new/choose).
{{< /alert >}}

{{< alert icon="👉" >}}
BigQuery bills for the data that a query reads. By default, `sq` limits each query to 10 GiB. See
[Cost](#cost).
{{< /alert >}}

## Add source

First, log in with the [`gcloud`](https://cloud.google.com/sdk/docs/install) CLI. This sets up
Google's
[application-default credentials](https://cloud.google.com/docs/authentication/application-default-credentials),
which `sq` uses:

```shell
gcloud auth application-default login
```

Then use [`sq add`](/docs/cmd/add) with the name of a project and a dataset:

```shell
$ sq add 'bigquery://my-project/sakila'
@sakila  bigquery  my-project/sakila
```

Your login doesn't choose the project or the dataset. If you don't know their names, look in the
Explorer pane of the [BigQuery console](https://console.cloud.google.com/bigquery), or list them with
the tools that come with `gcloud`. Those need a login of their own:

```shell
gcloud auth login
gcloud projects list
bq ls --project_id=my-project
```

Once you've added a source, `sq inspect --schemata` lists the other datasets in its project.

To query a dataset in someone else's project, such as one of Google's
[public datasets](https://cloud.google.com/bigquery/public-data), set `billing_project` to your own
project, which then pays for the queries:

```shell
$ sq add 'bigquery://bigquery-public-data/usa_names?billing_project=my-project'
@usa_names  bigquery  bigquery-public-data/usa_names

$ sq '@usa_names.usa_1910_2013 | group_by(.name) | .name, sum(.number):total | order_by(.total-) | .[0:3]'
name    total
James   4942431
John    4834422
Robert  4718787
```

Your login needs these [roles](https://cloud.google.com/bigquery/docs/access-control), or others
with the same permissions:

- **To query, insert or copy:** BigQuery Job User on the billing project.
- **To read:** BigQuery Data Viewer on the dataset.
- **To write:** BigQuery Data Editor on the dataset.

### Connection string

```text
bigquery://project/dataset
bigquery://project/dataset?param=value&param=value
```

| Parameter          | Value                                                                                |
| ------------------ | ------------------------------------------------------------------------------------ |
| `billing_project`  | The project that runs and pays for queries. By default, it's the location's project. |
| `credentials_file` | The path of a Google credentials file. See [Credentials file](#credentials-file).    |

Any other parameter is an error. The location doesn't include the region: `sq` gets that from the
dataset.

### Credentials file

To use a different login for one source, such as a work account beside a personal one, set
`credentials_file`:

```shell
sq add 'bigquery://my-project/sakila?credentials_file=~/keys/work.json' --handle @work
```

The file can be a `gcloud` login, a service account key or a workload identity configuration. If the
file is missing or its login fails, that's an error: `sq` doesn't fall back to your default login.

```shell
$ sq add 'bigquery://my-project/sakila?credentials_file=/etc/no-such-key.json' --handle @work
sq: ping @work: open @work with credentials file {/etc/no-such-key.json}: no such file or directory
```

- Write a `+` in the path as `%2B`.
- `sq add` expands a `~` at the start of the path, but not if it comes from a
  [placeholder](/docs/secrets), such as `${env:KEY_FILE}`.

Without `credentials_file`, Google's client uses the file that the envar
`GOOGLE_APPLICATION_CREDENTIALS` names, or else your application-default login. That's Google's
standard behavior: see
[How Application Default Credentials works](https://cloud.google.com/docs/authentication/application-default-credentials).

## Queries

SLQ and [`sq sql`](/docs/cmd/sql) work as they do with other databases, and so do joins with other
sources. If you give `sq sql` several statements, it returns the result of the last one.

### Other datasets

A project is `sq`'s [catalog](/docs/concepts#schema--catalog), and a dataset is its schema. To query
another dataset without adding a source, use [`--src.schema`](/docs/source#source-override):

```shell
$ sq --src @usa_names --src.schema samples '.shakespeare | count'
count
164656
```

If the dataset is in another project, name both. A project whose name has a hyphen needs double
quotes:

```shell
$ sq --src.schema '"bigquery-public-data".samples' '.shakespeare | count'
count
164656
```

The billing project stays the same.

In `sq sql`, for reads and writes alike, a dataset without a project is in the source's project, not
in the billing project. If the two differ, the query of a `CREATE VIEW` must name the project of each
table.

### Wildcard tables

To query a set of tables, such as `events_20260101` and `events_20260102`, use a
[wildcard](https://cloud.google.com/bigquery/docs/querying-wildcard-tables), with double quotes
around the name:

```shell
$ sq '@sakila."events_*" | where(._TABLE_SUFFIX == "20260102") | .id'
id
2
```

### Generated SQL

You may see these in the output of [`--render-sql`](/docs/cmd/sq#render-sql), in an error message or
in BigQuery's job history:

- Each table has an alias that starts with `sq_tbl_`.
- BigQuery doesn't allow a name such as `sum(.number)`, so `sq` encodes it. The results show the
  usual name.

```shell
$ sq '@usa_names.usa_1910_2013 | sum(.number)' --render-sql
SELECT CAST(sum(`number`) AS BIGNUMERIC) AS `ǃǃsumǃ28ǃ2enumberǃ29` FROM `usa_1910_2013` AS `sq_tbl_usa_1910_2013`
```

## Cost

With on-demand pricing, BigQuery
[bills](https://cloud.google.com/bigquery/docs/best-practices-costs) for all the data in the columns
that a query reads, and for at least 10 MiB per table. In most tables, a `where` or a row range such
as `.[0:10]` doesn't make a query cheaper, but selecting fewer columns does. A
[join with another source](/docs/query/joins#cross-source-joins) reads the whole BigQuery table.

### Limit

By default, BigQuery refuses a query from `sq` that would bill more than 10 GiB. It does so before
running the query, which then costs nothing. To change the limit, set the
[`driver.bigquery.max-bytes-billed`](/docs/config#driverbigquerymax-bytes-billed) option, in bytes,
for a source, for all sources, or for one command:

```shell
$ sq '@usa_names.usa_1910_2013 | where(.state == "TX") | sum(.number)' --driver.bigquery.max-bytes-billed 10485760
sq: SQL query against @usa_names failed: SELECT CAST(sum(`number`) AS BIGNUMERIC) AS `ǃǃsumǃ28ǃ2enumberǃ29` FROM `usa_1910_2013` AS `sq_tbl_usa_1910_2013` WHERE `state` = 'TX': bigquery: the query needs 67108864 bytes, which is over the limit of 10485760 bytes billed (driver.bigquery.max-bytes-billed)

# Set the limit to 100 GiB for one source
$ sq config set --src @usa_names driver.bigquery.max-bytes-billed 107374182400
```

If the option is `0`, `sq` sends no limit, and the project's own default applies, if it has one.

### What's free

`sq add`, `sq ping`, `sq inspect` and shell completion don't run queries, and cost nothing.
`--insert` is free too, apart from the query that it gets its rows from. So is `sq tbl copy` of a
regular table, but copying a view, an external table or a snapshot runs a query. BigQuery bills
separately for storage.

If you interrupt a query, `sq` asks BigQuery to cancel it. BigQuery can still bill for a canceled
query.

## Writes

`sq` writes to BigQuery with [`--insert`](/docs/output#insert), [`sq tbl copy`](/docs/cmd/tbl-copy),
[`sq tbl truncate`](/docs/cmd/tbl-truncate), [`sq tbl drop`](/docs/cmd/tbl-drop) and
[`sq sql`](/docs/cmd/sql):

```shell
$ sq '@usa_names.usa_1910_2013 | group_by(.name) | .name, sum(.number):total | order_by(.total-) | .[0:3]' --insert @sakila.top_names
3 rows inserted into @sakila.top_names

$ sq tbl copy @sakila.top_names @sakila.top_names_copy
Copied table: @sakila.top_names --> @sakila.top_names_copy (3 rows copied)

$ sq tbl truncate @sakila.top_names_copy
Truncated 3 rows from @sakila.top_names_copy

$ sq tbl drop @sakila.top_names_copy
Dropped table @sakila.top_names_copy
```

### Failed inserts

An `--insert` is a single load job, so BigQuery writes all of the rows or none of them. `sq` refuses
a number that has more digits than an `INT64`, `NUMERIC` or `BIGNUMERIC` column can hold, which
BigQuery would otherwise round:

```shell
$ sq sql --src @sakila 'CREATE TABLE amounts (id INT64, amount NUMERIC(5, 2))'
0 rows affected

$ sq sql --src @sakila --insert @sakila.amounts 'SELECT 1 AS id, 1.234 AS amount'
sq: insert @sakila.amounts failed: insert into amounts: 0 rows written: row 1: bigquery: column {amount} of type NUMERIC(5,2): value {1.234} doesn't fit NUMERIC(5,2)
```

- If the error says `0 rows written`, and doesn't mention an unconfirmed batch, nothing was written.
  You can run the command again.
- If the error mentions an unconfirmed batch, `sq` couldn't find out whether BigQuery wrote the rows.
  Check the table before you try again, or you could insert them twice.
- If the command created the table, the table stays.

### Tables that `sq` creates

When `--insert` creates the destination table, it types each column by its
[kind](/docs/detect#kinds):

| Kind                                | BigQuery type |
| ----------------------------------- | ------------- |
| `text`, `uuid`, `null` or `unknown` | `STRING`      |
| `int`                               | `INT64`       |
| `float`                             | `FLOAT64`     |
| `decimal`                           | `BIGNUMERIC`  |
| `bool`                              | `BOOL`        |
| `datetime`                          | `DATETIME`    |
| `date`                              | `DATE`        |
| `time`                              | `TIME`        |
| `bytes`                             | `BYTES`       |

- **Decimals:** a `BIGNUMERIC` holds up to 38 digits after the decimal point. A number with more is
  an error.
- **Floats:** a `FLOAT64` column gets the nearest value that it can hold.
- **Times:** digits finer than a microsecond are dropped. A `DATETIME` gets the time in UTC, because
  it has no time zone of its own.

### Column names

BigQuery doesn't allow some characters, such as `$`, `(` and `.`, in a column name. When `sq`
creates a table, it replaces each one with `_`, adds a number if two names are then the same, and
keeps the original name in the column's description. Given this `orders.csv`:

```csv
Order ID,Price ($),Price (€)
1,9.99,9.25
2,20.00,18.50
```

The columns are:

```shell
$ sq add orders.csv
@orders  csv  orders.csv

$ sq '@orders.data' --insert @sakila.orders
2 rows inserted into @sakila.orders

$ sq '@sakila.orders'
Order ID  Price ___  Price ____1
1         9.99       9.25
2         20         18.5

$ sq inspect @sakila.orders --json | jq -c '.columns[] | [.name, .comment]'
["Order ID",null]
["Price ___","Price ($)"]
["Price ____1","Price (€)"]
```

A later insert into the table uses the descriptions, so the same file still goes into the right
columns. An insert matches columns by name, not by position.

## Type mapping

`sq` maps BigQuery types to [kinds](/docs/detect#kinds) as follows:

| BigQuery type                    | Kind       | Notes                                                       |
| -------------------------------- | ---------- | ----------------------------------------------------------- |
| `INT64`                          | `int`      |                                                             |
| `FLOAT64`                        | `float`    |                                                             |
| `NUMERIC`, `BIGNUMERIC`          | `decimal`  |                                                             |
| `STRING`                         | `text`     |                                                             |
| `BYTES`                          | `bytes`    |                                                             |
| `BOOL`                           | `bool`     |                                                             |
| `DATE`                           | `date`     |                                                             |
| `TIME`                           | `time`     |                                                             |
| `DATETIME`, `TIMESTAMP`          | `datetime` | Both read as UTC. A `DATETIME` has no time zone of its own. |
| `ARRAY`, `STRUCT`, `JSON`        | `text`     | JSON text.                                                  |
| `INTERVAL`, `GEOGRAPHY`, `RANGE` | `text`     | BigQuery's own text form.                                   |

```shell
$ sq sql --src @sakila --json "SELECT [1, 2] AS arr, STRUCT(1 AS x, 'a' AS y) AS s, INTERVAL 90 MINUTE AS i, ST_GEOGPOINT(-122.4, 37.8) AS g"
[
  {
    "arr": "[1, 2]",
    "s": "{\"x\": 1, \"y\": \"a\"}",
    "i": "0-0 0 1:30:0",
    "g": "POINT(-122.4 37.8)"
  }
]
```

To insert into a column of one of these `text` types, other than `RANGE`, give the same text.

`sum` converts its result to a decimal, as on other databases. `_sum` is BigQuery's own function, so
the type of its result depends on the column: for an `INT64` column, it's an `int`.

## Inspect

[`sq inspect`](/docs/inspect) works on a source or a table:

```shell
$ sq inspect @usa_names
SOURCE      DRIVER    NAME                  FQ NAME                         SIZE  TABLES  VIEWS  LOCATION
@usa_names  bigquery  bigquery-public-data  bigquery-public-data.usa_names  -     2       0      bigquery://bigquery-public-data/usa_names?billing_project=my-project

NAME              TYPE   ROWS     COLS
usa_1910_2013     table  5552452  state, gender, year, name, number
usa_1910_current  table  6311504  state, gender, year, name, number
```

- **Version:** BigQuery has no server version, so `db_version` is empty.
- **Row counts:** a view's row count is unknown: `ROWS` is empty, and `row_count` is `-1` in JSON
  and YAML. A table's row count leaves out rows that were streamed in very recently.
- **Foreign keys:** when you inspect a single table, `sq` doesn't list the foreign keys of other
  tables that refer to it. Inspect the source to see those.
- **Keys** are shown as declared. BigQuery
  [doesn't enforce them](https://cloud.google.com/bigquery/docs/primary-foreign-keys).

## Shell completion

Listing a BigQuery source's tables takes about 0.8 seconds. By default,
[shell completion](/docs/cmd/completion) gives up after 0.5 seconds, and offers no table names. To
give it more time:

```shell
$ sq config set shell-completion.timeout 2s
```

## Limitations

In `sq`:

- `sq` can't insert into a table that has a `RANGE` column.
- Large results are slower to read than with tools that use BigQuery's Storage Read API.
- `sq diff --data` [matches rows](/docs/diff#row-matching) by primary key only if every key column is
  a non-null integer. As BigQuery doesn't enforce keys, a table with duplicate keys can show
  differences that aren't there. If the rows of two BigQuery tables can't be matched by key, `sq`
  sorts them, which can fail if the tables are very large.

In BigQuery:

- It [limits](https://cloud.google.com/bigquery/quotas) how often you can change one table within a
  few seconds.
- It can't [update or delete](https://cloud.google.com/bigquery/docs/data-manipulation-language)
  some rows that another tool streamed in recently.

## Tested versions

BigQuery is hosted, and has no version. CI tests the driver against datasets in the `US` region.

## Related

- [#85](https://github.com/neilotoole/sq/issues/85): the BigQuery driver.
