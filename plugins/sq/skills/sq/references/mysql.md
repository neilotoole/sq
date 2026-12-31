# MySQL / MariaDB (`mysql` driver)

[MySQL](https://www.mysql.com/) and [MariaDB](https://mariadb.org/). Driver implements all optional `sq` features.

**Canonical docs:** [MySQL driver](https://sq.io/docs/drivers/mysql/)

## Supported versions

- **MySQL** 9, 8.4, 5.7 and 5.6, and **MariaDB** 12, 11.8 and 10.11: tested in CI, using the
  [sakiladb/mysql](https://github.com/sakiladb/mysql) and
  [sakiladb/mariadb](https://github.com/sakiladb/mariadb) images.
- MariaDB versions before 10.11: not tested.
- On MariaDB, `sq inspect` reports a function default in MariaDB's spelling
  (`current_timestamp()`), integer column types with their display width (`int(11)`), and a
  `JSON` column as `longtext`.
- MySQL 5.x, MySQL 8 before 8.0.33, and MariaDB report an emoji or other character outside the
  Basic Multilingual Plane in a string column's `default_value` as `?`; MySQL 8.0.33 and later
  report it exactly.

## `BOOLEAN` and `TINYINT(1)`

MySQL stores `BOOLEAN` as `TINYINT(1)`. `sq` reads a signed `TINYINT(1)` column as kind `bool`
(`0` is `false`, any other value `true`), in query results and `sq inspect`. To read the stored
integers, set `driver.mysql.tinyint1-as` to `int`, for one source or globally:

```shell
sq config set --src @sakila_my driver.mysql.tinyint1-as int
```

## Add a source

Location string should start with **`mysql://`**. Use [`sq add`](https://sq.io/docs/cmd/add)
with **`-p`** so the password is prompted rather than embedded in the URL:

```shell
sq add -p 'mysql://user@localhost/dbname'
```

Quote the URL if it contains special characters.

Without a prompt (an agent cannot answer one), pipe the password to `-p`, or use a
placeholder:

```shell
sq add 'mysql://user@localhost/dbname' -p <<< "$MYSQL_PASSWORD"
sq add 'mysql://user:${env:MYSQL_PASSWORD}@localhost/dbname'
```

## SQL scripts

Run a script with `sq sql --src @my --script schema.sql`. It can be a `mysqldump` or `mariadb-dump`
file. Put `DELIMITER //` before a statement with semicolons in its body, such as `CREATE PROCEDURE`,
and `DELIMITER ;` after it. Statements such as `CREATE TABLE` commit the open transaction, so
`BEGIN;` can't make a script with those all or nothing. If `sq` is interrupted, it asks the server to
stop the statement that's running. The changes of the statements before it are kept, unless they're in
a transaction.

## Schema

In MySQL a schema is a database. The database in the URL path is the source's default.
To query another one for a single command, use **`--src.schema`**:

```shell
sq --src.schema=otherdb '@my.mytable'
```

`sq add` has no `--src.schema` flag; to change the default, add the source with a different
database in the URL.

## TLS

Set `tls` in the URL: `true`, `false`, `skip-verify` (TLS without certificate checks) or
`preferred` (TLS if the server offers it):

```shell
sq add -p 'mysql://user@db.acme.com/dbname?tls=true'
```
