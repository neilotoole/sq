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
By default, `sq` refuses a query that has to read a whole table, unless it returns every row or only
counts them. See [Full table scans](#full-table-scans).
{{< /alert >}}

## Add source

Use [`sq add`](/docs/cmd/add) to add a source. The location names one or more hosts and a keyspace:

```shell
$ sq add 'cassandra://sakila:p_ssW0rd@localhost/sakila' --handle @sakila_cass
@sakila_cass  cassandra  sakila@localhost/sakila

# Several nodes, so that sq can use another one if the first is down
$ sq add 'cassandra://alice@node1,node2,node3:9042/shop' -p --handle @shop

# TLS, with a private CA
$ sq add 'cassandra://alice@node1/shop?tls=true&tls_ca=/etc/ssl/cassandra-ca.pem' -p
```

The default port is `9042`. If you give several hosts, put the port after the last one. A host
without a port has the port of the next host that has one. An IPv6 address, such as `[::1]`, works
only as the only host. Leave out the user and password if the
cluster doesn't require them.

`sq` connects only to the hosts in the location, as `cqlsh` does. It doesn't look for the cluster's
other nodes, which may not be reachable from your machine, or may be in another data center.

To query another keyspace, use [`--src.schema`](/docs/source#source-override):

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

CQL can't express most SLQ queries. It has no joins, and it sorts only on a table's clustering
columns. So `sq` runs a query in one of two ways:

- If CQL can do everything in the query, `sq` sends it as one CQL statement.
- Otherwise, `sq` reads the rows it needs with CQL, copies them to its local
  [scratch database](/docs/concepts#join-db), and runs the query there. A cross-source join works
  the same way.

You don't have to choose. Use [`--render-sql`](/docs/cmd/sq#render-sql) to see what `sq` does. Here,
one CQL statement is enough:

```shell
$ sq --render-sql '@sakila_cass.payment | where(.customer_id == 1) | count'
SELECT count(*) AS "count" FROM "payment" WHERE "customer_id" = 1
```

Here, Cassandra finds the customer's payments, and the scratch database sorts them:

```shell
$ sq --render-sql '@sakila_cass.payment | where(.customer_id == 1) | order_by(.amount-) | .[0:3]'
-- @sakila_cass: SELECT * FROM "payment" WHERE "customer_id" = 1
-- sqlite3:
SELECT * FROM "payment" ORDER BY "amount" DESC LIMIT 3 OFFSET 0
```

The line that starts with `-- @sakila_cass:` is the CQL. The SQL under `-- sqlite3:` runs in the
scratch database.

`sq` sends Cassandra the filters that it can use: comparisons (`==`, `<`, `<=`, `>`, `>=`) with a
value, combined with `&&`, or with `||` for several values of one column.

Column names are case-sensitive.

### Full table scans

Unless a query has an `==` filter on every column of the partition key, or a filter on an indexed
column, Cassandra has to read the whole table, on every node. `cqlsh` refuses such a query unless it
says `ALLOW FILTERING`. `sq` applies one rule to every query: by default, it refuses one that has to
read a whole table but doesn't return every row. The one exception is a plain `count` of a table.

In these examples, `actor_id` is the partition key of `actor`:

| Query                                                                                         | Default                                 |
| --------------------------------------------------------------------------------------------- | --------------------------------------- |
| `.actor`                                                                                      | Runs. You asked for every row.          |
| `.actor \| order_by(.last_name)`                                                              | Runs. It also returns every row.        |
| `.actor \| .[0:10]`                                                                           | Runs, and reads only 10 rows.           |
| `.actor \| order_by(.actor_id) \| .[0:10]`                                                    | Refused. It has to sort every row.      |
| `.actor \| where(.actor_id == 1)`                                                             | Runs. Cassandra looks up the key.       |
| `.actor \| where(.first_name == "TOM")`                                                       | Refused, unless `first_name` is indexed |
| `.actor \| count`                                                                             | Runs. Cassandra counts the rows.        |
| `.actor \| where(.first_name == "TOM") \| count`                                              | Refused, unless `first_name` is indexed |
| `.actor \| .last_name \| unique`                                                              | Refused                                 |
| `.actor \| join(.film_actor, .actor_id)`                                                      | Refused                                 |
| `.actor:a \| join(.film_actor:fa, .actor_id) \| where(.a.actor_id == 1 && .fa.actor_id == 1)` | Runs. It has a key for each table.      |

The error says what the query lacks:

```shell
$ sq '@sakila_cass.actor | where(.first_name == "TOM")'
sq: @sakila_cass: scan of table "actor": disabled by option driver.cassandra.allow-full-scan
The query has to read every row of actor, but doesn't return every row. It has no usable filter on the partition key (actor_id) or an indexed column.
```

Cassandra stores rows by a hash of the partition key, and sorts only the rows of a partition. So an
`order_by` with a row range needs a filter too, even if it sorts on the partition key. An index on
the column doesn't help. If any rows will do, leave out the `order_by`.

A `count` still makes Cassandra read the whole table, so it can be slow. Cassandra sends one response
when it has finished, and `sq` waits for it for as long as the source's [`timeout`](#connection-string),
which is one minute by default. To count a very large table, raise that.

If the table is small, or you accept the cost, allow scans for one query:

```shell
$ sq '@sakila_cass.actor | where(.first_name == "TOM")' --driver.cassandra.allow-full-scan
actor_id  first_name  last_name  last_update
42        TOM         MIRANDA    2006-02-15T04:34:33Z
38        TOM         MCKELLEN   2006-02-15T04:34:33Z
```

Or allow them for every query of a source:

```shell
$ sq config set --src @sakila_cass driver.cassandra.allow-full-scan true
```

`sq` doesn't use an estimate or a list of rules to tell whether a filter is efficient. It asks the
server to prepare the statement, so secondary indexes, SASI and SAI work as they do in `cqlsh`. The
rule doesn't apply to [`sq sql`](#cql), or to Cassandra's virtual tables, such as
`system_views.settings`.

### Values that differ in SQLite

The scratch database is SQLite. Where it can't do what Cassandra does, the query fails:

- **`timeuuid` order.** Cassandra orders a `timeuuid` by its time, and SQLite would order its text.
  A query can sort on a `timeuuid`, or compare one with `<` or `>`, only if Cassandra can do that
  part. That's so for a clustering column, in the rows of one partition. Otherwise, sort on a
  `timestamp` column. `==` and `!=` always work, and `min` and `max` never do.
- **Large decimals.** SQLite holds about 15 significant digits of a `decimal`, and 64 bits of a
  `varint`. `sq` reports a value that doesn't fit, and never rounds it.
- **NaN.** SQLite has no `NaN`.

[`sq diff --data`](/docs/diff) sorts a table whose primary key columns are integers, in SQLite. So
it fails if any column of such a table has a value that SQLite can't hold.

SQLite sorts a `uuid`, an `inet` or a collection by its text, so `10.0.0.1` comes before `9.0.0.1`.

SQLite also drops the trailing zeros of a `decimal`: `1.50` becomes `1.5`. In Cassandra, those are
different values in a partition key. If a table has both keys, and you `--insert` the result of a
query that ran in SQLite into a table with the same key, one row overwrites the other.

### CQL

[`sq sql`](/docs/cmd/sql) sends a statement to Cassandra unchanged:

```shell
$ sq sql --src @sakila_cass 'SELECT TTL(first_name), WRITETIME(first_name) FROM actor WHERE actor_id = 1'
ttl(first_name)  writetime(first_name)
NULL             1798028627886443
```

`sq sql` doesn't apply the full scan rule. `USE` isn't supported: qualify the table's name, or use
`--src.schema`.

## Writes

[`--insert`](/docs/output#insert) writes the result of a query on any source into an existing table:

```shell
$ sq '@pg.actor' --insert @sakila_cass.actor
200 rows inserted into @sakila_cass.actor
```

`sq` can't create the table. A Cassandra table needs a primary key that suits its queries, and `sq`
can't choose that for you. Create the table with `cqlsh`, or with [`sq sql`](#cql).

- **An insert replaces.** In Cassandra, `INSERT` overwrites a row that has the same primary key. If
  several of the rows that you insert have the same key, the last one wins.
- **NULL is written.** A `NULL` clears the column's value, and Cassandra stores a tombstone for it.
  To keep existing values, leave the column out of the query.
- **No transactions.** If an insert fails, the rows that `sq` already wrote stay in the table. The
  error says how many: `158492 rows written; 64 rows in an unconfirmed batch`. An unconfirmed row is
  one that `sq` sent, but got no answer for. You can run the insert again: each row replaces the one
  that was written before.
- **Counter tables** can't be inserted into. Cassandra only updates them.

`sq tbl copy`, `sq tbl truncate` and `sq tbl drop` don't support Cassandra. Use `sq sql` for
`TRUNCATE` and `DROP TABLE`.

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
$ sq '@sakila_cass.film | where(.film_id == 1) | .title, .special_features'
title             special_features
ACADEMY DINOSAUR  ["Behind the Scenes","Deleted Scenes"]
```

To insert one, give the same JSON text. `sq` keeps every digit of the numbers in it.

`sq` shows a tuple whose fields are all `NULL` as `NULL`.

## Inspect

[`sq inspect`](/docs/inspect) works on a source or a table. A keyspace is a schema, and the cluster
is the only catalog.

- **Row counts** are unknown, since Cassandra can only count by reading the table: `ROWS` is empty,
  and `row_count` is `-1` in JSON and YAML.
- **Columns** are in Cassandra's order: the primary key, then static columns, then the rest by name.
- **Keys:** `primary_key` is true for a partition key or clustering column. In JSON and YAML,
  `layout` tells them apart: `partitioning` holds the partition key, and `sort_order` the clustering
  columns.
- **Materialized views** are listed as views.
- `sq inspect --dbprops` shows the cluster, data center, partitioner, and the keyspace's
  replication.

## Tested versions

CI tests the driver against Cassandra 5.0 and 4.1, using the
[`sakiladb/cassandra`](https://github.com/sakiladb/cassandra) images. Cassandra 3.11 and ScyllaDB
have been tried by hand, and work.

[DataStax Astra DB](https://www.datastax.com/products/datastax-astra) isn't supported: it requires a
secure connect bundle.
