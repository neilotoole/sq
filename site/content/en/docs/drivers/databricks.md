---
title: "Databricks"
description: "Databricks driver"
draft: false
images: []
weight: 4038
toc: true
url: /docs/drivers/databricks
---

The `sq` Databricks driver connects to [SQL warehouses](https://www.databricks.com/product/databricks-sql)
to query [Unity Catalog](https://docs.databricks.com/aws/en/data-governance/unity-catalog/) data.
It uses [`databricks-sql-go`](https://github.com/databricks/databricks-sql-go), the official Go
driver, which talks to the warehouse over HTTPS.

{{< alert icon="🐥" >}}
The Databricks driver is in beta. `sq` writes to Databricks without a transaction, so a write that
fails part-way isn't rolled back: see [Writes](#writes). If you find a bug, please open an
[issue](https://github.com/neilotoole/sq/issues/new/choose).
{{< /alert >}}

{{< alert icon="👉" >}}
A SQL warehouse bills while it runs. Any `sq` command that connects to a stopped warehouse starts
it, and so does shell completion of table names. See
[Warehouse cost and cold starts](#warehouse-cost-and-cold-starts).
{{< /alert >}}

## Add source

Use [`sq add`](/docs/cmd/add) to add a source. You need three things from the Databricks
workspace:

- The warehouse's **server hostname** and **HTTP path**, from the warehouse's
  [connection details](https://docs.databricks.com/aws/en/integrations/compute-details) tab.
- A [personal access token](https://docs.databricks.com/aws/en/dev-tools/auth/pat) (PAT).
- Optionally, the catalog and schema to use.

```shell
$ sq add 'databricks://token:xxxxx@dbc-xxxxxxxx-xxxx.cloud.databricks.com:443/sql/1.0/warehouses/abcdef1234567890?catalog=main&schema=sakila' --handle @sakila/dbx
@sakila/dbx  databricks  dbc-xxxxxxxx-xxxx/main.sakila
```

The user in the location is always `token`, and the PAT is the password. `sq` lists the source as
its workspace name (the hostname without the cloud domain), followed by `catalog.schema`.

Without `--handle`, `sq` names the source after its catalog. If there's no catalog, it uses the
first label of the hostname:

```shell
$ sq add 'databricks://token:xxxxx@dbc-xxxxxxxx-xxxx.cloud.databricks.com:443/sql/1.0/warehouses/abcdef1234567890?catalog=main&schema=sakila'
@main  databricks  dbc-xxxxxxxx-xxxx/main.sakila
```

To keep the token off the command line, leave it out of the location and pass `-p`. `sq` reads the
token from `stdin`, or prompts for it:

```shell
$ sq add 'databricks://dbc-xxxxxxxx-xxxx.cloud.databricks.com:443/sql/1.0/warehouses/abcdef1234567890?catalog=main&schema=sakila' --handle @dbx_p -p
@dbx_p  databricks  dbc-xxxxxxxx-xxxx/main.sakila
```

To keep the token out of `sq`'s [config](/docs/config) file, store it as a
[secret](/docs/secrets): for example, pass `--store keyring` to `sq add`, which puts the token in
the OS keyring and writes a placeholder to the config in its place.

`sq add` connects to the warehouse to verify the source, which starts the warehouse if it's
stopped. Pass `--skip-verify` to add the source without connecting.

### Other forms

`sq add` also accepts the connection details in the forms that Databricks shows, and stores each
as a `databricks://` location.

The Go driver's DSN, with or without an `https://` prefix:

```shell
$ sq add 'token:xxxxx@dbc-xxxxxxxx-xxxx.cloud.databricks.com:443/sql/1.0/warehouses/abcdef1234567890?catalog=main&schema=sakila' --handle @dbx_raw
@dbx_raw  databricks  dbc-xxxxxxxx-xxxx/main.sakila

$ sq add 'https://token:xxxxx@dbc-xxxxxxxx-xxxx.cloud.databricks.com:443/sql/1.0/warehouses/abcdef1234567890?catalog=main&schema=sakila' --handle @dbx_https
@dbx_https  databricks  dbc-xxxxxxxx-xxxx/main.sakila
```

A JDBC URL, starting with `jdbc:databricks://` or `jdbc:spark://`:

```shell
$ sq add 'jdbc:databricks://dbc-xxxxxxxx-xxxx.cloud.databricks.com:443/sakila;transportMode=http;ssl=1;AuthMech=3;httpPath=/sql/1.0/warehouses/abcdef1234567890;ConnCatalog=main;UID=token;PWD=xxxxx' --handle @dbx_jdbc
@dbx_jdbc  databricks  dbc-xxxxxxxx-xxxx/main.sakila
```

For a JDBC URL:

- `AuthMech`, if present, must be `3` (personal access token). Any other `AuthMech` is an error.
  With no `AuthMech`, the URL is a token login, as with `AuthMech=3`.
- `UID=token` with `PWD=<PAT>` supplies the token. Without `PWD`, the source has no token, so pass
  `-p`.
- `ConnCatalog` becomes the `catalog` parameter. `ConnSchema`, or the `/<schema>` segment after
  the port, becomes the `schema` parameter.
- The other JDBC properties, such as `transportMode` and `ssl`, are ignored.

In every form, a missing port becomes `443`. If the location, DSN or JDBC `httpPath` carries the
`?o=<workspace-id>` routing key, `sq add` moves it into the HTTP path, encoded as
`%3Fo%3D<workspace-id>`.

## Authentication

Only personal access tokens (PATs) are supported in this release. OAuth (machine-to-machine or
user-to-machine) and `~/.databrickscfg` profiles aren't supported. The driver's other auth
parameters are refused:

```shell
$ sq add 'databricks://token:xxxxx@dbc-xxxxxxxx-xxxx.cloud.databricks.com:443/sql/1.0/warehouses/abcdef1234567890?catalog=main&schema=sakila&authType=OauthM2M'
sq: databricks: parameter authType isn't supported: only personal access token (PAT) authentication is supported
```

## Connection string

```text
databricks://token:<PAT>@<hostname>:443/<http-path>
databricks://token:<PAT>@<hostname>:443/<http-path>?param=value&param=value
```

The HTTP path is the warehouse's, such as `/sql/1.0/warehouses/abcdef1234567890`. A cluster's
HTTP path (`/sql/protocolv1/o/<workspace-id>/<cluster-id>`) is accepted, but isn't tested.

### Parameters

The driver forwards any parameter it doesn't recognize to the warehouse as a session setting, so
`sq` accepts only the parameters below, at their exact spelling (except `timezone`, which matches
in any case). Each may appear once, with a non-empty value.

These parameters configure the driver itself:

| Parameter                  | Value                                                                              |
| -------------------------- | ---------------------------------------------------------------------------------- |
| `catalog`                  | The catalog to use.                                                                |
| `schema`                   | The schema to use.                                                                 |
| `timeout`                  | Query timeout, in seconds.                                                         |
| `maxRows`                  | Rows per fetch.                                                                    |
| `useCloudFetch`            | `true` or `false`. See [Cloud Fetch and firewalls](#cloud-fetch-and-firewalls).    |
| `maxDownloadThreads`       | Concurrent Cloud Fetch downloads.                                                  |
| `userAgentEntry`           | Sent in the user agent. `sq` sets it to `sq` unless you do.                        |
| `enableTelemetry`          | `true` or `false`. `sq` sets it to `false` unless you do. See [Privacy](#privacy). |
| `telemetry_flush_interval` | A duration, such as `10s`.                                                         |
| `useArrowNativeDecimal`    | `true` or `false`.                                                                 |
| `enableMetricViewMetadata` | `true` or `false`.                                                                 |

These five are session settings, passed to the warehouse:

| Parameter           | Value                                                                                                                                                     |
| ------------------- | --------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `timezone`          | The session [time zone](https://docs.databricks.com/aws/en/sql/language-manual/parameters/timezone). See [Time zone](#time-zone).                         |
| `ansi_mode`         | `true` (the default) or `false`. See [ANSI mode](#ansi-mode).                                                                                             |
| `statement_timeout` | [Statement timeout](https://docs.databricks.com/aws/en/sql/language-manual/parameters/statement_timeout), in seconds.                                     |
| `use_cached_result` | `true` or `false`. Whether the warehouse may [reuse cached results](https://docs.databricks.com/aws/en/sql/language-manual/parameters/use_cached_result). |
| `query_tags`        | Tags to attach to each query. See [configuration parameters](https://docs.databricks.com/aws/en/sql/language-manual/sql-ref-parameters).                  |

Any other parameter is an error. The error doesn't name an unknown parameter:

```shell
$ sq add 'databricks://token:xxxxx@dbc-xxxxxxxx-xxxx.cloud.databricks.com:443/sql/1.0/warehouses/abcdef1234567890?catalog=main&schema=sakila&cache=true'
sq: databricks: unknown parameter

$ sq add 'databricks://token:xxxxx@dbc-xxxxxxxx-xxxx.cloud.databricks.com:443/sql/1.0/warehouses/abcdef1234567890?catalog=main&schema=sakila&ansi_mode=maybe'
sq: databricks: parameter ansi_mode has an invalid value
```

The driver's kernel parameters (`useKernel`, `warehouseId`, `tokenCache` and
`enableGeoSpatialSupport`) are refused too.

## Writes

`sq` writes to Databricks with [`--insert`](/docs/output#insert),
[`sq tbl copy`](/docs/cmd/tbl-copy), [`sq tbl truncate`](/docs/cmd/tbl-truncate) and
[`sq tbl drop`](/docs/cmd/tbl-drop). [`sq sql`](/docs/cmd/sql) sends your statement to the
warehouse as is, DDL and DML included.

```shell
$ sq '@sakila/dbx.actor | .[0:3]' --insert @sakila/dbx.actor_copy
3 rows inserted into @sakila/dbx.actor_copy

$ sq tbl copy @sakila/dbx.actor @sakila/dbx.actor_copy2
Copied table: @sakila/dbx.actor --> @sakila/dbx.actor_copy2 (200 rows copied)

$ sq tbl truncate @sakila/dbx.actor_copy2
Truncated @sakila/dbx.actor_copy2

$ sq tbl drop @sakila/dbx.actor_copy2
Dropped table @sakila/dbx.actor_copy2
```

Databricks doesn't report how many rows `TRUNCATE TABLE` removes, so `sq tbl truncate` prints no
count.

### No transactions

`sq` writes an `--insert` to Databricks in batches, without a transaction. If a batch fails, the
batches before it stay in the table, and the error says how many rows were written:

```shell
$ sq sql --src @sakila/dbx 'CREATE TABLE returned (rental_id INT, inventory_id INT, return_date TIMESTAMP NOT NULL)'
0 rows affected

$ sq '@sakila/dbx.rental | order_by(.rental_id) | .rental_id, .inventory_id, .return_date' --insert @sakila/dbx.returned
sq: insert @sakila/dbx.returned failed: insert into returned: 9999 rows written: databricks: execution error: failed to execute query: unexpected operation state ERROR_STATE: [DELTA_NOT_NULL_CONSTRAINT_VIOLATED] NOT NULL constraint violated for column: return_date.

$ sq '@sakila/dbx.returned | count'
count
9999
```

The error can say two more things:

- `N rows in an unconfirmed batch`: `sq` sent a batch, but didn't learn whether the warehouse
  wrote it, for example because the connection failed, or because the batch failed on a table that
  isn't a Delta table. Those rows may or may not be in the table.
- `the table may have been created by this command`: `--insert` created the destination table,
  which stays, with whatever rows were written.

`sq` deletes nothing after a failed write. To start over, delete the rows yourself, or drop the
table.

### Batch size

A batch holds up to 10,000 values (rows times columns), and fewer when the values are large: the
warehouse limits the combined size of a statement's parameters to 1,048,576 characters. A single
row too large for one statement fails before `sq` sends it:

```shell
$ sq sql --src @sakila/dbx --insert @sakila/dbx.big "SELECT 1 AS id, repeat('x', 1100000) AS s"
sq: insert @sakila/dbx.big failed: insert into big: 0 rows written; the table may have been created by this command: row 1 exceeds the server's parameter size limit
```

### Tables that `sq` creates

When `--insert` creates the destination table, it types each column by its
[kind](/docs/source/detect#kinds):

| Kind       | Databricks type |
| ---------- | --------------- |
| `text`     | `STRING`        |
| `int`      | `BIGINT`        |
| `float`    | `DOUBLE`        |
| `decimal`  | `DECIMAL(38,9)` |
| `bool`     | `BOOLEAN`       |
| `datetime` | `TIMESTAMP_NTZ` |
| `date`     | `DATE`          |
| `time`     | `TIME`          |
| `bytes`    | `BINARY`        |
| `uuid`     | `STRING`        |
| `null`     | `STRING`        |
| `unknown`  | `STRING`        |

So a table that `--insert` creates doesn't keep the source's own types, even from Databricks: an
`INT` becomes `BIGINT`, and a `TIMESTAMP` becomes `TIMESTAMP_NTZ`. To keep them, create the table
before the `--insert`, for example with `sq tbl copy --data=false`.

```shell
$ sq inspect -v @sakila/dbx.actor_copy
NAME        TYPE   ROWS  COLS  NAME         TYPE           PK  AUTO  FK  INDEXES  UNIQUE
actor_copy  table  3     4     actor_id     bigint
                               first_name   string
                               last_name    string
                               last_update  timestamp_ntz
```

`sq` sets no constraints, column defaults or table properties on a table it creates. In
particular, the table has no
[column mapping](https://docs.databricks.com/aws/en/delta/column-mapping), which Databricks needs
to rename a column:

```shell
$ sq sql --src @sakila/dbx 'ALTER TABLE actor_copy RENAME COLUMN first_name TO given_name'
sq: SQL stmt against @sakila/dbx failed: ALTER TABLE actor_copy RENAME COLUMN first_name TO given_name: databricks: execution error: failed to execute query: unexpected operation state ERROR_STATE: [DELTA_UNSUPPORTED_RENAME_COLUMN.ENABLE_COLUMN_MAPPING] Column rename is not supported for your Delta table. Enable Column Mapping on your Delta table with mapping mode 'name' by running:
ALTER TABLE table_name SET TBLPROPERTIES ('delta.columnMapping.mode' = 'name').
If your table is not on the required protocol version it will be upgraded. Column mapping requires at least protocol (2, 5).
```

`sq` doesn't enable column mapping, or any other table feature. Two column types also depend on a
table feature:

| Column type     | Table feature  |
| --------------- | -------------- |
| `TIMESTAMP_NTZ` | `timestampNtz` |
| `TIME`          | `timeType`     |

A table created with one of these columns has the feature. Adding such a column to a table without
the feature fails.

`TIME` is in beta on Databricks, and requires a SQL warehouse or Databricks Runtime 18 LTS or later.

### Values

`sq` converts each value it writes for its column's type:

- **`ARRAY`, `MAP`, `STRUCT` and `VARIANT`** columns are refused, before anything is written.
  `sq` reads these types as JSON text, and can write that text to a `STRING` column.
- **`GEOMETRY` and `GEOGRAPHY`** columns are refused too. `sq` reads them as WKT or EWKT text, and
  Databricks has no cast from text to these types.
- **`DECIMAL`**: Databricks rounds a number half up to the column's scale. If the rounded number
  doesn't fit the column, `sq` refuses it before it sends the batch.
- **`BINARY`** takes bytes, or text, written as its bytes. A value of any other type is refused.
- **`TIMESTAMP`** gets the value's instant, **`TIMESTAMP_NTZ`** its wall-clock time, without an
  offset, **`DATE`** its date, and **`TIME`** its time of day, truncated to the column's precision
  (at most microseconds). Text goes to the warehouse to parse, and text it can't parse is an error.
- **`STRING`**: a date-time value is written as UTC text in RFC 3339 format, such as
  `2005-05-24T22:53:30Z`, whatever the session's [time zone](#time-zone).
- **NULL** is written as NULL, never as a zero value. A NULL in a `NOT NULL` column fails with the
  warehouse's error, which names the column.
- **An empty string** is written as is to a text column, as empty bytes to a `BINARY` column, and as
  NULL to a column of any other type.

A write into an `ARRAY` column is refused:

```shell
$ sq sql --src @sakila/dbx 'CREATE TABLE tagged (id INT, tags ARRAY<STRING>)'
0 rows affected

$ sq sql --src @sakila/dbx --insert @sakila/dbx.tagged "SELECT 1 AS id, '[\"a\"]' AS tags"
sq: insert @sakila/dbx.tagged failed: insert into tagged: 0 rows written: databricks: column {tags} of type {ARRAY}: writing to ARRAY, MAP, STRUCT and VARIANT columns isn't supported
```

`9.994` rounds to `9.99`, which fits `DECIMAL(3,2)`, but `9.996` rounds to `10.00`, which doesn't:

```shell
$ sq sql --src @sakila/dbx 'CREATE TABLE amounts (amount DECIMAL(3,2))'
0 rows affected

$ sq sql --src @sakila/dbx --insert @sakila/dbx.amounts 'SELECT 9.994 AS amount'
1 row inserted into @sakila/dbx.amounts

$ sq sql --src @sakila/dbx --insert @sakila/dbx.amounts 'SELECT 9.996 AS amount'
sq: insert @sakila/dbx.amounts failed: insert into amounts: 0 rows written: databricks: column {amount} of type {DECIMAL(3,2)}: value doesn't fit

$ sq '@sakila/dbx.amounts'
amount
9.99
```

### ANSI mode

`sq` turns on [`ansi_mode`](https://docs.databricks.com/aws/en/sql/language-manual/parameters/ansi_mode)
for every session by default, so a value the warehouse can't cast to its column's type is an
error, never a silent NULL. That's also the warehouse default.

To turn it off, set the [`driver.databricks.ansi-mode`](/docs/config#driverdatabricksansi-mode)
option to `false`, for one source, all sources or one command. You can also add `ansi_mode=false` to
the location, but the option overrides it.

The flag applies only to the sources that a query reads. For an [`--insert`](/docs/output#insert)
destination, set the option in the config instead.

With `ansi_mode` off, the warehouse returns NULL for an invalid cast, and lets an integer overflow
wrap around, in a query or an `--insert`:

```shell
$ sq sql --src @sakila/dbx "SELECT CAST('abc' AS INT) AS v" --driver.databricks.ansi-mode=false
v
NULL

$ sq sql --src @sakila/dbx "SELECT CAST(12345 AS TINYINT) AS v" --driver.databricks.ansi-mode=false
v
57

$ sq config set --src @sakila/dbx driver.databricks.ansi-mode false
```

Either way, `sq` itself refuses a `DECIMAL` value that doesn't fit its column.

### `sq tbl copy`

`sq tbl copy` creates the copy with `CREATE TABLE ... LIKE`. The copy gets the source table's column
types, `NOT NULL`, comments, constraints, column defaults, table properties and column mapping.

`sq` then copies the rows with `INSERT ... SELECT`, unless you pass `--data=false`. If the `INSERT`
fails, `sq` drops the copy.

An identity column comes with its counter. Copying the rows of a table with a
`GENERATED ALWAYS AS IDENTITY` column fails, since the warehouse won't take explicit values for
it, and `sq` drops the copy; with `--data=false`, the copy succeeds. A view can't be copied.

## SQL scripts

[`sq sql --script`](/docs/cmd/sql#sql-scripts) runs a script of any length:

```shell
$ cat stock.sql
CREATE TABLE stock (item STRING, qty INT);
INSERT INTO stock VALUES ('pen', 5), ('ink', 0);
BEGIN
  DECLARE missing INT;
  SET missing = (SELECT count(*) FROM stock WHERE qty = 0);
  IF missing > 0 THEN
    UPDATE stock SET qty = 10 WHERE qty = 0;
  END IF;
  SELECT missing AS restocked;
END;
SELECT * FROM stock ORDER BY item;

$ sq sql --src @sakila/dbx --script stock.sql
restocked
1
item  qty
ink   10
pen   5
4 statements executed, 2 rows affected
```

The script runs in one session, so temporary views, variables, `USE` and `SET` apply to the
statements after them.

A [`BEGIN ... END` block](https://docs.databricks.com/aws/en/sql/language-manual/sql-ref-scripting),
or a `CREATE PROCEDURE` with one, is a single statement. The warehouse returns only the last result
of a block, and doesn't report how many rows it changed, so the `UPDATE` above isn't counted. If a
block fails, the changes that it made before that stay, unless it starts with `BEGIN ATOMIC`.

The rows that an `EXECUTE IMMEDIATE` changes are counted if its statement is a string literal, and not
if it's in a variable.

Each statement is a request to the warehouse, and one that writes typically takes a second or more. A
script with an `INSERT` for each row is slow, so put many rows in each `INSERT`.

If you stop a script with `Ctrl-C`, `sq` cancels the statement that's running. If that takes longer than
two seconds, `sq` exits anyway, and the warehouse may still complete the statement.

`PUT`, `GET` and `REMOVE`, which are for files in a volume, are an error.

### Transactions in a script

To make changes all or nothing, put them between `BEGIN TRANSACTION;` and `COMMIT;`. `BEGIN;` alone
is a syntax error on Databricks.

```shell
$ cat move.sql
CREATE OR REPLACE TABLE account (name STRING, amount INT)
  TBLPROPERTIES ('delta.feature.catalogManaged' = 'supported');
INSERT INTO account VALUES ('Alice', 50), ('Bob', 50);

BEGIN TRANSACTION;
UPDATE account SET amount = amount - 20 WHERE name = 'Alice';
UPDATE account SET amount = amount + 20 WHERE name = 'Bob';
COMMIT;

$ sq sql --src @sakila/dbx --script move.sql
6 statements executed, 4 rows affected
```

Databricks limits what a
[transaction](https://docs.databricks.com/aws/en/transactions/) can do:

- Each table that it writes to must have the `catalogManaged` table feature. A new table may have it
  even without the property above.
- `CREATE TABLE` and other DDL statements aren't allowed in it.

A script that begins a transaction but doesn't end it is an error, and its changes are undone:

```shell
$ cat open.sql
BEGIN TRANSACTION;
INSERT INTO account VALUES ('Carol', 1);

$ sq sql --src @sakila/dbx --script open.sql
sq: sql: open.sql: transaction not committed
```

## Catalogs and schemas

Databricks has a three-level namespace: `catalog.schema.table`. The location's `catalog` and
`schema` parameters set the source's catalog and schema; without them, the warehouse's defaults
apply. SLQ's [`catalog()`](/docs/query/functions#catalog) and [`schema()`](/docs/query/functions#schema) report them,
and [`--src.schema`](/docs/source#override-the-schema) overrides them for one command:

```shell
$ sq '@sakila/dbx | schema(), catalog()'
schema()  catalog()
sakila    main

$ sq --src @sakila/dbx --src.schema information_schema 'schema(), catalog()'
schema()            catalog()
information_schema  main
```

`sq inspect --catalogs` lists every catalog the token can see, the current one first.
`sq inspect --schemata` lists the schemas of the current catalog:

```shell
$ sq inspect --schemata @sakila/dbx
SCHEMA
default
information_schema
sakila
```

Databricks stores table names in lower case, and resolves a table name in any case.

In the legacy `hive_metastore` catalog, listing tables and querying them work, but inspecting a
table or schema fails: `sq inspect` reads Unity Catalog's `information_schema`, which
`hive_metastore` doesn't have.

## Type mapping

`sq` maps Databricks types to [kinds](/docs/source/detect#kinds) as follows:

| Databricks type                                    | Kind       |
| -------------------------------------------------- | ---------- |
| `TINYINT`, `SMALLINT`, `INT`, `BIGINT`             | `int`      |
| `FLOAT`, `DOUBLE`                                  | `float`    |
| `DECIMAL`                                          | `decimal`  |
| `STRING` (with any collation), `VARCHAR`, `CHAR`   | `text`     |
| `BOOLEAN`                                          | `bool`     |
| `DATE`                                             | `date`     |
| `TIME`                                             | `time`     |
| `TIMESTAMP`, `TIMESTAMP_NTZ`                       | `datetime` |
| `BINARY`                                           | `bytes`    |
| `ARRAY`, `MAP`, `STRUCT`, `VARIANT` (as JSON text) | `text`     |
| `INTERVAL`, `VOID`                                 | `text`     |
| `GEOMETRY`, `GEOGRAPHY` (as WKT or EWKT text)      | `text`     |

The table lists each type by its usual name; `sq` also recognizes the aliases Databricks accepts,
such as `INTEGER`, `LONG` and `NUMERIC`. A type `sq` doesn't recognize is read as kind
`unknown`, and `sq` logs a warning.

```shell {output=json}
$ sq sql --src @sakila/dbx --json "SELECT CAST(1.50 AS DECIMAL(10,2)) AS d, X'CAFE' AS b, array(1, 2) AS arr, map('k', 1) AS m, named_struct('x', 1, 'y', 'a') AS s, INTERVAL '1' DAY AS i"
[
  {
    "d": "1.5",
    "b": "yv4=",
    "arr": "[1,2]",
    "m": "{\"k\":1}",
    "s": "{\"x\":1,\"y\":\"a\"}",
    "i": "1 00:00:00.000000000"
  }
]
```

Inside an `ARRAY`, `MAP` or `STRUCT`, a `DATE` reads as `YYYY-MM-DD` and a `TIMESTAMP_NTZ` as
its wall clock, but a `TIMESTAMP` keeps the driver's own rendering, which isn't ISO 8601:

```shell
$ sq sql --src @sakila/dbx "SELECT array(DATE'2006-02-15') AS dates, named_struct('ts', TIMESTAMP'2006-02-15 04:34:33', 'ntz', TIMESTAMP_NTZ'2006-02-15 04:34:33') AS s"
dates           s
["2006-02-15"]  {"ts":"2006-02-15 04:34:33 +0000 UTC","ntz":"2006-02-15 04:34:33"}
```

## Time zone

The session time zone comes from the `timezone` parameter, and is UTC by default. It sets how a
`TIMESTAMP` value (with local time zone) is returned. A `DATE` reads back as the date stored,
whatever the time zone, and so does a `TIMESTAMP_NTZ`:

```shell
$ sq add 'databricks://token:xxxxx@dbc-xxxxxxxx-xxxx.cloud.databricks.com:443/sql/1.0/warehouses/abcdef1234567890?catalog=main&schema=sakila&timezone=America/Los_Angeles' --handle @dbx_la
@dbx_la  databricks  dbc-xxxxxxxx-xxxx/main.sakila

$ sq sql --src @sakila/dbx "SELECT DATE'2006-02-15' AS d, TIMESTAMP'2006-02-15 04:34:33' AS ts"
d           ts
2006-02-15  2006-02-15T04:34:33Z

$ sq sql --src @dbx_la "SELECT DATE'2006-02-15' AS d, TIMESTAMP'2006-02-15 04:34:33' AS ts"
d           ts
2006-02-15  2006-02-15T04:34:33-08:00
```

When `sq` writes a date-time value to a `STRING` column, it writes UTC text in RFC 3339 format,
so the text doesn't depend on the session time zone. Here `@dbx_tokyo` is `@sakila/dbx` with
`timezone=Asia/Tokyo`:

```shell
$ sq sql --src @sakila/dbx 'CREATE TABLE rented (rental_id INT, rental_date STRING)'
0 rows affected

$ sq '@sakila/dbx.rental | order_by(.rental_id) | .[0:1] | .rental_id, .rental_date'
rental_id  rental_date
1          2005-05-24T22:53:30Z

$ sq '@sakila/dbx.rental | order_by(.rental_id) | .[0:1] | .rental_id, .rental_date' --insert @dbx_tokyo.rented
1 row inserted into @dbx_tokyo.rented

$ sq '@sakila/dbx.rented'
rental_id  rental_date
1          2005-05-24T22:53:30Z
```

A `DATE` reads back as the date stored when results are in Arrow format, which the warehouse
normally uses. In the older row format, a date can read back wrong if it doesn't exist at local
midnight in the session time zone. An example is 2011-12-30 in `Pacific/Apia`, a skipped day.

## Inspect

[`sq inspect`](/docs/inspect) reads Unity Catalog's `information_schema`, with all of a source's
tables loaded in a few statements, whatever the number of tables:

```shell
$ sq inspect @sakila/dbx
SOURCE       DRIVER      NAME  FQ NAME      SIZE  TABLES  VIEWS  LOCATION
@sakila/dbx  databricks  main  main.sakila  -     16      7      databricks://token:xxxxx@dbc-xxxxxxxx-xxxx.cloud.databricks.com:443/sql/1.0/warehouses/abcdef1234567890?catalog=main&schema=sakila

NAME                        TYPE   ROWS   COLS
actor                       table  200    actor_id, first_name, last_name, last_update
address                     table  603    address_id, address, address2, district, city_id, postal_code, phone, last_update
category                    table  16     category_id, name, last_update
city                        table  600    city_id, city, country_id, last_update
country                     table  109    country_id, country, last_update
customer                    table  599    customer_id, store_id, first_name, last_name, email, address_id, active, create_date, last_update
film                        table  1000   film_id, title, description, release_year, language_id, original_language_id, rental_duration, rental_rate, length, replacement_cost, rating, special_features, last_update
film_actor                  table  5462   actor_id, film_id, last_update
film_category               table  1000   film_id, category_id, last_update
film_text                   table  1000   film_id, title, description
inventory                   table  4581   inventory_id, film_id, store_id, last_update
language                    table  6      language_id, name, last_update
payment                     table  16049  payment_id, customer_id, staff_id, rental_id, amount, payment_date, last_update
rental                      table  16044  rental_id, rental_date, inventory_id, customer_id, return_date, staff_id, last_update
staff                       table  2      staff_id, first_name, last_name, address_id, picture, email, store_id, active, username, password, last_update
store                       table  2      store_id, manager_staff_id, address_id, last_update
actor_info                  view          actor_id, first_name, last_name, film_info
customer_list               view          ID, name, address, zip code, phone, city, country, notes, SID
film_list                   view          FID, title, description, category, price, length, rating, actors
nicer_but_slower_film_list  view          FID, title, description, category, price, length, rating, actors
sales_by_film_category      view          category, total_sales
sales_by_store              view          store, manager, total_sales
staff_list                  view          ID, name, address, zip code, phone, city, country, SID
```

If the location's `schema` doesn't exist, `sq inspect` fails with a not-found error, as
`--src.schema` does, rather than listing an empty schema.

### Row counts

`sq` counts the rows of Delta tables only, in one statement for all of them. Counting a view, or a
table in another format, could run an expensive query, so its row count is unknown: an empty cell
in text output, and `null` in JSON and YAML.

```shell {output=json}
$ sq inspect --json @sakila/dbx.film_list | jq '{name, table_type, row_count}'
{
  "name": "film_list",
  "table_type": "view",
  "row_count": null
}
```

[`sq diff`](/docs/diff) loads each table's metadata separately. That takes a few statements per
table, including a count for a Delta table, so diffing two sources with many tables runs many more
statements than inspecting them.

When one side's [row count](#row-counts) is unknown, the diff leaves out the row count on both sides.
But if you use [`--counts`](/docs/diff#compare-row-counts) without `--schema`, an unknown count is an
error.

### Constraints

Primary keys and foreign keys in Unity Catalog are
[informational](https://docs.databricks.com/aws/en/tables/constraints): Databricks doesn't
enforce them. `sq inspect` reports them as declared. `CHECK` constraints are reported only when
you inspect a single table, such as `sq inspect @sakila/dbx.payment`, since reading them costs a
statement per table. Column defaults aren't reported.

A materialized view is reported with type `materialized_view`, and counts as a view.

### Source-level fields

| Field        | Source                                                |
| ------------ | ----------------------------------------------------- |
| `name`       | `current_catalog()`                                   |
| `catalog`    | `current_catalog()`                                   |
| `schema`     | `current_schema()`                                    |
| `user`       | `current_user()`                                      |
| `db_product` | `Databricks` followed by `db_version`, if known       |
| `db_version` | `current_version().dbsql_version`; empty on a cluster |
| `size`       | not reported: `information_schema` has no size        |

### Per-table fields

| Field       | Source                                                   |
| ----------- | -------------------------------------------------------- |
| `row_count` | `count(*)` for a Delta table; otherwise unknown (`null`) |
| `size`      | not reported                                             |

## Warehouse cost and cold starts

A SQL warehouse bills while it runs. Any `sq` command that connects to the source, including
`sq add`, [`sq ping`](/docs/cmd/ping) and shell completion of table names, starts a stopped
warehouse, which then runs until it auto-stops.

A serverless warehouse starts in seconds. A pro or classic warehouse can take minutes, which is
longer than `sq`'s default connection timeout of 10 seconds. If a connection fails because the
warehouse is starting or stopped, the error says so, for example `databricks: warehouse
abcdef1234567890 is starting`.

To wait longer for a slow warehouse, raise [`conn.open-timeout`](/docs/config#connopen-timeout) for
that source:

```shell
$ sq config set --src @sakila/dbx conn.open-timeout 5m
```

`sq ping` has its own timeout, [`ping.timeout`](/docs/config#pingtimeout).

## Cloud Fetch and firewalls

For a large result, the warehouse returns links to files in the workspace's cloud storage, and the
driver downloads them directly. Databricks calls this "Cloud Fetch".

If a firewall or proxy allows only the workspace host, those downloads fail, and so does the query.
To fetch every result through the workspace host instead, add `useCloudFetch=false` to the location.
This is slower for a large result.

## Privacy

- **Telemetry is off.** The driver can send usage telemetry to Databricks. `sq` turns it off by
  setting `enableTelemetry=false`, unless the location sets `enableTelemetry` itself.
- **Driver logs.** The driver's own log lines don't print. Warnings and errors go to `sq`'s
  [log](/docs/config#logging) as a fixed message, with only the connection and query IDs, not the
  SQL or the error text.
- **Errors** don't include the token, or the signed URLs of Cloud Fetch.

One exception: the driver reads the `DATABRICKS_LOG_LEVEL` envar when `sq` starts, before `sq`
takes over the driver's logging. Set to `info` or a more verbose level, or to a level the driver
doesn't recognize, it prints one line to `stderr`:

```shell
$ DATABRICKS_LOG_LEVEL=debug sq ping @sakila/dbx
8:31AM INF setting log level to debug
@sakila/dbx     448ms  pong
```

Unset the envar, or set it to `warn` or a less verbose level, to avoid the line.

## Tested versions

- Tested in CI against a serverless SQL warehouse on AWS running version 2026.48, with
  `databricks-sql-go` v2.1.0.
- Pro and classic warehouses aren't tested in CI.
- Real-Time warehouses aren't supported: they don't accept the protocol the driver uses, and
  connecting to one fails with an error that names the warehouse type.

## Related

- [#698](https://github.com/neilotoole/sq/issues/698): the Databricks driver.
