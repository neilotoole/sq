# Cassandra (`cassandra` driver)

Queries and inspects [Apache Cassandra](https://cassandra.apache.org), and inserts into existing
tables. Driver type in `sq driver ls`: **`cassandra`**. The driver is **beta**.

**Canonical docs:** [Cassandra driver](https://sq.io/docs/drivers/cassandra/)

Tested in CI against Cassandra 5.0 and 4.1, using the
[sakiladb/cassandra](https://github.com/sakiladb/cassandra) images.

## Add a source

```shell
sq add 'cassandra://alice@node1/shop' -p --handle @cass               # keyspace shop, port 9042
sq add 'cassandra://alice@node1,node2:9042/shop' -p                   # several hosts, port last
sq add 'cassandra://alice@node1/shop?tls=true&tls_ca=/path/ca.pem' -p
```

`sq` connects only to the hosts in the location. A schema is a keyspace: `--src.schema archive`
queries another one.

**Parameters:** `consistency` (default `LOCAL_QUORUM`), `page_size` (5000), `timeout` (`1m`; `0` for
none), `tls`, `tls_ca`, `tls_cert`, `tls_key`, `tls_skip_verify`. An unknown parameter is an error.

## Full scans are refused by default

A query that has to read a whole table, but doesn't return every row, fails with
`scan of table "actor": disabled`. That includes `unique`, `group_by`, `max`, a join, and a `where`
that has neither the whole partition key nor an indexed column, with or without a `count` after it.
It also includes `order_by` with a row range, such as `order_by(.id) | .[0:10]`, even on the
partition key: Cassandra sorts only the rows of a partition.

1. Look at the key first: `sq inspect @cass.tbl -j`. In `layout`, `partitioning` is the partition
   key and `sort_order` the clustering columns.
2. Filter on every column of the partition key. `==` and `||` of `==` work:
   `where(.id == 1 || .id == 2)`. A range on the clustering columns can follow.
3. In a join, filter each table on its own key, with the table's name:

   ```shell
   sq '@cass.actor:a | join(.film_actor:fa, .actor_id) | where(.a.actor_id == 1 && .fa.actor_id == 1)'
   ```

4. If a scan is what the user wants, add `--driver.cassandra.allow-full-scan` to that one query. It
   reads every row of the table from the cluster, so **ask before doing that on a production
   cluster**. `sq config set --src @cass driver.cassandra.allow-full-scan true` allows it for good.

`.tbl`, `.tbl | .[0:10]` and `.tbl | count` always run. A `count` makes Cassandra read the whole
table, so it can be slow. If it times out, raise `timeout` in the source's location.

## Queries

- `--render-sql` shows the CQL. A line such as `-- @cass: SELECT ...` is what Cassandra runs, and
  the SQL under `-- sqlite3:` runs in SQLite, on those rows. With neither, the whole query is CQL.
- Column names are case-sensitive.
- Sorting on a `timeuuid`, or comparing one with `<` or `>`, works only where Cassandra can do it:
  on a clustering column, in the rows of one partition. Otherwise, use a `timestamp` column.
- `sq sql` sends CQL unchanged, and doesn't refuse scans. `USE` applies to the statements after
  it in the same argument or script: otherwise, use `--src.schema`.

## CQL scripts

Run a script with `sq sql --src @cass --script schema.cql`. A batch, from `BEGIN BATCH` to
`APPLY BATCH`, is one statement. `USE` applies to the rest of the script. If the script creates its
own keyspace, use a source whose location has no keyspace, or an existing one. Commands for `cqlsh`,
such as `SOURCE`, `COPY` and `CONSISTENCY`, fail. If a statement fails, what ran before it stays. Many
thousands of `INSERT` statements take minutes: for a lot of data, use `--insert`.

## Writes

- `--insert @cass.tbl` needs an existing table. Choose a primary key for the queries that it will
  serve, and create it with `sq sql --src @cass 'CREATE TABLE ...'`.
- An insert **overwrites** a row with the same primary key. A `NULL` clears the column.
- No transactions. A failed insert reports the rows written, and those in an unconfirmed batch.
  Running it again is safe.
- `sq tbl copy`, `truncate` and `drop` aren't supported. Use `sq sql`.

## Types

`list`, `set`, `map`, `tuple`, `vector` and user-defined types read as JSON text, and take the same
text on insert. `timestamp` is `datetime`, `varint` and `decimal` are `decimal`, `timeuuid` is
`uuid`, and `duration` is text such as `1h30m`.

Row counts are unknown: an empty `ROWS` cell, or `null` in JSON and YAML.
