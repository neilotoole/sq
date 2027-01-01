---
title: "rqlite"
description: "rqlite driver"
draft: false
images: []
weight: 4045
toc: true
url: /docs/drivers/rqlite
---

The `sq` rqlite driver implements connectivity for
[rqlite](https://rqlite.io), the lightweight distributed SQLite database. It uses the
[`rqlite/gorqlite`](https://github.com/rqlite/gorqlite) library and talks to rqlite over HTTP(S).
The SQL dialect underneath is still SQLite, so queries written for a SQLite source translate
verbatim to an rqlite source.

## Add source

Use [`sq add`](/docs/cmd/add) to add a source.

```shell
# Single-node HTTP setup (the common local case): disable cluster discovery
# so the client talks directly to localhost rather than chasing a
# container-internal Raft hostname. See "Cluster discovery" below.
$ sq add 'rqlite://localhost:4001?disableClusterDiscovery=true'

# With credentials. See "Authentication" below.
$ sq add 'rqlite://sakila:p_ssW0rd@localhost:4001?disableClusterDiscovery=true'

# Multi-node HTTP cluster: leave discovery on. The driver follows leader
# redirects automatically.
$ sq add 'rqlite://node1.example.com:4001'

# HTTPS, using a user-supplied handle (@rq_https).
$ sq add 'rqlite://node.example.com:4001?tls=true' --handle @rq_https

# HTTPS with a self-signed certificate
$ sq add 'rqlite://node.example.com:4001?tls=true&insecure=true'
```

If the port is omitted, `sq` connects on the default port `4001`.

### Verification

At `sq add` time, two things happen before persisting the source:

1. If the location has no explicit `tls` or `insecure` param, `sq` probes the endpoint's
   transport, and stores `tls=true` on the source if the server requires TLS. See
   [TLS and certificates](#tls-and-certificates).
2. `sq` verifies the connection with a round-trip query, so a misconfigured source fails
   at add time rather than at first query.

Pass `--skip-verify` to skip both steps and add the source without contacting the node.

A failed add (or a failed connection to an already-added source) produces a one-line
error naming the problem. Each failure mode has a section on this page:

| Error                                           | Cause                                                 | See                                                   |
| ----------------------------------------------- | ----------------------------------------------------- | ----------------------------------------------------- |
| `rqlite: auth failed: ...`                      | node requires credentials, or rejected them           | [Authentication](#authentication)                     |
| `rqlite: TLS required` / `rqlite: TLS mismatch` | the source's `tls` setting doesn't match the endpoint | [TLS and certificates](#tls-and-certificates)         |
| `rqlite: TLS cert verification failed`          | self-signed or private-CA certificate                 | [Self-signed certificates](#self-signed-certificates) |
| `rqlite: cluster discovery failed: ...`         | node advertised a peer address this host can't use    | [Cluster discovery](#cluster-discovery)               |

## Authentication

rqlite supports HTTP basic auth. Supply credentials in the source location:

```shell
$ sq add 'rqlite://sakila:p_ssW0rd@localhost:4001?disableClusterDiscovery=true'
```

If the node requires credentials but the source has none, or the node rejects the
supplied credentials, `sq add` (or any later use of the source) fails:

```text
sq: @rq: rqlite: auth failed: node requires credentials, but source has none
sq: @rq: rqlite: auth failed: node rejected credentials
```

To keep the password out of `sq`'s [config](/docs/config) file, store it as a [secret](/docs/secrets):
e.g. pass `--store keyring` to `sq add`, which puts the password in the OS keyring
and writes a placeholder to the config in its place.

## TLS and certificates

rqlite serves plain HTTP by default, and the driver's default matches:
a bare `rqlite://host:4001` location connects over HTTP. To connect
over HTTPS instead, add `tls=true`:

```shell
# No tls param; defaults to HTTP
$ sq add 'rqlite://node.example.com:4001'

# Explicitly HTTP
$ sq add 'rqlite://node.example.com:4001?tls=false'

# HTTPS
$ sq add 'rqlite://node.example.com:4001?tls=true'
```

You usually don't need to set `tls=true` yourself: at add time, `sq` probes the
endpoint, and if it detects that the server requires TLS, it stores `tls=true` on
the source automatically:

```shell
# node.example.com is TLS-only: sq detects this, and persists the
# location as rqlite://node.example.com:4001?tls=true
$ sq add 'rqlite://node.example.com:4001'
```

`sq` doesn't probe the endpoint if:

- you pass `--skip-verify`,
- the location already has a `tls` or `insecure` param, or
- the location contains [secret placeholders](/docs/secrets/#placeholders).

`sq` probes only when you add the source. If the server later switches between HTTP and HTTPS,
connections fail with a `TLS required` or `TLS mismatch` error. `sq` doesn't change the saved
location, so remove the source and add it again.

### Self-signed certificates

If the server presents a self-signed certificate or one issued by a
private CA, certificate verification fails and `sq add` errors. To
accept the certificate, add `insecure=true` (valid only in combination
with `tls=true`):

```shell
$ sq add 'rqlite://node.example.com:4001?tls=true&insecure=true'
```

`insecure=true` skips TLS certificate verification for the source.
Prefer installing the CA in your trust store for production use.

## Cluster discovery

By default, the driver asks the node it connects to for the addresses of the other nodes in the
cluster. It uses them to follow the leader and to fail over, so you can connect through any node.
This works when your machine can resolve the nodes' hostnames, typically through internal DNS.

If a node fails, or doesn't answer within the [`timeout`](#timeout), `sq` sends a query to the next
node. It does that with a write, such as an `INSERT`, only if the first node can't have started it, so
that `sq` doesn't run the write twice. Otherwise, `sq` reports an error, and rqlite may still complete
the write:

```text
rqlite: can't tell whether the write completed: request to 127.0.0.1:14001 timed out
```

In a script, a `PRAGMA` counts as a write.

A node passes a write on to the leader. If it gets no reply, some versions of rqlite send the write
to the leader again, so it can still run more than once. That affects rqlite 7.16 to 8.17, and 10.0
to 10.6.

### Single-node localhost

If you run a single rqlite node in Docker and connect to it from your host, discovery gets in the
way. The node reports a hostname that exists only inside Docker, such as `rqlite1`, so `sq add`
fails:

```text
sq: @rq: rqlite: cluster discovery failed: advertised peer "rqlite1" is not resolvable from this host
```

To fix this, add `?disableClusterDiscovery=true` to the location. A single node has no peers to
discover, so you lose nothing.

## Connection string

```text
rqlite://username:password@hostname:port
rqlite://username:password@hostname:port?param=value
```

Pass parameters as URL query strings:

```shell
$ sq add 'rqlite://sakila:p_ssW0rd@localhost:4001?level=strong&disableClusterDiscovery=true'
```

### `level`

rqlite read consistency level. Defaults to `weak`.
See [rqlite consistency docs](https://rqlite.io/docs/api/read-consistency/).

| Value          | Behavior                                                             |
| -------------- | -------------------------------------------------------------------- |
| `none`         | Reads from any node. Fastest. May be stale.                          |
| `weak`         | Checks the receiving node is the leader.                             |
| `linearizable` | Confirms leader via Raft round-trip.                                 |
| `strong`       | Routes the read through the Raft log; reflects all committed writes. |

### `disableClusterDiscovery`

`true` or `false` (the default). Turns off [cluster discovery](#cluster-discovery). Set it to
`true` for a [single node on localhost](#single-node-localhost), or for a node that you can reach
only through a proxy. For a multi-node cluster, leave it off.

### `timeout`

Timeout in seconds for each HTTP request to the node, including one that runs a query. Defaults to
`10`. Increase it for slow links, slow queries or large writes.

[`conn.open-timeout`](/docs/config#connopen-timeout) also limits the time taken to connect, but not
the time that a query takes.

### `tls`

`true` or `false` (the default). Connect over HTTPS instead of plain
HTTP. Usually set automatically at add time: see
[TLS and certificates](#tls-and-certificates).

### `insecure`

`true` or `false` (the default). Skip TLS certificate verification.
Valid only in combination with `tls=true`. See
[Self-signed certificates](#self-signed-certificates).

## SQL scripts

Use [`sq sql --script`](/docs/cmd/sql#sql-scripts) to run a SQL script:

```shell
$ cat people.sql
CREATE TABLE person (id INTEGER PRIMARY KEY, name TEXT);
INSERT INTO person (name) VALUES ('Alice'), ('Bob') RETURNING id;
SELECT * FROM person;

$ sq sql --src @rq --script people.sql
id
1
2
id  name
1   Alice
2   Bob
3 statements executed, 2 rows affected
```

rqlite runs each statement in its own transaction, so if a statement fails, what ran before it stays.
A script can't have `BEGIN`, `COMMIT`, `ROLLBACK`, `SAVEPOINT` or `RELEASE`. The `sqlite3` tool's
`.dump` command writes a `BEGIN TRANSACTION` and a `COMMIT`, so remove them from a dump before you run
it:

```text
sq: sql: dump.sql:2: statement 2 failed (1 completed): BEGIN is not supported: rqlite runs each statement in its own transaction
```

- If a statement takes longer than 10 seconds, `sq` stops waiting for it, and the script fails. To
  allow more time, use the [`timeout`](#timeout) parameter.
- If `sq` stops waiting for a statement, or is [interrupted](#interrupted-writes), rqlite can still
  complete it.
- Each statement is a request to the server, so it's faster to insert many rows with each `INSERT`.
- `PRAGMA foreign_keys` doesn't change whether rqlite enforces foreign keys. Start the server with its
  `-fk` option to enforce them.
- Temporary tables, and some `PRAGMA` settings, such as `case_sensitive_like`, apply to the rest of
  the script. They're shared with the server's other clients, and stay after the script ends.
- After a `PRAGMA` or `CREATE TEMP`, the script's queries run where its writes do. Until such a query
  ends, the server can't do any other writes.
- In a script, `random()` gives the same value for every row of a statement's result on rqlite before
  10.10, which replaces the function with a value before it runs the statement.
- If a `RETURNING` clause has a new line or a tab right after the word `RETURNING`, rqlite before 10.10
  makes the changes, but doesn't return the rows. `sq` reports that as an error. Use a space there.
- A script needs rqlite 7.18 or later. If the server requires a login, the user needs both the `query`
  and `execute` permissions, even for a script that only has queries.

## Writes

{{< alert icon="👉" >}}
rqlite has no interactive transactions. If an insert fails partway, the rows that `sq` already wrote
stay in the table.
{{< /alert >}}

The error tells you how many rows were written:

```shell
$ sq @person.data --insert @rq.person
sq: insert @rq.person failed: insert into person: 5000 rows written: there were 1 statement errors
UNIQUE constraint failed: person.id
```

`sq` writes the rows in batches. If rqlite rejects a batch, as here, none of that batch's rows are in
the table. If `sq` doesn't get an answer for a batch, the error also says how many rows are in an
_unconfirmed_ batch. Those rows may or may not be in the table.

Other commands behave as follows:

| Command                                     | If it fails                                                                                                         |
| ------------------------------------------- | ------------------------------------------------------------------------------------------------------------------- |
| [`sq tbl copy`](/docs/cmd/tbl-copy)         | Nothing is copied. The new table and its rows are written together, or not at all.                                  |
| [`sq tbl truncate`](/docs/cmd/tbl-truncate) | The rows are deleted first, then the `AUTOINCREMENT` counter is reset. If the reset fails, the rows are still gone. |

### Interrupted writes

rqlite has no way to stop a write once the server has it. If you press `Ctrl-C` during one, `sq` waits
for up to 8 seconds to find out whether it was saved. Press `Ctrl-C` again to exit without waiting.

```shell
$ sq sql --src @rq 'INSERT INTO account SELECT * FROM big_table'
^CWaiting for rqlite to finish the write
sq: canceled: the write may have been saved
```

- **Saved:** the output is the same as if you hadn't pressed `Ctrl-C`.
- **Not saved:** `sq` prints `canceled`. For example, the statement failed, or `sq` hadn't sent it yet.
- **Not known:** `sq` prints `canceled: the write may have been saved`. rqlite can still complete the
  write after `sq` exits.

For a write with a `RETURNING` clause, `sq` always says that it may have been saved. A query is stopped
at once.

### Copy a table

`sq tbl copy` also copies the table's constraints, indexes and triggers. SQLite needs index and
trigger names to be unique, so `sq` adds the new table's name to each one. For example, if you copy
`film_actor` to `film_actor_bak`, the index `idx_fk_film_actor_film` becomes
`idx_fk_film_actor_film_film_actor_bak`.

If a table has a foreign key to itself, the copy's foreign key points to the copy.

A trigger that refers to the original table refers to the copy instead. The copy fails, and creates
nothing, if `sq` can't copy a trigger faithfully. For example, that happens if the trigger has a CTE
or alias with the same name as the new table.

## UUID columns

UUID columns work [as they do in SQLite](/docs/drivers/sqlite#uuid), with one exception: `sq` shows
a UUID stored as a 16-byte `BLOB` as base64 text.

## Limitations

### Schemas and catalogs

SQLite has no schemas or catalogs that you can create, so neither does rqlite. `sq inspect` always
shows the schema as `main` and the catalog as `default`. If the source's `schema` field has a
schema that doesn't exist, SLQ queries, `--insert` and the `sq tbl` commands fail.

## Inspect

[`sq inspect`](/docs/inspect) populates the fields below from rqlite's HTTP status
endpoints, SQLite pragmas, and `sqlite_master`.

### Source-level fields

| Field        | Source                                                                     |
| ------------ | -------------------------------------------------------------------------- |
| `name`       | hardcoded `main` (rqlite has no other schemas)                             |
| `schema`     | same as `name`                                                             |
| `catalog`    | hardcoded `default` (SQLite has no catalog concept)                        |
| `user`       | not populated by this driver                                               |
| `db_product` | `rqlite` followed by the server version when available                     |
| `db_version` | rqlite server version from the `X-Rqlite-Version` response header          |
| `db_semver`  | canonical form of the rqlite version, when available                       |
| `db_dialect` | SQLite and its version from `sqlite_version()`                             |
| `size`       | not reported. rqlite does not expose a single-file size over its HTTP API. |

The server version is for the node named in the source location. With cluster discovery, another
node may run the SQL. If the version header is unavailable, `db_version` is empty and `db_semver`
is omitted. `db_dialect` still identifies SQLite.

`--dbprops` and verbose JSON or YAML report SQLite pragmas over the rqlite query API. Each pragma
is read separately. Pragmas that the server doesn't support, or doesn't let a query read, are omitted.
rqlite v10.11.2 and later refuse some, such as `cache_size`.

### Per-table fields

| Field        | Source                                                                                 |
| ------------ | -------------------------------------------------------------------------------------- |
| `row_count`  | live `SELECT COUNT(*) FROM "tbl"` per table; `-1` if the table has an `error`          |
| `size`       | not reported. rqlite does not expose per-table storage.                                |
| `error`      | SQLite's error, for a [table or view](#unreadable-tables-and-views) that can't be read |
| `definition` | `sql` from `sqlite_master`, only if the table has an `error`                           |

### Unreadable tables and views

`sq inspect` lists a view or virtual table that can't be read, such as a view that reads a dropped
table, with the reason, and prints a warning to `stderr`. This works in the same way
[as for SQLite](/docs/drivers/sqlite#unreadable-tables-and-views), but it's the rqlite server, not
`sq`, that must have a virtual table's module and tokenizer. A view also can't be read if it uses a
pragma that the server refuses.

Servers older than rqlite v10.6.0 don't return SQLite's error codes. On those, `sq` recognizes only
an error for something that's missing, such as a table or function. With any other error, `sq inspect`
of the whole source fails.

## Example usage

Both examples stand up a local rqlite loaded with the
[Sakila](https://dev.mysql.com/doc/sakila/en/) sample database.

### Single node

This example uses the
[`sakiladb/rqlite`](https://hub.docker.com/r/sakiladb/rqlite) Docker image,
which ships rqlite preloaded with Sakila and serves HTTP. Default credentials are
`sakila` / `p_ssW0rd`. Start a single-node container, add the source, and
inspect:

```shell
# Port 4001 is rqlite's HTTP API.
$ docker run --rm -d --name sakila-rq -p 4001:4001 sakiladb/rqlite:latest

# Add the source. ?disableClusterDiscovery=true is required when reaching
# the container from the host (see Single-node localhost above).
$ sq add 'rqlite://sakila:p_ssW0rd@localhost:4001?disableClusterDiscovery=true' \
    --handle @rq

$ sq inspect @rq

# Tear down
$ docker stop sakila-rq
```

### Cluster

This (macOS-tested) example demonstrates a real local cluster that exercises cluster discovery and
leader redirects (i.e. _without_ `?disableClusterDiscovery=true`). It starts three native `rqlited`
processes on `127.0.0.1`, each advertising a host-reachable address (Docker-based clusters
advertise container-internal hostnames; see [Single-node localhost](#single-node-localhost)).

First, download the [`sakila-start-rqlite-cluster.sh`](https://raw.githubusercontent.com/neilotoole/sq/master/drivers/rqlite/sakila-start-rqlite-cluster.sh)
example script. Note that the script requires the `rqlited` binary
(`brew install rqlite` on macOS; see [rqlite.io](https://rqlite.io/docs/install-rqlite/) for other
platforms):

```shell
$ curl -fsSL -o sakila-start-rqlite-cluster.sh \
    https://raw.githubusercontent.com/neilotoole/sq/master/drivers/rqlite/sakila-start-rqlite-cluster.sh \
    && chmod +x sakila-start-rqlite-cluster.sh
```

Then start the cluster. By default it serves HTTPS (with a generated
self-signed certificate, hence `insecure=true` below) and requires
credentials `sakila` / `p_ssW0rd`:

```shell
$ ./sakila-start-rqlite-cluster.sh
Generating self-signed certificate...
Starting rqlite cluster (https, auth; data dir: /tmp/sakila-rq-cluster.XXXX)
Loading Sakila into leader...

Cluster ready: 3 nodes, leader on https://localhost:4001.
...
Press Ctrl-C here to stop the cluster.

# In another terminal:
$ sq add 'rqlite://sakila:p_ssW0rd@localhost:4001?tls=true&insecure=true' --handle @rq
$ sq inspect @rq
```

Ctrl-C in the first terminal tears the cluster down and removes its
data directory.

The script accepts `HTTPS=true|false` and `AUTH=true|false` flags in any
combination, e.g. `./sakila-start-rqlite-cluster.sh HTTPS=false AUTH=false`
for a plain-HTTP cluster with no credentials. It prints the matching
`sq add` command for whichever scenario it starts; see the script's
header comments for details.
