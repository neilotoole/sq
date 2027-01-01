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

First, log in with the [`gcloud`](https://cloud.google.com/sdk/docs/install) CLI. `sq` uses this
login, which Google calls your
[application-default credentials](https://cloud.google.com/docs/authentication/application-default-credentials):

```shell
$ gcloud auth application-default login
```

Then use [`sq add`](/docs/cmd/add) with the name of a project and a dataset:

```shell
$ sq add 'bigquery://my-project/sakila' --handle @sakila/bq
@sakila/bq  bigquery  my-project/sakila
```

If you don't know the names, look in the Explorer pane of the
[BigQuery console](https://console.cloud.google.com/bigquery). Once you've added a source,
`sq inspect --schemata` lists the datasets in its project that you have access to.

You can also list projects and datasets with Google's `gcloud` and `bq` commands. They use a
separate login, which `sq` doesn't need:

```shell
$ gcloud auth login
$ gcloud projects list
$ bq ls --project_id=my-project
```

### Public datasets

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

### Permissions

Your login needs these [roles](https://cloud.google.com/bigquery/docs/access-control), or others
with the same permissions:

| Role                 | ID                          | Grant it on         | Needed to                               |
| -------------------- | --------------------------- | ------------------- | --------------------------------------- |
| BigQuery Job User    | `roles/bigquery.jobUser`    | The billing project | Run queries, and write with `sq`        |
| BigQuery Data Viewer | `roles/bigquery.dataViewer` | The dataset         | Read its tables                         |
| BigQuery Data Editor | `roles/bigquery.dataEditor` | The dataset         | Read, write, create and drop its tables |

To query a table, you need Job User, and either Data Viewer or Data Editor. For a public dataset,
you need only Job User on your own project.

`sq add` and `sq inspect` work without Job User, and don't check the billing project. If there's a
mistake in `billing_project`, you find out when you run a query.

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
$ sq add 'bigquery://my-project/sakila?credentials_file=~/keys/work.json' --handle @work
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
`GOOGLE_APPLICATION_CREDENTIALS` names, or else your application-default login. If there's no
login, and `sq` is running on Google Cloud, it uses the machine's service account. That's Google's
standard behavior: see
[How Application Default Credentials works](https://cloud.google.com/docs/authentication/application-default-credentials).

## Queries

SLQ and [`sq sql`](/docs/cmd/sql) work as they do with other databases, and so do joins with other
sources. If you give `sq sql` several statements, it runs them as a [script](#sql-scripts), and
prints the result of each.

### Other datasets

A project is `sq`'s [catalog](/docs/concepts#schema--catalog), and a dataset is its schema. To query
another dataset without adding a source, use [`--src.schema`](/docs/source#override-the-schema):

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

In `sq sql`, you can also name the dataset in the SQL. If you leave out the project, BigQuery uses
the source's project, for reads and writes alike, even if the billing project is a different one.
For example, `samples.shakespeare` here is in `bigquery-public-data`:

```shell
$ sq sql --src @usa_names 'SELECT count(*) AS n FROM samples.shakespeare'
n
164656
```

So to create something in your own project from `@usa_names`, name your project. A `CREATE VIEW`
statement must also name the project of each table that the view reads:

```shell
$ sq sql --src @usa_names 'CREATE VIEW `my-project`.sakila.names AS SELECT DISTINCT name FROM `bigquery-public-data`.usa_names.usa_1910_2013'
0 rows affected
```

### Wildcard tables

To query a set of tables, such as `events_20260101` and `events_20260102`, use a
[wildcard](https://cloud.google.com/bigquery/docs/querying-wildcard-tables), with double quotes
around the name:

```shell
$ sq '@sakila/bq."events_*" | where(._TABLE_SUFFIX == "20260102") | .id'
id
2
```

## Cost

With on-demand pricing, BigQuery
[bills](https://cloud.google.com/bigquery/docs/best-practices-costs) for all the data in the columns
that a query reads, and for at least 10 MiB per table. So to make a query cheaper, select fewer
columns. In most tables, a `where` or a row range doesn't help:

| Query                                     | Data billed |
| ----------------------------------------- | ----------- |
| `.usa_1910_2013`                          | 164 MiB     |
| `.usa_1910_2013 \| .[0:10]`               | 164 MiB     |
| `.usa_1910_2013 \| where(.state == "TX")` | 164 MiB     |
| `.usa_1910_2013 \| .name`                 | 42 MiB      |
| `.usa_1910_2013 \| count`                 | None        |

There are some exceptions:

- **[Partitioned](https://cloud.google.com/bigquery/docs/partitioned-tables) tables:** a `where` on
  the partitioning column can make a query much cheaper.
- **[Clustered](https://cloud.google.com/bigquery/docs/clustered-tables) tables:** a `where` on the
  clustering column can help, and so can a row range.
- **[Wildcard tables](#wildcard-tables):** a `where` on `_TABLE_SUFFIX` limits which tables are
  read.

Two commands always read whole tables:

- **A [join with another source](/docs/query/joins#cross-source-joins)** reads every column of each
  BigQuery table, whatever you select or filter.
- **[`sq diff --data`](/docs/diff#--data)** reads both tables, even if it stops after a few
  differences.

### Check the size of a query

To see how much data a query would bill, set the [limit](#limit) to one byte. BigQuery refuses the
query, which costs nothing, and the error gives the size:

```shell
$ sq '@usa_names.usa_1910_2013 | .name' --driver.bigquery.max-bytes-billed 1
sq: SQL query against @usa_names failed: SELECT `name` FROM `usa_1910_2013` AS `sq_tbl_usa_1910_2013`: bigquery: the query needs 44040192 bytes, which is over the limit of 1 bytes billed (driver.bigquery.max-bytes-billed)
```

That's 42 MiB. For a clustered table, the query may bill less than the error says.

Use this only for a single query that reads data. The limit doesn't stop anything that BigQuery
wouldn't bill for. For example, a query with a cached result still runs, and with `--insert`, its
rows are inserted. `DROP TABLE` still drops the table.

### Limit

By default, `sq` sets a limit of 10 GiB. Before it runs a query, BigQuery estimates how much the
query would bill, and refuses it if that's over the limit. A refused query costs nothing. For a
clustered table, the estimate can be too high.

The limit applies to each query that `sq` sends. A join with another source sends one query for
each BigQuery table. A [script](#sql-scripts) sends each statement as a query. The statements in a
`BEGIN ... END` block share one limit.

To change the limit, set the
[`driver.bigquery.max-bytes-billed`](/docs/config#driverbigquerymax-bytes-billed) option, in bytes,
for a source or for all sources. With `sq` and `sq sql`, you can also set it for one command:

```shell
# Set the limit to 100 GiB for one source
$ sq config set --src @usa_names driver.bigquery.max-bytes-billed 107374182400

# Set it for one command
$ sq '@usa_names.usa_1910_2013 | .name' --driver.bigquery.max-bytes-billed 107374182400
```

If the option is `0`, `sq` sends no limit, and the project's own default applies, if it has one.

### What's free

Google doesn't charge for the first 1 TiB of on-demand queries that a billing account runs each
month. See [BigQuery pricing](https://cloud.google.com/bigquery/pricing).

`sq add`, `sq ping`, `sq inspect` and shell completion don't run queries, and cost nothing.
`--insert` is free too, apart from the query that it gets its rows from. So is `sq tbl copy` of a
regular table, but copying a view, an external table or a snapshot runs a query. BigQuery bills
separately for storage.

If you interrupt a query, `sq` asks BigQuery to cancel it, which can take up to 5 seconds. BigQuery can still bill for a canceled
query.

## Writes

`sq` writes to BigQuery with [`--insert`](/docs/output#insert), [`sq tbl copy`](/docs/cmd/tbl-copy),
[`sq tbl truncate`](/docs/cmd/tbl-truncate), [`sq tbl drop`](/docs/cmd/tbl-drop) and
[`sq sql`](/docs/cmd/sql):

```shell
$ sq '@usa_names.usa_1910_2013 | group_by(.name) | .name, sum(.number):total | order_by(.total-) | .[0:3]' --insert @sakila/bq.top_names
3 rows inserted into @sakila/bq.top_names

$ sq tbl copy @sakila/bq.top_names @sakila/bq.top_names_copy
Copied table: @sakila/bq.top_names --> @sakila/bq.top_names_copy (3 rows copied)

$ sq tbl truncate @sakila/bq.top_names_copy
Truncated 3 rows from @sakila/bq.top_names_copy

$ sq tbl drop @sakila/bq.top_names_copy
Dropped table @sakila/bq.top_names_copy
```

### Failed inserts

An `--insert` is a single load job, so BigQuery writes all of the rows or none of them. `sq`
refuses a number that an `INT64`, `NUMERIC` or `BIGNUMERIC` column can't hold exactly, rather than
let BigQuery round it:

```shell
$ sq sql --src @sakila/bq 'CREATE TABLE amounts (id INT64, amount NUMERIC(5, 2))'
0 rows affected

$ sq sql --src @sakila/bq --insert @sakila/bq.amounts 'SELECT 1 AS id, 1.234 AS amount'
sq: insert @sakila/bq.amounts failed: insert into amounts: 0 rows written: row 1: bigquery: column {amount} of type NUMERIC(5,2): value {1.234} doesn't fit NUMERIC(5,2)
```

- If BigQuery refuses the job because there are too many at once, `sq` tries again for up to 30
  seconds. It can't do that for an insert of more than 16 MB that's refused after its upload has
  started.
- If the error says `0 rows written`, and doesn't mention an unconfirmed batch, nothing was written.
  You can run the command again.
- If the error mentions an unconfirmed batch, `sq` couldn't find out whether BigQuery wrote the rows.
  Check the table before you try again, or you could insert them twice.
- If the command created the table, the table stays.

### Tables that `sq` creates

When `--insert` creates the destination table, it types each column by its
[kind](/docs/source/detect#kinds):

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

$ sq '@orders.data' --insert @sakila/bq.orders
2 rows inserted into @sakila/bq.orders

$ sq '@sakila/bq.orders'
Order ID  Price ___  Price ____1
1         9.99       9.25
2         20         18.5
```

Each renamed column has its original name in its description:

```shell {output=json}
$ sq inspect @sakila/bq.orders --json | jq -c '.columns[] | [.name, .comment]'
["Order ID",null]
["Price ___","Price ($)"]
["Price ____1","Price (€)"]
```

A later insert into the table uses the descriptions, so the same file still goes into the right
columns. An insert matches columns by name, not by position.

## Type mapping

`sq` maps BigQuery types to [kinds](/docs/source/detect#kinds) as follows:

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

```shell {output=json}
$ sq sql --src @sakila/bq --json "SELECT [1, 2] AS arr, STRUCT(1 AS x, 'a' AS y) AS s, INTERVAL 90 MINUTE AS i, ST_GEOGPOINT(-122.4, 37.8) AS g"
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
- **Row counts:** a view's row count is unknown: `ROWS` is empty, and `row_count` is `null` in JSON
  and YAML. A table's row count leaves out rows that were streamed in very recently.
- **Foreign keys:** when you inspect a single table, `sq` doesn't list the foreign keys of other
  tables that refer to it. Inspect the source to see those.
- **Keys** are shown as declared. BigQuery
  [doesn't enforce them](https://cloud.google.com/bigquery/docs/primary-foreign-keys).

## SQL scripts

[`sq sql --script`](/docs/cmd/sql#sql-scripts) runs a script of any length:

```shell
$ cat stock.sql
CREATE TABLE stock (item STRING, qty INT64);
INSERT INTO stock VALUES ('pen', 5), ('ink', 0);
DECLARE missing INT64;
BEGIN
  SET missing = (SELECT COUNT(*) FROM stock WHERE qty = 0);
  IF missing > 0 THEN
    UPDATE stock SET qty = 10 WHERE qty = 0;
  END IF;
  SELECT missing AS restocked;
END;
SELECT * FROM stock ORDER BY item;

$ sq sql --src @sakila/bq --script stock.sql
restocked
1
item  qty
ink   10
pen   5
5 statements executed, 3 rows affected
```

The script runs in one [session](https://cloud.google.com/bigquery/docs/sessions-intro), so
variables, temporary tables and functions, and settings such as `SET @@time_zone` apply to the
statements after them. `sq` ends the session when the script ends. A session is in one region. If
your source names no dataset, BigQuery chooses the region from the first statement.

A [`BEGIN ... END` block](https://cloud.google.com/bigquery/docs/reference/standard-sql/procedural-language),
or an `IF`, `CASE`, `LOOP`, `WHILE`, `REPEAT` or `FOR` statement, is a single statement to `sq`. It
returns only the result of its last statement. If that's not a query, but an `INSERT` or a
`CREATE TABLE`, for example, the block shows no rows, even if there's a query before it. If a block
fails, the changes that it made before that stay.

`sq` sends the statements one at a time, so some things differ from running the whole script in
BigQuery's console:

- **`RETURN` outside a procedure is an error.** BigQuery would end only that statement, and the rest
  of the script would still run.
- **`@@row_count`** and the other [system variables](https://cloud.google.com/bigquery/docs/reference/system-variables)
  about the previous statement are `NULL`, except within a block.
- **A syntax error** stops the script only when `sq` gets to that statement. BigQuery's console finds
  it before anything runs.
- **`DECLARE`** can be anywhere in the script, and not only at its start.

Each statement takes a second or so, and often two if it writes. A script with an `INSERT` for each
row is slow, so put many rows in each `INSERT`.

BigQuery also [limits](https://cloud.google.com/bigquery/quotas) how often a table can be created or
altered, to about five times in ten seconds. If it refuses a statement for that reason, `sq` waits
and sends it again, for up to 30 seconds. So 15 `ALTER TABLE` statements for one table take about
half a minute. It's faster to put several changes in each. `sq` can't send a `BEGIN ... END` block
again, because part of it has run, so that fails with
`too many table update operations for this table`.

### Transactions in a script

To make changes all or nothing, put them between `BEGIN TRANSACTION;` and `COMMIT TRANSACTION;`:

```shell
$ cat move.sql
CREATE OR REPLACE TABLE account (name STRING, amount INT64);
INSERT INTO account VALUES ('Alice', 50), ('Bob', 50);

BEGIN TRANSACTION;
UPDATE account SET amount = amount - 20 WHERE name = 'Alice';
UPDATE account SET amount = amount + 20 WHERE name = 'Bob';
COMMIT TRANSACTION;

$ sq sql --src @sakila/bq --script move.sql
6 statements executed, 4 rows affected
```

A [transaction](https://cloud.google.com/bigquery/docs/transactions) can't have `CREATE TABLE` or
other DDL statements, except for temporary tables and functions.

A script that begins a transaction but doesn't end it is an error, and its changes are undone:

```shell
$ cat open.sql
BEGIN TRANSACTION;
INSERT INTO account VALUES ('Carol', 1);

$ sq sql --src @sakila/bq --script open.sql
sq: sql: open.sql: transaction not committed
```

### Interrupted writes

If you stop a write with `Ctrl-C`, `sq` asks BigQuery to cancel it, and then waits for up to 8 seconds
to find out whether it was saved. That can be too late to stop it, and then all of it is saved.
Press `Ctrl-C` again to exit without waiting.

```shell
$ sq sql --src @sakila/bq 'INSERT INTO account SELECT * FROM big_table'
^CWaiting for BigQuery to confirm the write
sq: canceled
```

- **Saved:** the output is the same as if you hadn't stopped it.
- **Not saved:** `sq` prints `canceled`.
- **Not known:** `sq` prints `canceled: the write may have been saved`. For `--insert`, it prints the
  number of rows in an `unconfirmed batch`.

`sq` runs `CALL`, `BEGIN...END` and `EXECUTE IMMEDIATE` as queries, because they can return rows. If you
stop one of those, `sq` cancels it, but doesn't wait to find out what it saved, so it always says that
the write may have been saved. With `--output`, it says that too if you stop a write before the file is
in place, and the file isn't written.

### Interrupted scripts

If you stop a script with `Ctrl-C`, `sq` cancels the statement that's running, and tries to end the
session. BigQuery can take several seconds to stop a statement, and can't end the session until it
has. `sq` doesn't wait that long, so the session may stay open. BigQuery ends it after 24 hours
without use.

That matters only if a transaction was open: its changes aren't kept, but until the session ends,
an `UPDATE` of the same table waits or fails. To end the session yourself, find its ID, with your
dataset's region in place of `us`:

```sql
SELECT session_id, creation_time
FROM `region-us`.INFORMATION_SCHEMA.SESSIONS_BY_USER
WHERE is_active
ORDER BY creation_time DESC;

CALL BQ.ABORT_SESSION('my_session_id');
```

The list can include sessions that have already ended. Ending one again does no harm.

## Shell completion

By default, [shell completion](/docs/cmd/completion) gives up after 0.5 seconds. Listing a BigQuery
source's tables usually takes longer than that, so completion offers no table names. To give it more
time:

```shell
$ sq config set shell-completion.timeout 2s
```

## Limitations

In `sq`:

- `sq` can't insert into a table that has a `RANGE` column.
- Large results are slower to read than with tools that use BigQuery's Storage Read API.
- `sq diff --data` can show differences that aren't there if a table has duplicate primary keys,
  which BigQuery allows. If `sq` has to sort the rows, the diff can fail on very large tables. See
  [BigQuery tables](/docs/diff#clickhouse-tables) and [row matching](/docs/diff#row-matching).

In BigQuery:

- It [limits](https://cloud.google.com/bigquery/quotas) how often you can change one table within a
  few seconds.
- It can't [update or delete](https://cloud.google.com/bigquery/docs/data-manipulation-language)
  some rows that another tool streamed in recently.

## Generated SQL

You may see these in the output of [`--render-sql`](/docs/cmd/sq#render-sql), in an error message or
in BigQuery's job history:

- Each table has an alias that starts with `sq_tbl_`.
- BigQuery doesn't allow a name such as `sum(.number)`, so `sq` encodes it. The results show the
  usual name.

```shell
$ sq '@usa_names.usa_1910_2013 | sum(.number)' --render-sql
SELECT CAST(sum(`number`) AS BIGNUMERIC) AS `ǃǃsumǃ28ǃ2enumberǃ29` FROM `usa_1910_2013` AS `sq_tbl_usa_1910_2013`
```

## Tested versions

BigQuery is hosted, and has no version. CI tests the driver against datasets in the `US` region.
