# rqlite (`rqlite` driver)

Networked distributed SQLite via [rqlite](https://rqlite.io). Driver type in `sq driver ls`: **`rqlite`**.

**Canonical docs:** [rqlite driver](https://sq.io/docs/drivers/rqlite/)

Tested in CI against rqlite 10, using the [sakiladb/rqlite](https://github.com/sakiladb/rqlite)
image.

## Add a source

Use [`sq add`](https://sq.io/docs/cmd/add) with an `rqlite://` URL; the scheme selects the driver.
`sq` talks to rqlite's HTTP API: plain HTTP by default, HTTPS with `?tls=true`. Default port:
`4001` (applied when missing). `sq add` detects a TLS-only endpoint and adds `tls=true` for
you, unless you pass `--skip-verify`, set `tls` or `insecure` yourself, or the location uses a
`${...}` placeholder. Add `?tls=true&insecure=true` to accept a self-signed certificate.

**Common setups:**

- Single-node `docker run -p 4001:4001 rqlite/rqlite` from the host:

  ```shell
  sq add 'rqlite://localhost:4001?disableClusterDiscovery=true'
  ```

- Single-node `sakiladb/rqlite` from the host (Sakila preloaded; default creds `sakila` / `p_ssW0rd`):

  ```shell
  sq add 'rqlite://sakila:p_ssW0rd@localhost:4001?disableClusterDiscovery=true' --handle @rq
  ```

- Multi-node cluster (production):

  ```shell
  sq add 'rqlite://user:pass@node1:4001'   # any node; leave discovery on
  ```

**Why `?disableClusterDiscovery=true` on localhost:** a single-node container advertises its
internal hostname as its peer address, which the host cannot resolve. Without the parameter,
`sq add` fails with `rqlite: cluster discovery failed: advertised peer "rqlite1" is not resolvable
from this host`. A single node has no peers to discover.

## Common parameters

- **`level`**: read consistency. `none` (fastest, may be stale), `weak`, `linearizable`, `strong` (safest). See [rqlite consistency](https://rqlite.io/docs/api/read-consistency/).
- **`disableClusterDiscovery`**: `true` or `false`. Set `true` for single-node localhost (see above). Leave off (the default) for multi-node clusters so leader redirects and failover work automatically.

## SQL scripts

Run a script with `sq sql --src @rq --script schema.sql`. Each statement runs in its own transaction,
so if one fails, what ran before it stays. `BEGIN`, `COMMIT`, `ROLLBACK`, `SAVEPOINT` and `RELEASE` are
errors: remove them from a `sqlite3` dump. A statement can take 10 seconds, unless the location has a
higher `timeout`. Put many rows in each `INSERT`. Write `RETURNING` with a space after it: before
rqlite 10.11, `sq` can't get the rows if a new line follows, and reports an error. Scripts need rqlite
7.18 or later, and a user with both the `query` and `execute` permissions.

## Notes

- rqlite executes SQLite SQL, so queries written for `@sqlite_handle` translate verbatim to `@rqlite_handle`.
- **No interactive transactions.** rqlite's HTTP API takes single statements or atomic batches; there is no `BEGIN...COMMIT`. `sq` handles this for you: `sq tbl copy` and column-type changes run as one atomic batch.
- **`sq tbl truncate`** is intentionally non-atomic across `DELETE` and the AUTOINCREMENT-counter reset. The deleted-row count is accurate; counter reset is informational.
- **`sq tbl copy` keeps the table's constraints** (UNIQUE, FOREIGN KEY, AUTOINCREMENT, CHECK, composite PRIMARY KEY, exact DEFAULT expressions) and copies its indexes and triggers, renamed `<name>_<dest_table>`. Column-type changes keep the constraints but drop indexes and triggers.
- **No schemas or catalogs.** SQLite has no schema or catalog concept; `sq inspect` reports them as the conventional `main` and `default`.
