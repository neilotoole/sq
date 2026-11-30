# MySQL / MariaDB (`mysql` driver)

[MySQL](https://www.mysql.com/) and [MariaDB](https://mariadb.org/). Driver implements all optional `sq` features.

**Canonical docs:** [MySQL driver](https://sq.io/docs/drivers/mysql/)

## Supported versions

- **MySQL** 9, 8.4, 5.7 and 5.6, and **MariaDB** 12, 11.8 and 10.11: tested in CI, using the
  [sakiladb/mysql](https://github.com/sakiladb/mysql) and
  [sakiladb/mariadb](https://github.com/sakiladb/mariadb) images.
- MariaDB versions before 10.11: not tested.
- On MariaDB, `sq inspect` reports a column's `default_value` as SQL (`'seven'`,
  `current_timestamp()`), integer column types with their display width (`int(11)`), and a
  `JSON` column as `longtext`.

## Add a source

Location string should start with **`mysql://`**. Use [`sq add`](https://sq.io/docs/cmd/add)
with **`-p`** so the password is prompted rather than embedded in the URL:

```shell
sq add -p 'mysql://user@localhost/dbname'
```

Quote the URL if it contains special characters.

## Schema

MySQL uses database names as schemas. Use **`--src.schema`** to query a specific schema:

```shell
# Override schema at query time
sq --src.schema=myschema '.mytable'

# Or embed a default schema in the connection URL at add time
sq add -p 'mysql://user@localhost/dbname' --src.schema myschema
```

## Auth and SSL

MySQL supports standard username/password auth. For SSL, add TLS parameters to the DSN.
See the [MySQL driver docs](https://sq.io/docs/drivers/mysql/) for DSN options and auth caveats.
