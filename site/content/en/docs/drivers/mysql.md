---
title: "MySQL"
description: "MySQL driver"
draft: false
images: []
weight: 4010
toc: true
url: /docs/drivers/mysql
---

The `sq` MySQL driver implements connectivity for
the [MySQL](https://www.mysql.com) and [MariaDB](https://mariadb.org) databases.
The driver implements all optional driver features.

## Supported versions

See the [driver comparison](/docs/drivers#databases) for the MySQL and MariaDB versions
tested in CI.

## Add source

Use [`sq add`](/docs/cmd/add) to add a source. The location argument should start
with `mysql://`. For example:

```shell
$ sq add 'mysql://sakila:p_ssW0rd@localhost/sakila' --handle @sakila/my
```

`--handle` is optional. Without it, `sq` [makes a handle](/docs/cmd/add) from the database name, such
as `@sakila`.

## SQL scripts

Use [`sq sql --script`](/docs/cmd/sql#sql-scripts) to run a SQL script, such as a dump from
[`mysqldump`](https://dev.mysql.com/doc/refman/8.4/en/mysqldump.html) or
[`mariadb-dump`](https://mariadb.com/docs/server/clients-and-utilities/backup-restore-and-import-clients/mariadb-dump):

```shell
$ sq sql --src @sakila/my --script sakila.sql
```

As in the databases' own clients, use `DELIMITER` around a statement with semicolons in its body,
such as `CREATE PROCEDURE` or `CREATE TRIGGER`. If a procedure returns several results, they're all
printed:

```shell
$ cat people.sql
CREATE TABLE person (id INT, name VARCHAR(50));
INSERT INTO person VALUES (1, 'Alice'), (2, 'Bob');
DELIMITER //
CREATE PROCEDURE report()
BEGIN
  SELECT * FROM person;
  SELECT count(*) AS n FROM person;
END//
DELIMITER ;
CALL report();

$ sq sql --src @sakila/my --script people.sql
id  name
1   Alice
2   Bob
n
2
4 statements executed, 2 rows affected
```

An argument to `sq sql` that's only one such statement doesn't need `DELIMITER`.

If a script has an `INSERT` for each row, put them between `BEGIN;` and `COMMIT;`. That can be several
times faster, because the server then saves the changes once, and not after every statement. It's
faster still to put many rows in each `INSERT`, as `mysqldump` does.

- MySQL and MariaDB commit the open transaction at
  [some statements](https://dev.mysql.com/doc/refman/8.4/en/implicit-commit.html), such as
  `CREATE TABLE`. If the script then fails, what came before that statement is kept, even if the
  script starts with `BEGIN;`.
- If a procedure fails after it has changed something, that change is kept, unless the script has a
  transaction open.
- After `SET autocommit = 0`, even a query can begin a transaction. If the script ends with that
  transaction open, it's an error, although what the script committed before is kept.
- Other commands of the `mysql` client, such as `source` and `\G`, are an error.
- The `sql_mode` can't include `NO_BACKSLASH_ESCAPES`. It's not in the default. `sq` doesn't check
  this, and can then find the wrong end of a string with a backslash in it.
- If you stop `sq` with `Ctrl-C`, it asks the server to stop the statement that's running, and the rest
  of the script doesn't run. The changes of the statements before it are kept, unless they're in a
  transaction. See [Interrupted writes](#interrupted-writes).

## Interrupted writes

If you stop a write with `Ctrl-C`, `sq` sends a `KILL QUERY` to the server over a new connection, and
waits for up to 8 seconds to find out whether the write was saved. Usually, the server answers at once.
If it doesn't, `sq` sends the `KILL QUERY` again every half second, because the server can miss one.
Press `Ctrl-C` again to exit without waiting.

```shell
$ sq sql --src @sakila/my 'INSERT INTO account SELECT * FROM big_table'
^Csq: canceled
```

- **Saved:** the output is the same as if you hadn't stopped it. That can happen if the statement was
  about to finish.
- **Not saved:** `sq` prints `canceled`. For exceptions, see below.
- **Not known:** `sq` prints `canceled: the write may have been saved`. For example, the server doesn't
  answer, it has no connection left for the `KILL QUERY`, or a load balancer sends that connection to
  another server. Behind a proxy such as ProxySQL or MaxScale, `sq` doesn't send a `KILL QUERY`,
  because it could stop another client's statement.

The same applies to `--insert` into an existing table, which uses a transaction. If you stop it while
the server commits the transaction, for example while that waits for a lock or a replica, `sq` asks
the server to stop the commit. If that isn't possible, `sq` still waits for up to 8 seconds for the
commit to finish.

With semi-synchronous replication, MySQL goes on waiting for the replica. MariaDB stops waiting, and
`sq` reports the rows as inserted. They're saved on the server, but may not be on the replica yet.

`sq` always says that the write may have been saved if you stop one of these:

- `CALL`, `EXECUTE`, or a MariaDB block such as `BEGIN NOT ATOMIC`, because the code that it runs can
  commit some of its changes.
- `OPTIMIZE`, `REPAIR`, `GRANT`, `REVOKE`, `DROP DATABASE`, or a `DROP` or `RENAME` of several tables.
  These can be left partly done.
- `CREATE OR REPLACE TABLE` in MariaDB, because it can drop the old table first.
- An `INSERT ... RETURNING` in MariaDB, because the server starts its result before it inserts the rows.

In these cases, `sq` prints only `canceled`, although some rows can be saved:

- The table's engine has no transactions, such as MyISAM or Aria. The server keeps the rows that the
  statement had already changed.
- [`--insert`](/docs/output#insert) creates the table. In MySQL and MariaDB, a `CREATE TABLE` ends the
  transaction, so the new table and the rows inserted until then are kept.
- A `SELECT` calls a function that writes. `sq` treats it as a read, even if the server didn't answer.

## Inspect field provenance

`sq inspect` populates the fields below from the MySQL server variables and
`information_schema`.

### Source-level fields

| Field            | Source                                                                                                                   |
| ---------------- | ------------------------------------------------------------------------------------------------------------------------ |
| `name`, `schema` | `DATABASE()` (MySQL conflates database and schema)                                                                       |
| `catalog`        | `INFORMATION_SCHEMA.SCHEMATA.CATALOG_NAME` (always `def` per the SQL standard for MySQL)                                 |
| `user`           | `CURRENT_USER()`                                                                                                         |
| `db_product`     | composed: `"@@GLOBAL.version_comment @@GLOBAL.version / @@GLOBAL.version_compile_os (@@GLOBAL.version_compile_machine)"` |
| `db_version`     | `@@GLOBAL.version`                                                                                                       |
| `size`           | `SELECT SUM(data_length + index_length) FROM information_schema.TABLES WHERE TABLE_SCHEMA = DATABASE()`                  |

### Per-table fields

| Field       | Source                                                          |
| ----------- | --------------------------------------------------------------- |
| `row_count` | live `` SELECT COUNT(*) FROM `tbl` ``                           |
| `size`      | `(DATA_LENGTH + INDEX_LENGTH)` from `information_schema.TABLES` |

## `BOOLEAN` and `TINYINT(1)`

MySQL stores `BOOLEAN` as `TINYINT(1)`. By default, `sq` reads a signed `TINYINT(1)` column as kind
`bool`, in query results and in `sq inspect` alike: `0` is `false`, and any other value is
`true`, as JDBC reads it. A `TINYINT(1) UNSIGNED` or `TINYINT(1) ZEROFILL` column is kind `int`.

```shell
$ sq '@sakila/my.flags | .id, .flag'
id  flag
1   false
2   true
3   true
4   true
5   NULL
```

To read the stored integers instead, set
[`driver.mysql.tinyint1-as`](/docs/config#drivermysqltinyint1-as) to `int`, for one source or for
all of them:

```shell
$ sq config set --src @sakila/my driver.mysql.tinyint1-as int
$ sq '@sakila/my.flags | .id, .flag'
id  flag
1   0
2   1
3   2
4   -1
5   NULL
```

## UUID

MySQL has no UUID type, so a UUID stored as `CHAR(36)` is kind `text`, and one stored as
`BINARY(16)` is kind `bytes`. When `sq` creates a table with a `uuid` column, e.g. on `--insert`
into a new table, it uses `CHAR(36)`.

## Column defaults

`sq inspect` reports a column's `default_value` as SQL that can follow `DEFAULT` in a column
definition, such as `'café'` or `(concat(_utf8mb4'café',_utf8mb4'日本'))`.

On MySQL 8 and later, `information_schema` can't hold some defaults exactly, so `sq` reads these
from `SHOW CREATE TABLE`:

- A `BINARY` or `VARBINARY` default
- A string default with a character outside the Basic Multilingual Plane, such as an emoji

If a string literal in an expression default isn't UTF-8, `sq` reports that literal in hex, such as
`(_latin1 X'636166E9')`. This happens when the default was written over a connection with another
character set.

Some servers keep no exact copy of a default:

- MySQL 5.x, MySQL 8 before 8.0.33, and MariaDB report a character outside the Basic
  Multilingual Plane in a string default as `?`. The stored default is unaffected.
- MySQL 5.x and MariaDB 10.x lose the bytes of a `BINARY` or `VARBINARY` default that aren't
  valid UTF-8.
- On MySQL 8 and later, a view's `BINARY` or `VARBINARY` column reports its default only up to
  the first NUL byte.

Two settings can affect `default_value`:

- **SQL mode.** The value assumes the default `sql_mode`, as `SHOW CREATE TABLE` does. A backslash
  in a string default is escaped as `\\`, which a server running with `NO_BACKSLASH_ESCAPES` reads
  as two backslashes.
- **Character set.** `sq` reads `SHOW CREATE TABLE` in `utf8mb4`, whatever `charset` the location
  sets. Other defaults come from `information_schema` in the location's character set, like all text
  that `sq` reads.

## MariaDB

On MariaDB, some column fields read differently from MySQL, because `sq inspect` reports them as
MariaDB does:

- `default_value` is a function default in MariaDB's spelling, such as `current_timestamp()`,
  without the parentheses MySQL requires around an expression default, such as `(uuid())`.
- A `UUID` column is kind `uuid` in `sq inspect`, but kind `text` in query results. When `sq`
  creates a table with a `uuid` column, it uses `CHAR(36)`.
- `column_type` includes an integer column's display width, such as `int(11)`.
- A `JSON` column is reported as `longtext`, which is how MariaDB stores it, with a
  `json_valid` check constraint.

A [system-versioned table](https://mariadb.com/docs/server/reference/sql-structure/temporal-tables/system-versioned-tables)
is a table like any other. Its row count includes only the current rows, not the history.
