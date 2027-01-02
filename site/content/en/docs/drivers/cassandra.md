---
title: "Cassandra"
description: "Apache Cassandra driver"
draft: false
images: []
weight: 4039
toc: true
url: /docs/drivers/cassandra
---

The `sq` Cassandra driver queries and inspects [Apache Cassandra](https://cassandra.apache.org), and
inserts into existing tables. It uses
[`cassandra-gocql-driver`](https://github.com/apache/cassandra-gocql-driver), the Apache project's
Go client.

{{< alert icon="🐥" >}}
The Cassandra driver is in beta. If you find a bug, please open an
[issue](https://github.com/neilotoole/sq/issues/new/choose).
{{< /alert >}}

{{< alert icon="👉" >}}
By default, `sq` refuses a query that has to read a whole table, unless it returns every row or is
just a `count` of the table. See [Full table scans](#full-table-scans).
{{< /alert >}}

## Add source

Use [`sq add`](/docs/cmd/add) to add a source. The location names one or more hosts and a keyspace:

```shell
$ sq add 'cassandra://sakila:p_ssW0rd@localhost/sakila' --handle @sakila/cass
@sakila/cass  cassandra  sakila@localhost/sakila

# Several nodes, so that sq can use another one if the first is down
$ sq add 'cassandra://alice@node1,node2,node3:9042/shop' -p --handle @shop

# TLS, with a private CA
$ sq add 'cassandra://alice@node1/shop?tls=true&tls_ca=/etc/ssl/cassandra-ca.pem' -p
```

The default port is `9042`. If you give several hosts, put the port after the last one: in
`node1,node2,node3:9042`, all three hosts use port `9042`. If the ports differ, give each host its
own, as in `node1:9042,node2:9043`. You can use an IPv6 address, such as `[::1]`, only if it's the
only host. Leave out the user and password if the cluster doesn't require them.

`sq` connects only to the hosts in the location, as `cqlsh` does. It doesn't look for the cluster's
other nodes, which may not be reachable from your machine, or may be in another data center.

To query another keyspace, use [`--src.schema`](/docs/source#override-the-schema):

```shell
$ sq '@shop.orders | .[0:10]' --src.schema archive
```

## Connection string

```text
cassandra://username:password@host1,host2:port/keyspace?param=value
```

| Parameter         | Default        | Description                                                                                                        |
| ----------------- | -------------- | ------------------------------------------------------------------------------------------------------------------ |
| `consistency`     | `LOCAL_QUORUM` | `LOCAL_QUORUM`, `LOCAL_ONE`, `ONE`, `TWO`, `THREE`, `QUORUM`, `EACH_QUORUM` or `ALL`. Applies to reads and writes. |
| `page_size`       | `5000`         | The number of rows that `sq` fetches at a time.                                                                    |
| `timeout`         | `1m`           | How long to wait for the response to a statement, or for a page of rows. `0` means no limit.                       |
| `tls`             | `false`        | Connect with TLS.                                                                                                  |
| `tls_ca`          |                | The path of a PEM file with the CA certificates to trust, instead of the system's.                                 |
| `tls_cert`        |                | The path of a PEM file with a client certificate. Requires `tls_key`.                                              |
| `tls_key`         |                | The path of a PEM file with the client certificate's key.                                                          |
| `tls_skip_verify` | `false`        | Don't verify the server's certificate.                                                                             |

`sq` rejects a parameter that it doesn't know. The other `tls_` parameters require `tls=true`.

## Queries

A Cassandra table's primary key starts with its _partition key_, which decides which nodes store a
row. Rows with the same partition key form a _partition_. Any other columns in the primary key are
_clustering columns_, which sort the rows within a partition.

So filter on the partition key, and Cassandra can go straight to the rows. In the `payment` table,
the partition key is `customer_id`:

```shell
$ sq '@sakila/cass.payment | where(.customer_id == 1) | count'
count
32
```

To find a table's partition key, [inspect the table](#inspect). If the key has several columns, use
`==` on each of them, joined with `&&`.

To ask for several values of one column, use `||`:

```shell
$ sq '@sakila/cass.actor | where(.actor_id == 1 || .actor_id == 2)'
actor_id  first_name  last_name  last_update
1         PENELOPE    GUINESS    2006-02-15T04:34:33Z
2         NICK        WAHLBERG   2006-02-15T04:34:33Z
```

If the key has several columns, put the `||` inside the `&&`, as in
`where(.a == 1 && (.b == 1 || .b == 2))`.

In a `join`, filter each table on its own key:

```shell
$ sq '@sakila/cass.actor:a | join(.film_actor:fa, .actor_id) | where(.a.actor_id == 1 && .fa.actor_id == 1)'
```

An outer join, such as `ljoin`, can still need a [full table scan](#full-table-scans), even with
both filters.

Column names are case-sensitive.

### Full table scans

Without a filter on the partition key or on an indexed column, Cassandra has to read the whole
table, on every node. By default, `sq` refuses a query that would do that, unless the query returns
every row or is just a `count` of the table. `cqlsh` has a similar rule: it refuses most filters
that aren't on the key or an index, unless you add `ALLOW FILTERING`.

In these examples, `actor_id` is the partition key of `actor`, and no column is indexed.

These queries run:

| Query                                                 | Why                              |
| ----------------------------------------------------- | -------------------------------- |
| `.actor`                                              | It returns every row.            |
| `.actor \| order_by(.last_name)`                      | It returns every row.            |
| `.actor \| .[0:10]`                                   | Cassandra reads only 10 rows.    |
| `.actor \| count`                                     | It's just a count of the table.  |
| `.actor \| where(.actor_id == 1)`                     | It filters on the partition key. |
| `.actor \| where(.actor_id == 1 \|\| .actor_id == 2)` | It filters on the partition key. |

These are refused:

| Query                                            | Why                                                 |
| ------------------------------------------------ | --------------------------------------------------- |
| `.actor \| where(.first_name == "TOM")`          | `first_name` isn't the key, and isn't indexed.      |
| `.actor \| where(.first_name == "TOM") \| count` | It has to read every row to find the ones to count. |
| `.actor \| where(.actor_id > 5)`                 | Cassandra can't look up a range of partition keys.  |
| `.actor \| order_by(.actor_id) \| .[0:10]`       | It has to sort every row to find the first 10.      |
| `.actor \| .last_name \| unique`                 | It has to read every row to find the unique names.  |
| `.actor \| join(.film_actor, .actor_id)`         | Neither table has a filter on its key.              |

An index doesn't help with every filter. For example, a basic index can find `==`, but not `>`. `sq`
asks Cassandra whether it can use the index, so an index works as it does in `cqlsh`.

`sq` can't filter on a `decimal` partition key, because Cassandra treats `1.5` and `1.50` as
different keys. Use [`sq sql`](#cql) to look one up.

The error names the partition key:

```shell
$ sq '@sakila/cass.actor | where(.first_name == "TOM")'
sq: @sakila/cass: scan of table "actor": disabled by option driver.cassandra.allow-full-scan
The query has to read every row of actor, but doesn't return every row. It has no usable filter on the partition key (actor_id) or an indexed column.
```

If `sq` refuses your query, you can:

- Add a filter on the partition key or an indexed column.
- Leave out the `order_by`, if you want a few rows and any will do.
- Allow the scan, if the table is small or you accept the cost:

  ```shell
  $ sq '@sakila/cass.actor | where(.first_name == "TOM")' --driver.cassandra.allow-full-scan
  actor_id  first_name  last_name  last_update
  42        TOM         MIRANDA    2006-02-15T04:34:33Z
  38        TOM         MCKELLEN   2006-02-15T04:34:33Z
  ```

To allow scans for every query of a source, set the option on the source:

```shell
$ sq config set --src @sakila/cass driver.cassandra.allow-full-scan true
```

A `count` of a whole table always runs, but it can be slow, because Cassandra still reads every row.
If it times out, raise the source's [`timeout`](#connection-string).

The rule doesn't apply to [`sq sql`](#cql), or to Cassandra's virtual tables, such as
`system_views.settings`.

### How `sq` runs a query

CQL has no joins, and it sorts only on a table's clustering columns. So `sq` runs a query in one of
two ways:

- If `sq` can write the whole query as one CQL statement, Cassandra runs all of it.
- Otherwise, `sq` reads the rows it needs with CQL, copies them to its local
  [scratch database](/docs/concepts#join-db), and runs the query there. A cross-source join works
  the same way.

Use [`--render-sql`](/docs/cmd/sq#render-sql) to see which one `sq` uses. Here, one CQL statement is
enough:

```shell
$ sq --render-sql '@sakila/cass.payment | where(.customer_id == 1) | count'
SELECT count(*) AS "count" FROM "payment" WHERE "customer_id" = 1
```

Here, Cassandra finds the customer's payments, and the scratch database sorts them:

```shell
$ sq --render-sql '@sakila/cass.payment | where(.customer_id == 1) | order_by(.amount-) | .[0:3]'
-- @sakila/cass: SELECT * FROM "payment" WHERE "customer_id" = 1
-- sqlite3:
SELECT * FROM "payment" ORDER BY "amount" DESC LIMIT 3 OFFSET 0
```

The line that starts with `-- @sakila/cass:` is the CQL. The SQL under `-- sqlite3:` runs in the
scratch database, which is SQLite. A few Cassandra values
[don't work there](#limits-of-the-scratch-database).

### CQL

[`sq sql`](/docs/cmd/sql) sends a statement to Cassandra unchanged:

```shell
$ sq sql --src @sakila/cass 'SELECT TTL(first_name), WRITETIME(first_name) FROM actor WHERE actor_id = 1'
ttl(first_name)  writetime(first_name)
NULL             1798028627886443
```

`sq sql` doesn't apply the full scan rule. To query a table of another keyspace, qualify the table's
name, or use `--src.schema`. `USE` applies to the statements after it in the same argument or
[script](#cql-scripts).

### CQL scripts

Use [`sq sql --script`](/docs/cmd/sql#sql-scripts) to run a CQL script, such as the output of
`cqlsh`'s `DESCRIBE KEYSPACE`:

```shell
$ cat shop.cql
CREATE KEYSPACE shop WITH replication = {'class': 'SimpleStrategy', 'replication_factor': 1};
USE shop;
CREATE TABLE person (id int PRIMARY KEY, name text);
BEGIN BATCH
  INSERT INTO person (id, name) VALUES (1, 'Alice');
  INSERT INTO person (id, name) VALUES (2, 'Bob');
APPLY BATCH;
SELECT * FROM person;

$ sq sql --src @sakila/cass --script shop.cql
id  name
1   Alice
2   Bob
5 statements executed
```

- A batch, from `BEGIN BATCH` to `APPLY BATCH`, is one statement.
- `USE` applies to the rest of the script. If the script creates the keyspace, the source's location
  can't name it, because it doesn't exist yet. Use a location without a keyspace, or with another
  one.
- A write with a condition, such as `INSERT ... IF NOT EXISTS`, prints a row that says whether it was
  applied.
- Commands for `cqlsh`, such as `SOURCE`, `COPY ... FROM 'a.csv'` and `CONSISTENCY`, aren't CQL, and
  fail. Set the consistency in the source's [location](#connection-string).
- If a statement fails, what ran before it stays.
- `sq` waits for each statement before it sends the next, so a script with many thousands of `INSERT`
  statements takes minutes. For a lot of data, [`--insert`](#writes) is faster.

## Writes

[`--insert`](/docs/output#insert) writes the result of a query on any source into an existing table.
`sq` can't create the table for you, because a Cassandra table needs a primary key that suits its
queries. Create it with `cqlsh`, or with [`sq sql`](#cql):

```shell
$ sq sql --src @sakila/cass 'CREATE TABLE actor_copy (actor_id int PRIMARY KEY, first_name text, last_name text, last_update timestamp)'
rows affected: unsupported

$ sq '@sakila/pg.actor' --insert @sakila/cass.actor_copy
200 rows inserted into @sakila/cass.actor_copy
```

Cassandra doesn't report how many rows a statement affects, so `sq sql` prints
`rows affected: unsupported`. The statement still ran.

- **An insert overwrites.** If a row with the same primary key exists, the insert overwrites the
  columns that you supply, and keeps the others. If several of the rows that you insert have the
  same key, the last one wins.
- **`NULL` erases.** Inserting a `NULL` erases the column's existing value. Cassandra also stores a
  marker for it, called a tombstone, and many of those can slow down later reads. To keep existing
  values, leave the column out of the query.
- **No transactions.** If an insert fails, the rows that `sq` already wrote stay in the table. The
  error says how many: `158492 rows written; 64 rows in an unconfirmed batch`. An unconfirmed row is
  one that `sq` sent, but got no answer for. You can run the insert again: each row replaces the one
  that was written before.
- **Counter tables** can't be inserted into. Cassandra only updates them.

`sq tbl copy`, `sq tbl truncate` and `sq tbl drop` don't support Cassandra. Use `sq sql` for
`TRUNCATE` and `DROP TABLE`.

### Interrupted writes

Cassandra has no way to stop a statement once the server has it. If you press `Ctrl-C` during a write,
such as an `INSERT` or a `CREATE TABLE`, `sq` waits for up to 8 seconds to find out whether it was
saved. Usually, Cassandra answers at once. Press `Ctrl-C` again to exit without waiting.

```shell
$ sq sql --src @sakila/cass 'TRUNCATE actor_copy'
^CWaiting for Cassandra to finish the statement
sq: canceled: the write may have been saved
```

- **Saved:** the output is the same as if you hadn't pressed `Ctrl-C`.
- **Not saved:** `sq` prints `canceled`. For example, Cassandra refused the statement, or `sq` hadn't
  sent it yet.
- **Not known:** `sq` prints `canceled: the write may have been saved`. Cassandra can still complete the
  statement after `sq` exits.

For a write with a condition, such as `INSERT ... IF NOT EXISTS`, `sq` always says that it may have
been saved.

## Type mapping

| Cassandra                                          | `sq` kind  | Notes                                                  |
| -------------------------------------------------- | ---------- | ------------------------------------------------------ |
| `ascii`, `text`, `varchar`, `inet`                 | `text`     |                                                        |
| `tinyint`, `smallint`, `int`, `bigint`, `counter`  | `int`      |                                                        |
| `varint`, `decimal`                                | `decimal`  | Exact                                                  |
| `float`, `double`                                  | `float`    |                                                        |
| `boolean`                                          | `bool`     |                                                        |
| `timestamp`                                        | `datetime` | In UTC. Cassandra keeps milliseconds.                  |
| `date`                                             | `date`     |                                                        |
| `time`                                             | `time`     |                                                        |
| `uuid`, `timeuuid`                                 | `uuid`     |                                                        |
| `blob`                                             | `bytes`    |                                                        |
| `duration`                                         | `text`     | As CQL writes it, such as `1y2mo3d`                    |
| `list`, `set`, `map`, `tuple`, `vector`, user type | `text`     | JSON, in the form that CQL's `fromJson` function reads |

A collection, a tuple, a vector and a value of a user-defined type are JSON:

```shell
$ sq '@sakila/cass.film | where(.film_id == 1) | .title, .special_features'
title             special_features
ACADEMY DINOSAUR  ["Behind the Scenes","Deleted Scenes"]
```

To insert one, give the same JSON text. `sq` keeps every digit of the numbers in it.

`sq` shows a tuple whose fields are all `NULL` as `NULL`.

<span id="values-that-differ-in-sqlite"></span>

## Limits of the scratch database

When `sq` runs part of a query in its [scratch database](#how-sq-runs-a-query), the rows are copied
to SQLite, which can't handle every Cassandra value.

The query fails, rather than return a wrong result, if it has to:

- **Sort or compare a `timeuuid`.** Cassandra orders a `timeuuid` by its time, but SQLite would
  order its text. So `min` and `max` always fail, and `order_by`, `<` and `>` work only if Cassandra
  can do them. That means a clustering column, with a filter on the partition key. `order_by` also
  needs that filter to match just one partition. Otherwise, use a `timestamp` column. `==` and `!=`
  work.
- **Copy a large number.** SQLite holds about 15 significant digits of a `decimal`, and 64 bits of a
  `varint`.
- **Copy a `NaN`.** SQLite has no `NaN`.

[`sq diff --data`](/docs/diff#row-matching) sorts the rows in the scratch database if both tables
have the same primary key columns, and all of them are integers. The diff then fails if any column
has a value that SQLite can't hold. With any other key, `sq` compares the rows
[by position](/docs/diff#matched-by-position). Cassandra doesn't return partitions in key order, so
a diff with another database can then show differences even if the rows are the same.

Two other values behave differently, without an error:

- **`uuid`, `inet` and collections** are sorted as text, so `10.0.0.1` comes before `9.0.0.1`.
- **`decimal`** loses its trailing zeros: `1.50` becomes `1.5`. This matters if a table has both as
  partition keys, which Cassandra allows. `unique` returns only one of them. If you insert the
  copied rows into a table with the same key, one row overwrites the other.

## Inspect

[`sq inspect`](/docs/inspect) works on a source or a table. A keyspace is a schema, and the cluster
is the only catalog.

To find a table's partition key, use YAML or JSON output, and look under `layout`. `partitioning`
has the partition key, and `sort_order` has the clustering columns, which sort the rows within a
partition:

```shell {output=yaml}
$ sq inspect @sakila/cass.film_actor --yaml
# Excerpt
layout:
  sort_order:
    - column: film_id
      direction: asc
  partitioning:
    method: value
    keys:
      - column: actor_id
```

So in `film_actor`, filter on `actor_id`. You can add a filter on `film_id`, such as
`where(.actor_id == 1 && .film_id > 500)`.

The `PK` column of `sq inspect -v`, and `primary_key` in YAML and JSON, mark both kinds of column,
but don't tell them apart.

- **Row counts** are unknown, since Cassandra can only count by reading the table: `ROWS` is empty,
  and `row_count` is `null` in JSON and YAML.
- **Columns** are in Cassandra's order: the primary key, then static columns, then the rest by name.
- **Materialized views** are listed as views.
- `sq inspect --dbprops` shows the cluster, data center, partitioner, and the keyspace's
  replication.

## Tested versions

CI tests the driver against Cassandra 5.0 and 4.1, using the
[`sakiladb/cassandra`](https://github.com/sakiladb/cassandra) images. Cassandra 3.11 and ScyllaDB
have been tried by hand, and work.

DataStax Astra DB isn't supported: it requires a
[secure connect bundle](https://docs.datastax.com/en/astra-db-serverless/databases/secure-connect-bundle.html).
