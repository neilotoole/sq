---
title: "MySQL"
description: "MySQL driver"
draft: false
images: []
weight: 4010
toc: false
url: /docs/drivers/mysql
---

The `sq` MySQL driver implements connectivity for
the [MySQL](https://www.mysql.com) and [MariaDB](https://mariadb.org) databases.
The driver implements all optional driver features.

## Supported versions

| Database | Versions tested in CI |
| -------- | --------------------- |
| MySQL    | 9, 8.4, 5.7, 5.6      |
| MariaDB  | 12, 11.8, 10.11       |

CI runs the test suite against each version using the
[`sakiladb/mysql`](https://github.com/sakiladb/mysql) and
[`sakiladb/mariadb`](https://github.com/sakiladb/mariadb) images. MariaDB versions before 10.11
are not tested.

## Add source

Use [`sq add`](/docs/cmd/add) to add a source. The location argument should start
with `mysql://`. For example:

```shell
sq add 'mysql://sakila:p_ssW0rd@localhost/sakila'
```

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

## UUID

MySQL has no UUID type, so a UUID stored as `CHAR(36)` is kind `text`, and one stored as
`BINARY(16)` is kind `bytes`. When `sq` creates a table with a `uuid` column, e.g. on `--insert`
into a new table, it uses `CHAR(36)`.

## MariaDB

On MariaDB, some column fields read differently from MySQL, because `sq inspect` reports them as
MariaDB does:

- `default_value` is the default as SQL: a string or date default is quoted, such as `'seven'`,
  and a function default is in MariaDB's spelling, such as `current_timestamp()`.
- A `UUID` column is kind `uuid` in `sq inspect`, but kind `text` in query results. When `sq`
  creates a table with a `uuid` column, it uses `CHAR(36)`.
- `column_type` includes an integer column's display width, such as `int(11)`.
- A `JSON` column is reported as `longtext`, which is how MariaDB stores it, with a
  `json_valid` check constraint.
