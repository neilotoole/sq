# Source locations

A source's location is text such as `postgres://alice:hunter2@db/sakila`. It can hold a password,
and placeholders such as `${env:PW}`. This page is for contributors who use a location in Go code,
or who change how `sq` reads one. For what users see, read [Secrets](https://sq.io/docs/secrets).

- [Which drivers have a grammar](#which-drivers-have-a-grammar)
- [Using a `Loc`](#using-a-loc)
- [Placeholders](#placeholders)
- [Rejected locations](#rejected-locations)
- [What's shown](#whats-shown)
- [Errors and logs](#errors-and-logs)
- [The grammars](#the-grammars)
- [Checking the parsers against the libraries](#checking-the-parsers-against-the-libraries)
- [Adding a grammar](#adding-a-grammar)

## Which drivers have a grammar

To mask the right parts, `sq` has to read a location in the same way as the library that connects to
it. So it has a parser for each driver:

| Driver                  | Library                                                                                                              | Locations                                                                                 |
| ----------------------- | -------------------------------------------------------------------------------------------------------------------- | ----------------------------------------------------------------------------------------- |
| Postgres                | [pgx](https://github.com/jackc/pgx)                                                                                  | [URLs and keyword strings](#the-postgres-grammar)                                         |
| SQL Server              | [go-mssqldb](https://github.com/microsoft/go-mssqldb)                                                                | [URLs](#the-url-grammar), and [ADO and ODBC keyword strings](#sql-server-keyword-strings) |
| MySQL                   | [go-sql-driver](https://github.com/go-sql-driver/mysql), after [dburl](https://github.com/xo/dburl) converts the URL | [URLs](#the-url-grammar)                                                                  |
| ClickHouse              | [clickhouse-go](https://github.com/ClickHouse/clickhouse-go)                                                         | [URLs](#the-url-grammar)                                                                  |
| Oracle                  | [go-ora](https://github.com/sijms/go-ora)                                                                            | [URLs](#the-url-grammar)                                                                  |
| rqlite                  | `sq`'s own driver, with `net/url`                                                                                    | [URLs](#the-url-grammar)                                                                  |
| Cassandra               | `sq`'s own driver, with `net/url`                                                                                    | [URLs](#the-url-grammar)                                                                  |
| Databricks              | `sq`'s own driver, with `net/url`                                                                                    | [URLs](#the-url-grammar)                                                                  |
| BigQuery                | `sq`'s own driver                                                                                                    | [Its own form](#bigquery)                                                                 |
| SQLite, DuckDB          | The library of each, for a path that `sq` finds                                                                      | [Paths, with params](#files)                                                              |
| CSV and other documents | Go's `net/http`                                                                                                      | [Paths, and HTTP URLs](#files)                                                            |

A driver that `sq` doesn't know has the grammar of a document. That's one that the user defines, or a
wrong name in `sq.yml`, such as `mssql`. As the location can then be in any form, there's no attempt to
tell a password from a path: it's masked in full if it has a `@` in it, or a `=` before the first `?`.
So `/data/year=2026/a.xml` is too. A URL is masked as it is with [no driver](#no-driver).

If there's no driver, as when `sq add` hasn't found it yet, the scheme decides: `mysql://` gets
MySQL's grammar, and `https://` gets that of a file's URL. See [No driver](#no-driver) for other text.

## Using a `Loc`

`source.Source.Location` is a [`location.Loc`](../libsq/source/location/loc.go). When it's printed,
formatted or logged, it masks its own secrets, so pass the `Loc` itself to logs and errors. Encoding
it as JSON or YAML is an error unless `MarshalAs` chose the text, so that neither a password nor a
masked location is saved by accident.

This is what each method returns for `postgres://alice:hunter2@db/sakila?sslmode=disable`:

| Method     | Use                                                            | Result                                               |
| ---------- | -------------------------------------------------------------- | ---------------------------------------------------- |
| `String`   | Logs and errors. `fmt` and `slog` call it for you              | `postgres://alice:xxxxx@db/sakila?sslmode=disable`   |
| `Display`  | Output, such as `sq ls -v`                                     | `postgres://alice:xxxxx@db/sakila?sslmode=disable`   |
| `Short`    | `sq ls`                                                        | `alice@db/sakila`                                    |
| `Stripped` | Shell completion                                               | `postgres://alice@db/sakila?sslmode=disable`         |
| `Reveal`   | To connect, or write `sq.yml`. Lint limits which files call it | `postgres://alice:hunter2@db/sakila?sslmode=disable` |

`String` and `Display` differ only for an HTTP URL: `String` leaves out its path and params. For a
ClickHouse URL that starts with `http://`, they're the same.

There are also:

- `Err`, which says why a location doesn't parse, without quoting it, such as `invalid mysql
  location: invalid port at byte 15`. See [Rejected locations](#rejected-locations).
- `Ambiguous`, which says when an error could quote part of the password. See
  [Ambiguous locations](#ambiguous-locations).
- `MoveSecrets`, which replaces each secret with a placeholder. `sq config keyring migrate` and
  `sq add` use it to put the secrets in the keyring. See [Moving secrets](#moving-secrets).
- `WithoutLogin`, which removes the user and password of a URL.
- `WithDatabase` and `EditParams`, which change the database or params of a Postgres URL, and leave
  the rest of the text as it is. They return an error for a keyword string, or if the text has a
  placeholder.

For command output, `Printing.LocText` picks `Display` or, with `--reveal`, `Reveal`.

## Placeholders

`Parse` is for text as it's stored in `sq.yml`. That's a template: `${scheme:path}` is a
placeholder, and `$$` stands for `$`. `ParseLiteral` is for resolved text, where `$` has no special
meaning.

In a template, `secret.RefSpans` finds the placeholders from left to right. It skips each `$$`, and
a placeholder ends at the first `}`. The parser ignores what's inside them, so the `/` and `:` in
`${file:/run/pw}` don't split the location.

- A placeholder can be all of a part, or some of it: `postgres://alice:${env:PW}@db/${env:DB}_test`.
- In place of a whole param, it can stand for any number of them: `postgres://db/d?${env:PARAMS}`.
- At the start, it can stand for anything, even the scheme and password. So what follows it isn't
  parsed, and is all masked: `${env:BASE}/sakila` is shown as `${env:BASE}xxxxx`.
- A template that doesn't parse isn't rejected, because a placeholder can supply what's missing. If
  `AT` is `@db`, then `postgres://alice:hunter2${env:AT}/sakila` is valid. Until it's resolved, it's
  masked in full.

## Rejected locations

`driver.ResolveSourceSecrets`, which each command calls before it connects, returns the error of
`Err` with the source's handle, such as `source @pg: invalid postgres location: invalid port at byte
28`. By then, the placeholders are filled in, so a template isn't rejected before that. If the
location had a placeholder, the error has no offset, because it would be one in the secret text.

- `sq add` checks a location with no placeholders first, before it asks for a password or writes to
  the keyring. It does so with `--skip-verify` too. If `sq add` has to detect the driver, it checks
  the location, or the value of its placeholders, again when it knows the driver.
- The secrets of a rejected location aren't added to the [`Scrubber`](#errors-and-logs). Nothing has
  used them, and the error doesn't quote them. All of the location is masked, so each word in it would
  be too, and that could be the source's handle.
- `sq` still loads a `sq.yml` that has such a location, so that the user can list, edit or remove the
  source.
- The parsers accept some text that a library rejects. The driver has to deal with that: see
  [Secrets in errors](./DRIVERS.md#secrets-in-errors).
- One example is an `@` that isn't encoded in the password of a Postgres URL, as in
  `postgres://alice:p@ss@db/sakila`. pgx can't connect to the host `ss@db`. But if `sq` has to change
  the location first, such as for `--src.schema sales.public` or `sq db dump`, it encodes the `@`,
  and that works. So the location is masked in full, but it's the driver that rejects it, and only
  when `sq` hasn't changed it.
- A `?` in the password is a similar case. pgx reads the password of `postgres://alice:12?x=y@h/d` as
  `12?x=y`, and `sq` keeps that reading when it changes the location. But in
  `postgres://localhost:5432?user=alice&password=p@ss`, the text before the `?` is a valid host, the
  `@` is in the value of a param, and `sq` knows one of the params. So `sq` takes it for a host with
  params, and adds a `/` before the `?` so that pgx does too. If `sq` knows none of the params, type
  the `/`, as in `postgres://localhost:5432/?app.tag=p@ss`.
- If the text before the `?` can be a login or a host, and `sq` can't tell which, changing the location
  is an error. In `postgres://localhost?user=alice&password=abc=@ss`, the second `=` isn't valid in a
  param, and pgx reads the end of the password, `ss`, as the host. In
  `postgres://alice:12,x?password=s3cret@h/d`, the password is `12,x?password=s3cret` to pgx, but
  `alice:12,x` is also a list of two hosts. A wrong guess could send part of the password to another
  host. To avoid the error, encode the `?` in a password as `%3F`, or type the `/` and encode the
  params. See `clarifyURL` in [`postgres.go`](../drivers/postgres/postgres.go).

## What's shown

The rules are in [`display.go`](../libsq/source/location/display.go). This page explains them
for the first five drivers in the table above. Then [The other drivers](#the-other-drivers) says
what's different for the rest. All output is the original text with some parts replaced. Nothing is
decoded and encoded again, so `a%20b` stays `a%20b`.

Most of the rules are for a password that's typed wrong. The library often accepts it, and reads
part of it as something else. In `mysql://alice:2024/Winter@db/sakila`, the password is probably
`2024/Winter`, but go-sql-driver connects to port 2024 of the host `alice`.

### Where the drivers differ

|                                   | Postgres                                                        | SQL Server, MySQL, ClickHouse and Oracle                                       |
| --------------------------------- | --------------------------------------------------------------- | ------------------------------------------------------------------------------ |
| The login of a URL ends at        | The first `@`, if there's no `/` before it                      | The last `@` before the first `/`, `?` or `#`                                  |
| A `?` or `#` in the password      | Is part of it                                                   | Ends the hosts, so in `alice:12?x@h`, the host is `alice` and the port is `12` |
| A `:` in the user, typed as `%3A` | Is part of the user                                             | The same, but for MySQL, the password starts after it                          |
| After the hosts, a `#`            | Is ordinary                                                     | Starts the fragment, which the library ignores                                 |
| A param with no `=`               | Is invalid                                                      | Is masked, unless `sq` knows its name                                          |
| A param with two `=`              | Is invalid                                                      | The second is part of the value                                                |
| A param with a bad `%`, or a `;`  | Is invalid if the `%` is bad. A `;` is ordinary                 | Is masked, name and all, because the library drops it                          |
| A `+` in a param                  | Is a `+`                                                        | Is a space                                                                     |
| The name of a param has a space   | Never                                                           | Sometimes, as in `user id`                                                     |
| The path of a socket              | Is the host, as in `%2Fvar%2Frun`, and an `@` in it is ordinary | Only for MySQL: it's the URL's path, if the host is empty or `.`               |

### Masked in full

If any part of a location could be the password, all of it is masked. It's then shown as its scheme
and `xxxxx`, such as `mysql://xxxxx`. If it's a keyword string, or `sq` doesn't know the scheme,
it's shown as `xxxxx`.

| Rule                                                                                                         | Example                                        | Reason                                                                            |
| ------------------------------------------------------------------------------------------------------------ | ---------------------------------------------- | --------------------------------------------------------------------------------- |
| 1. It doesn't parse                                                                                          | `mysql://alice:hunter2/sakila`                 | There's no `@db`, so the password is in place of the port                         |
| 2. The user, host or database has a `=` in it                                                                | `sqlserver://localhost&password=hun@ter2`      | The user is `localhost&password=hun`, and the host is `ter2`                      |
| 3. The password has `password=` in it, in any case                                                           | `sqlserver://localhost:1433&password=hun@ter2` | The same, but the password is `1433&password=hun`                                 |
| 4. The user, host or database has a login in it: `://`, or a `:` with an `@` after it                        | `postgres://h/postgres://alice:hunter2@h/d`    | The database is another URL                                                       |
| 5. `sq` doesn't know the name of a param, and it has a character other than a letter, digit, `_`, `.` or `-` | `server=db;pass word=hunter2`                  | Names are shown, and part of a password could be in one                           |
| 6. There's an `@` after the hosts, and what's before it could be the start of a login                        | `mysql://alice:2024/Winter@db/sakila`          | The host is `alice`, but the password is probably `2024/Winter`                   |
| 7. Postgres: a port isn't valid, but a param replaces it                                                     | `postgres://alice:hunter2/sakila?port=5432`    | As in rule 1, but pgx accepts it                                                  |
| 8. Postgres: a host has an `@` in it                                                                         | `postgres://alice:hun@ter2@h1,h2/d`            | `ter2` is the end of the password                                                 |
| 9. Postgres: the user has a `?`, or the password has a `?` or `#` with a `=` after it                        | `postgres://localhost:5432?pwd=hun@ter2`       | The password is `5432?pwd=hun`, and the host is `ter2`                            |
| 10. MySQL: the path has a `?` or `/` in it, typed as `%3F` or `%2F`                                          | `mysql://h/sales%3Fapp_token%3Dt0ken`          | dburl decodes the path first, so go-sql-driver reads `app_token=t0ken` as a param |

- Only rules 1 and 5 are for keyword strings too. Rules 2 to 4 are for a URL's own user, password,
  hosts and database. For the values of params, see [Masked in part](#masked-in-part).
- **Rule 4** looks at the decoded text, so `%3A` and `%40` count. If the URL has no password, or an
  empty one, any `:` in the user counts, as in `postgres://alice%3Ahunter2@h/d`. If it has one, the
  `:` can be part of a user name such as Amazon Redshift's `IAM:alice`. So
  `postgres://IAM%3Aalice:hunter2@h/d` is shown as `postgres://IAM%3Aalice:xxxxx@h/d`. For MySQL,
  any `:` in the user counts, even then.
- **Rule 5:** a placeholder can be part of a name. A param that has no `=`, or that the library
  drops, has no name to check.
- **Rule 8:** in a URL that has a user, a `%40` in the path of a socket doesn't count.
  `postgres://alice:hunter2@%2Fvar%2Fa%40b/d` isn't masked in full. The rule is also for a `host`
  param, but only if it has an `@` that isn't encoded.

**Rule 6** depends on what the URL has:

| The URL has                              | An `@` counts if it's in | Does `%40` count?                          | Example                              |
| ---------------------------------------- | ------------------------ | ------------------------------------------ | ------------------------------------ |
| A login, and a `:` in it or in the hosts | The path                 | Yes                                        | `mysql://alice@h:3306/a%40b`         |
| No login, and a `:` in the hosts         | The path or params       | Yes                                        | `sqlserver://h:1433?user id=me@corp` |
| No login, and no `:`                     | The path                 | No, because a database's name can have one | `mysql://alice/hunter2@db/sakila`    |

- The path includes the fragment, and any param that's masked whole. So
  `mysql://alice:hun@ter?2@h/d` is masked in full.
- If there's a login, an `@` in the value of a param is ordinary:
  `sqlserver://alice:hunter2@h:1433?user id=me@corp` isn't masked in full.
- If there's no login, a placeholder in the hosts counts as a `:`, since it can supply one.
- The last row is for a `/` that's typed for the `:`, as in Oracle's `alice/hunter2@db`.
- The rule doesn't apply if every host is an IPv6 address in brackets. Without them, as SQL Server
  and MySQL allow, it does: `dba::2024` can be a user and the start of a password. The last row doesn't apply
  if there's no host, as in `mysql:///run/a@b.sock/d`, or if every host of a Postgres URL is the path
  of a socket.

### Masked in part

Otherwise, only these parts are masked. "Param" also means a field of a keyword string.

| Part                                                                                                   | Example                                   | Shown as                          | Reason                                                                  |
| ------------------------------------------------------------------------------------------------------ | ----------------------------------------- | --------------------------------- | ----------------------------------------------------------------------- |
| The password of a URL, even if it's empty, unless it's only placeholders                               | `mysql://alice:hunter${env:PW}@h/d`       | `mysql://alice:xxxxx@h/d`         | A placeholder isn't a secret, but what's next to it can be              |
| If a URL has no password, what follows the first placeholder in its user                               | `mysql://${env:U}hunter2@h/d`             | `mysql://${env:U}xxxxx@h/d`       | `U` can be `alice:`                                                     |
| The value of a param that isn't on the safe list                                                       | `mysql://h/d?foo=hunter2&tls=true`        | `mysql://h/d?foo=xxxxx&tls=true`  | `sq` can't tell if it's a secret                                        |
| All of a param that has no `=`, or that the library drops                                              | `mysql://h/d?hunter2&x=1;y=hunter2&tls`   | `mysql://h/d?xxxxx&xxxxx&tls`     | It can be part of a password, or have other params in it                |
| The fragment                                                                                           | `mysql://h/d#hunter2`                     | `mysql://h/d#xxxxx`               | It can be the end of a password                                         |
| The value of a safe param, if there's a login in it                                                    | `clickhouse://h/d?username=alice:hunter2` | `clickhouse://h/d?username=xxxxx` | The login is in the wrong place                                         |
| The value of a safe param, if there's a `=` in it                                                      | `host=db;user=alice;password=hunter2`     | `host=xxxxx`                      | pgx reads all of it as the host                                         |
| The value of `port`, if it isn't digits and commas, or one placeholder                                 | `port=hunter2 port=5432 host=h`           | `port=xxxxx port=5432 host=h`     | pgx uses the last one, and ignores the first                            |
| The server in a SQL Server keyword string, if it has an `@`, or if what follows the comma isn't a port | `server=db,hunter2`                       | `server=xxxxx`                    | A host can't have an `@`, and go-mssqldb quotes a bad port in its error |

- The safe list is in `paramClasses`, in [`params.go`](../libsq/source/location/params.go). It has
  what each library reads, other than secrets, and some that it ignores but that people copy from
  elsewhere, such as `Command Timeout` from a .NET connection string. Postgres's `options` isn't on
  it, because it can set anything. Nor is ClickHouse's `http_path`, which can have a token in it.
- MySQL's library sends a param that it doesn't know as a system variable, and ClickHouse's sends it
  as a setting. Only the common ones are on the list. So another one is masked, although it's rarely
  a secret.
- A login or a `=` counts if it's encoded too. In `sqlserver://h?app name=x%3Bpassword%3Dhunter2`,
  the value of `app name` is masked.
- The value of a param that's empty, or only placeholders, is shown:
  `postgres://h/d?password=${env:PW}`.
- In the value of `user`, or a param that means the same, any `:` counts as a login. In the value of
  `host`, a `:` counts unless it's before a port, or in an IPv6 address or the path of a socket. The
  server in a SQL Server keyword string can also start with a protocol, as in `tcp:db,1433`.

### The other drivers

rqlite, Cassandra and Databricks follow the rules for a URL. These are different:

| Driver     | Location                                            | Shown as                                                 | Reason                                                                           |
| ---------- | --------------------------------------------------- | -------------------------------------------------------- | -------------------------------------------------------------------------------- |
| Databricks | `databricks://dapi123@h:443/sql/1.0/warehouses/abc` | `databricks://xxxxx@h:443/sql/1.0/warehouses/abc`        | The user is always `token`. Another one is probably the token itself             |
| Databricks | `jdbc:databricks://h:443;PWD=hunter2`               | `xxxxx`                                                  | `sq add` accepts this form, but saves it as a URL. In `sq.yml`, it can't connect |
| BigQuery   | `bigquery://alice:hunter2@h/d`                      | `bigquery://xxxxx`                                       | There's no login. An `@` is allowed only in the value of `credentials_file`      |
| Files      | `https://alice:hunter2@h/a.csv?page=2&sig=x9#top`   | `https://xxxxx:xxxxx@h/a.csv?page=xxxxx&sig=xxxxx#xxxxx` | The user can be an access token, and so can the value of any param               |
| Files      | `https://h/npm/pkg@1.2/a.csv`                       | The same                                                 | An `@` in the path is ordinary if there's no `:` in the host                     |
| Files      | `https://h/a.csv?c2VjcmV0==`                        | `https://h/a.csv?xxxxx`                                  | A token in base64 can end in `=`                                                 |
| Files      | `${env:DIR}/actor.csv`                              | The same                                                 | A placeholder at the start is usually a directory                                |
| Files      | `${env:BASE}ter2@h/a.csv`                           | `${env:BASE}xxxxx`                                       | It doesn't go on like a path, and has an `@`                                     |
| Files      | `sftp://u:hunter2@h/a.csv`                          | `xxxxx`                                                  | `sq` can't read a file over SFTP                                                 |
| DuckDB     | `duckdb://alice:hun/ter2@h/d`                       | `duckdb://xxxxx`                                         | It doesn't start like a path, and a login could be in it                         |

- The path of a file is shown as it's typed, except for the password in text such as
  `user:password@`. A name such as `/data/10:30@home.csv` has that shape too, so it's shown as
  `/data/10:xxxxx@home.csv`.
- The path is masked in full if it has the URL of something else in it, with a login, or if it's a
  server's connection string: `password=` or `pwd=`, and another field such as `user=`. So is a JDBC
  URL.
- For HTTP, the name of a param can have any character, such as `$limit`.

### Short and stripped

`Short` of a URL is its user, hosts, ports and path, each as `Display` shows it. For a keyword
string, it's the same as `Display`. For two drivers, a `database` param matters too:

| Driver     | Rule                                                                    | Location                                      | `Short`          |
| ---------- | ----------------------------------------------------------------------- | --------------------------------------------- | ---------------- |
| SQL Server | The path is the instance. The database is shown only if there's no path | `sqlserver://alice:hunter2@h?database=sakila` | `alice@h/sakila` |
| ClickHouse | The library uses the param, not the path                                | `clickhouse://alice:hunter2@h/d1?database=d2` | `alice@h/d2`     |

`Stripped` removes what `Display` masks:

- The `:` before a URL's password goes too, and so does the `#` before a fragment. A password that's
  only placeholders is kept.
- A value in a Postgres keyword string becomes `''`: `host=h password=hunter2 user=alice` gives
  `host=h password='' user=alice`. Without the quotes, pgx would read `user=alice` as the password.
- It's empty if the location is masked in full, if there's text after a placeholder at the start, or
  if the result would be masked in full. `postgres://IAM%3Aalice@h/d` would be, so it's empty for
  `postgres://IAM%3Aalice:hunter2@h/d`.

### Moving secrets

`MoveSecrets` is in [`move.go`](../libsq/source/location/move.go). It saves each secret with a
function that the caller supplies, and puts the placeholder that this returns in its place:

| Location                                   | Result                                                     | Saved                 |
| ------------------------------------------ | ---------------------------------------------------------- | --------------------- |
| `postgres://alice:p%40ss@h/d?sslmode=x`    | `postgres://alice:${keyring:1}@h/d?sslmode=x`              | `p@ss`                |
| `odbc:server=h;uid=alice;pwd={hun;ter2}`   | `odbc:server=h;uid=alice;pwd={${keyring:1}}`               | `hun;ter2`            |
| `mysql://alice:hunter${env:PW}@h/d?foo=x9` | `mysql://alice:${keyring:1}${env:PW}@h/d?foo=${keyring:2}` | `hunter` and `x9`     |
| `https://alice:hunter2@h/a.csv?page=2`     | `https://${keyring:1}:${keyring:2}@h/a.csv?page=2`         | `alice` and `hunter2` |

- A secret is what `Display` masks. But an empty password isn't one, nor is part of a file's path, or
  a file's param that's probably ordinary, such as `?page=2`.
- The user or password of a URL is decoded before it's saved, because `Registry.Expand` encodes it.
  `Expand` can't do that if `net/url` rejects the URL, as it does for the hosts `h1:5432,h2`, a Unix
  socket such as `%2Fvar%2Frun`, or a user such as `al^ice`. So then it's saved as it's typed, and so
  is any other value.
- If the location doesn't parse, or is masked in full, it returns an error and saves nothing.
- Before it saves anything, it resolves the new location with stand-in values, as
  `ResolveSourceSecrets` would, and compares each part with that of the old one. If any is different,
  it returns an error. For example, `sqlite3://file:/data/x.db` isn't an absolute path, so `sq` changes
  it when it resolves a placeholder.

### Ambiguous locations

`Ambiguous` says if a part of the location that an error can quote could have a password in it. It's
true if:

- The location is masked in full, or there's text after a placeholder at the start.
- The value of a param for the user, host or database has a login or a `=` in it.
- In a keyword string, any other safe param has a `=` in its value.

Then:

- Errors and logs mask [each word](#which-values-are-masked) of the location, except that an error
  can still name the first word of a URL of SQL Server, MySQL, ClickHouse or Oracle.
- An error for a location that the library rejects doesn't name a param. See
  [Secrets in errors](./DRIVERS.md#secrets-in-errors).
- If the Postgres driver can't connect, its error gives only the reason, such as `connection
  refused`. Masking isn't enough there: a server can cut a long name short, and then what it quotes
  doesn't match. The driver does the same if a host that pgx reads has an `@` in it, as in
  `postgres:///d?host=h1,a%40b`, and isn't the path of a socket.
- `sq add` suggests the handle `@source`. If `--driver` is the driver of a server, it also
  suggests that for any location that isn't a URL of that driver, or that has no scheme, other than a
  single placeholder. With no driver, so does a location that has a placeholder and no `://`, and
  could be a connection string, as in `${env:BASE}?user=alice&password=hunter2`.

### What can still show

- **Part of a password, if the location looks ordinary:**

  | Location                             | Password that was typed | What shows                     |
  | ------------------------------------ | ----------------------- | ------------------------------ |
  | `postgres://alice:hun@ter2/sakila`   | `hun@ter2`, and no host | `ter2`, as the host            |
  | `mysql://alice:hun@ter2?x=1@h/d`     | `hun@ter2?x=1`          | `ter2`, as the host            |
  | `postgres://h/d?password=hun&ter2=x` | `hun&ter2=x`            | `ter2`, as the name of a param |
  | `server=db;password=hun;ter2=x`      | `hun;ter2=x`            | `ter2`, as the name of a field |

  In the second, the `@` is in the value of a param, where it's ordinary: a user can be an email
  address. In the last two, the name has to show, so that an error can say which param is wrong. If
  the password is encoded or, in the last, in quotes, nothing shows.
- **Text right after a placeholder.** `sq` takes it for part of the same value, because it can't
  know what the placeholder holds. `postgres://alice@h/d${env:Q}hunter2` is shown as it is. If `Q`
  is `?password=`, that's the password. So [Secrets](https://sq.io/docs/secrets#placeholders) tells
  users to put all of a secret in the placeholder.

## Errors and logs

A driver's library, the database, or a tool such as `pg_dump` can quote a location's secrets in an
error. So `sq` also masks them in text that comes from elsewhere. In general, errors and logs mask
what `sq ls -v --expand` masks, and show what it shows. `--reveal` doesn't apply to them.

`driver.ResolveSourceSecrets`, which each command calls before it connects, adds the location's
secrets to a [`Scrubber`](../libsq/core/secret/scrub.go), which the run's `secret.Registry` holds.
`sq add` does it earlier, because a driver that rejects the location can quote part of it. For an
HTTP URL, it does it before it sends a request to find the file's type. After that, each secret
becomes `xxxxx` in:

- **Error messages.** They're masked just before they're written, so the error itself doesn't
  change. For an error's text in a command's output, call `Printing.ErrText` or `HumanErrText`, not
  `err.Error()`.
- **The log,** in the message and the attributes of each record. The log's handler does it, so code
  that logs doesn't have to do anything. The exception is `Logger.With`: a secret that's added later
  isn't masked in the attributes that the logger already has.
- **What `pg_dump`, `pg_dumpall`, `pg_restore` and `psql` write to stderr,** as it arrives. Text at
  the end that could be the start of a secret is held until more text comes, or the tool ends.
  `execz.Exec` does it, with the scrubber that the command passes to it.

Query results are never masked.

### Which values are masked

`Loc.RegisterSecrets`, in [`secrets.go`](../libsq/source/location/secrets.go), has the rules. These
are for the first five drivers in the table above:

| Rule                                                                                                             | Location                                     | Text                                               | Shown as                                           |
| ---------------------------------------------------------------------------------------------------------------- | -------------------------------------------- | -------------------------------------------------- | -------------------------------------------------- |
| 1. What's [masked in part](#masked-in-part) is masked, both as it's typed and decoded                            | `mysql://alice:hun%40ter2@h/d`               | `"hun%40ter2" "hun@ter2"`                          | `"xxxxx" "xxxxx"`                                  |
| 2. The value of a param that `sq` doesn't know isn't masked if it's a boolean, punctuation or up to three digits | `postgres://h/d?jit=off&role=reader`         | `off, role "reader" does not exist`                | `off, role "xxxxx" does not exist`                 |
| 3. The value of a placeholder is masked, unless `sq ls -v --expand` shows it                                     | `mysql://alice:${env:PW}@${env:HOST}/d`      | The values of `PW` and `HOST`                      | `xxxxx`, and the value of `HOST`                   |
| 4. A name isn't masked, even if a secret is the same                                                             | `mysql://alice:sales@h/sales`                | `database "sales" does not exist`                  | `database "sales" does not exist`                  |
| 5. If the location is [ambiguous](#ambiguous-locations), so is each word in it                                   | `postgres://alice:2024/Winter@h/d`           | `could not translate host name "alice" to address` | `could not translate host name "xxxxx" to address` |
| 6. But in a URL of SQL Server, MySQL, ClickHouse or Oracle, not the first word                                   | `sqlserver://db1:1433?user id=me@corp`       | `lookup db1: no such host, me@corp`                | `lookup db1: no such host, xxxxx@xxxxx`            |
| 7. The value of each setting in Postgres's `options` is masked, unless the setting is on the safe list           | `postgres://h/d?options=-c%20work_mem%3Dbig` | `invalid value for parameter "work_mem": "big"`    | `invalid value for parameter "work_mem": "xxxxx"`  |

- **Rules 1 and 3:** if a value has a URL in it, the password of that URL is masked on its own too.
  In a param that has no `=`, or that the library drops, and in a fragment, each word is masked on
  its own too.
- **Rule 2** is also for a fragment, a param with no `=`, and a setting in `options`. It's for the
  value of a placeholder too, but not in a password or a param that `sq` knows is secret. So if `PW`
  is `123`, that's masked for `postgres://alice:${env:PW}@h/d`.
- **Rule 4:** the names are the user, the hosts, the database and the driver's name, such as
  `postgres`. For SQL Server, the instance is one too. A source doesn't add its own names, but a
  value that another source in the same run added is masked everywhere.
- **Rule 5** replaces rule 4, but the driver's name is still shown. A word is what's between two
  delimiters, such as `/` and `@`. The name of a param that `sq` knows isn't masked, and nor is a
  value as in rule 2, unless:
  - It's the value of a placeholder, and not only punctuation.
  - In a URL as in rule 6, the value is between two of `/`, `?`, `#` and `@`.
  - The value is all of the host, instance or port in a SQL Server keyword string.
- **Rule 6:** the first word after the `//` is the user or a host, which is what an error is most
  often about. A password usually comes later.
- **Rule 7** is needed because the server quotes only the setting that it rejects. A value isn't
  masked if `sq ls` shows it elsewhere in the location, as in `options=endpoint%3Dep-1` for the host
  `ep-1.example.com`.
- For SQL Server, a secret is masked in lower case too, and for an ambiguous location, in upper
  case. go-mssqldb changes the case of some values before it quotes them.

Those five drivers also add the passwords that their libraries read. One can come from outside the
location, such as from `PGPASSWORD`, `~/.pgpass` or an Oracle wallet.

For a server's other drivers, rules 1 to 6 apply too. For a file, so do rules 1 and 3, except that
the value of a param is masked only if its name is one for a secret, it has a login in it, or it has
8 characters or more. Otherwise, `https://h/a.csv?format=csv` would mask the word `csv` in every
error. If `sq` doesn't know what a file's param is for, a short secret in it can show.

A server or proxy can quote the header of a request, which has the base64 form of `user:password`.
So `sq` masks that form of each login in the location that's sent over HTTP. For ClickHouse, that
includes a login in the `username` and `password` params, and the login in `http_proxy`. For DuckDB,
it's the login of a proxy, as in `http_proxy_username` and `http_proxy_password`. A login with no
password is masked only in ClickHouse's `http_proxy` and in the URL of a file, where the username
can be an access token.

### How a value is found

- A value is found as it is, as Go or JSON writes it in quotes, and URL-encoded, whether as a param,
  a login or a path. So the token in `clickhouse://h/d?http_path=/t0k en9` is masked in
  `/t0k%20en9`.
- A value of eight characters or more is masked anywhere. A shorter one is masked only if it's a
  whole word: `abc1` is masked in `token=abc1`, but not in `xabc12`.

So an error can be harder to read. If the password is `password`, the error is `xxxxx authentication
failed for user "alice"`.

### What still shows in errors and logs

- **What [can still show](#what-can-still-show) in the location itself,** such as the `ter2` in
  `server=db;password=hun;ter2=x`.
- **The first word of an ambiguous URL,** for a driver as in rule 6. If somebody types only a
  password after the `://`, that's the password.
- **The login of a proxy in an envar,** such as `HTTP_PROXY`. It isn't part of a location.
- **A secret that isn't quoted as it is,** such as one that a server cuts short.
- **The query in an SLQ syntax error.** The error gives positions in the query, and masking would
  make them wrong.

## The grammars

If a location doesn't parse, `sq` masks all of it, and [rejects it](#rejected-locations). Otherwise,
the library still decides if `sq` can connect. An error from a parser has a fixed reason and,
usually, a position, such as `invalid port at byte 15`. It never quotes the location.

In these grammars, `a - b` is an `a` that has no `b` in it, and `any` and `ref` mean the same in
each:

```text
any = ref | any character except NUL
ref = "${" scheme ":" path "}"              (* only in a template *)
```

### The Postgres grammar

The parser is in [`postgres.go`](../libsq/source/location/postgres.go). It follows pgx v5, which
reads some locations differently from `libpq` and `net/url`.

```text
location = ref {any} | url | keywords       (* what follows the ref isn't parsed *)

url      = ("postgres" | "postgresql") "://" [user [":" password] "@"]
           hostport {"," hostport} ["/" dbname] ["?" [param {"&" param} ["&"]]]
user     = part - (":" | "/" | "@")
password = part - ("/" | "@")               (* ":", "?" and "#" are ordinary *)
hostport = host [":" port]
host     = "[" part - "]" "]"               (* not empty inside the brackets *)
         | part - (":" | "/" | "?" | ",")
port     = part - ("/" | "?" | ",")
dbname   = part - "?"                       (* "#" is ordinary *)
param    = ref {ref} | key "=" value
key      = part - ("&" | "=")
value    = part - ("&" | "=")
part     = {" "} {text} {" "}               (* the outer spaces are dropped *)
text     = ref | "%" hex hex | "%" [hex] ref | any - ("%" | " ")

keywords = {space} {field {space}}
field    = ref {ref} | name {space} "=" {space} setting
name     = char {char}
setting  = "'" {any - ("'" | "\") | "\" any} "'"
         | {any - (space | "\") | "\" any}  (* doesn't start with "'" *)
char     = any - ("=" | space)
space    = " " or other ASCII whitespace
```

- The first `@` ends the login, if there's no `/` before it. That's checked first, so a `?` before
  the `@` is part of the login.
- `%00` is an error.
- If there are several hosts, only the spaces at the start and end of the list are dropped. One
  before or after a comma is an error.
- In a keyword string, there's a space between two fields, unless the first has a value in quotes. A
  value without quotes can be empty only at the end of the text: in `password= user=alice`, the
  password is `user=alice`.
- If a param is there twice, the last one counts. `dbname` and `database` are the same param.

For a URL, two checks follow:

- Each port is empty, a number from 1 to 65535, or one placeholder. If there's a `port` param, only
  that is checked.
- If there's a `host` param, at least one host in it has no `@`, or is the path of a socket. pgx
  accepts a param in which every host has an `@`, but can't connect to it. This is checked only if the
  param has an `@` that isn't encoded. The hosts before the path aren't checked: see
  [Rejected locations](#rejected-locations).

### The URL grammar

The parser is in [`url.go`](../libsq/source/location/url.go). It's for SQL Server, MySQL, ClickHouse
and Oracle, whose libraries parse a URL with Go's `net/url`, or with a copy of it.

```text
location = ref {any} | url                  (* what follows the ref isn't parsed *)
url      = [scheme ":"] "//" [user [":" password] "@"] host {"," host}
           ["/" path] ["?" [params]] ["#" fragment]
host     = [name | "[" IPv6 address "]"] [":" port]
         | IPv6 address                     (* only for SQL Server and MySQL, and with no zone *)
params   = [param] {"&" [param]}
param    = ref {ref} | name "=" value | bare
```

| Driver     | Scheme                           | Hosts                     | Port                                             | Path                                                   |
| ---------- | -------------------------------- | ------------------------- | ------------------------------------------------ | ------------------------------------------------------ |
| SQL Server | `sqlserver`, in lower case       | One                       | Optional                                         | The instance                                           |
| MySQL      | `mysql`, in lower case           | One, or none for a socket | Optional                                         | The database, or the path of a socket and the database |
| ClickHouse | Any, or none, as in `//h:9000/d` | One or more               | Optional                                         | The database                                           |
| Oracle     | Any, or none                     | One                       | Needed, unless there's a placeholder in the host | The service                                            |

- The text is split at the first `#`, then what's before that at the first `?`, and then what's
  before that at the first `/` after the `//`. In the first piece, the login ends at the last `@`,
  and the user at the first `:`. So in `mysql://alice:a:b@c@h/d`, the password is `a:b@c`.
- In the login, any character other than an ASCII letter, a digit or one of `-._~!$&'()*+,;=:@` must
  be encoded. Before the fragment, control characters aren't allowed.
- A bad `%` is an error in the login, path or fragment. In a param, it isn't: `net/url` drops the
  param. It also drops one that has a `;`.
- A port is empty, a number up to 65535, or one placeholder. A host has a `:` only in brackets. The
  libraries accept more, but can't connect with it, and it's usually part of a password, as in
  `mysql://alice:hunter2:3306/d`. There's one exception: if the port is too long for an integer,
  go-ora uses 1521.
- go-mssqldb can also connect to an IPv6 address without brackets. All of it is the host, and there's
  no port. In `sqlserver://fe80::1:1433`, the `1433` is the end of the address. The same goes for
  MySQL, but only if the address ends in a group of decimal digits, as in `mysql://2001:db8::1/d`.
  `net/url` takes that group for a port, and if it's empty, `sq` adds the default port to the address.

Three of `sq`'s own drivers use it too:

| Driver     | Scheme                      | Hosts       | Port     | Path                           | Fragment      |
| ---------- | --------------------------- | ----------- | -------- | ------------------------------ | ------------- |
| rqlite     | `rqlite`, in lower case     | One         | Optional | Ignored                        | Ignored       |
| Cassandra  | `cassandra`, in any case    | One or more | Optional | The keyspace                   | Isn't allowed |
| Databricks | `databricks`, in lower case | One         | Needed   | The HTTP path of the warehouse | Isn't allowed |

None of their hosts can be empty. In a Databricks param, a `;` is ordinary.

### SQL Server keyword strings

The parser is in [`sqlserver.go`](../libsq/source/location/sqlserver.go). For SQL Server, text that
starts with `odbc:` is an ODBC string. Any other text that doesn't start with `sqlserver://` is an
ADO string.

```text
location = ref {any} | ado | odbc

ado      = [field] {";" [field]}
field    = ref {ref} | text                 (* split at its first "=", if it has one *)
text     = {any - (";" | '"') | '"' {any - '"'} '"'}    (* the last quote can be missing *)

odbc     = "odbc:" [ofield] {";" [ofield]}
ofield   = ref {ref} | oname "=" (braced | plain) | oname
oname    = {any - ("=" | ";")}              (* not empty *)
braced   = "{" {any - "}" | "}}"} "}"
plain    = {any - ";"}                      (* doesn't start with "{" *)
```

- Spaces around a name or a value are dropped. Case doesn't matter in a name. If a field is there
  twice, the last one counts.
- In an ADO string, a value that's all in double quotes loses them, and `""` in it stands for `"`.
  Braces and single quotes are ordinary.
- In an ODBC string, `}}` in braces stands for `}`. Only spaces can come between the closing brace
  and the `;`. Double quotes are ordinary.
- Any ADO string is valid, unless it has a NUL or a malformed placeholder.
- The value of `server`, or of a name that means the same, such as `Data Source`, is
  `[protocol:]host[\instance][,port]`.
- `sq` reads those names and that value in the same way in both kinds of string, but go-mssqldb
  doesn't. In an ODBC string, it ignores other names, such as `uid` for `user id`, and it splits the
  value of `server` only at the `\`, so a `,1433` is part of the host or instance. That makes no
  difference to the connection, because `sq` only decides what to mask.

### BigQuery

The parser is in [`bigquery.go`](../libsq/source/location/bigquery.go).

```text
location = ref {any} | "bigquery://" project "/" dataset ["?" [params]]
project  = [domain ":"] name                (* such as "example.com:my-project" *)
```

The project and dataset can't have a space, or any of `@`, `#` and `%`.

### Files

The parser of a path is in [`file.go`](../libsq/source/location/file.go).

```text
document = path | http
database = [scheme ":" ["//"]] path ["?" [params] ["#" fragment]]
http     = ("http" | "https") "://" ...     (* as in the URL grammar, with one host *)
```

- The path of a document is all of the text, so it can have a `?`. If it starts with a placeholder,
  a `?` starts params, because the placeholder can be the start of a URL.
- The path of a database ends at the first `?`, and can have a `#`. The scheme is `sqlite3` or
  `duckdb`.
- For HTTP, `http` and `https` can be in upper case.
- A document's path is rejected if it's a URL with any other scheme, such as `sftp://h/a.csv`.

### No driver

Text that has no driver, and no scheme that `sq` knows, is never used to connect. It's read only so
that `sq add` and errors can show it:

- If it's a URL, such as `foo://h/x`, it's shown. But if it has a login, or a `=` in its path, it's
  masked in full.
- Otherwise, it's read as a path, which ends at the first `?`. Params after that are masked as they
  are for a file.
- A path that could be a connection string is masked in full. That's so if it has a `=` in it, or a
  `:` or `/` before an `@`, as in `alice/hunter2@db`. Text that starts as a path does, such as
  `/data/a=b.csv` or `./me@work.csv`, is shown, unless it has `password=` or `pwd=` in it.

`source.RedactArg` is for a location that the user types in place of a handle, as in
`sq ping rqlite://alice:hunter2@db`. The error then has `rqlite://alice:xxxxx@db`. If `sq` doesn't
know the scheme, it uses the rules for a driver that it doesn't know, which mask more. But a name with only a `=`, such as `prod=eu`, is shown, unless it's
like `password=hunter2`.

## Checking the parsers against the libraries

If `sq` and a library read a location differently, `sq` can show part of the password. So these fuzz
tests, in [`libsq/source/location`](../libsq/source/location), give both the same text. If the
library accepts it, `sq` must accept it too, and read the same user, password, hosts, ports,
database and, for some, params. `sq` can accept text that the library rejects.

| Test                         | Library              | Differences that are allowed                                                                                                                                                                                                                                                                             |
| ---------------------------- | -------------------- | -------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `FuzzParsePostgres`          | pgx                  | `sq` rejects a location if every host in a `host` param has an `@`                                                                                                                                                                                                                                       |
| `FuzzParseURL_SQLServer`     | go-mssqldb           | Only those for all URLs                                                                                                                                                                                                                                                                                  |
| `FuzzParseURL_MySQL`         | dburl, go-sql-driver | dburl drops a password that has no user. It doesn't encode a `:` in the user, or an `@`, `/` or `?` in the path, so go-sql-driver splits the location somewhere else. If it finds a param in the path, `sq` must mask all of the location. The test skips `strict`, a param that makes the library panic |
| `FuzzParseURL_ClickHouse`    | clickhouse-go        | `sq` rejects an IPv6 host with text before the `[`, which the library ignores                                                                                                                                                                                                                            |
| `FuzzParseURL_Oracle`        | go-ora               | Only those for all URLs. The test skips a location with a `wallet` or `connstr` param, which name a file or another location                                                                                                                                                                             |
| `FuzzParseSQLServerKeywords` | go-mssqldb           | `sq` rejects a NUL                                                                                                                                                                                                                                                                                       |

For all four `FuzzParseURL_` tests, `sq` can reject a port over 65535, a second `:` in a host that
has no brackets, and a NUL in the fragment. For SQL Server, it can't reject that `:` if the host is
an IPv6 address with no zone. For MySQL, it can't if the address doesn't end in a `:` either. In
[`url_test.go`](../libsq/source/location/url_test.go), a function checks for each difference, and
its comment gives the reason.

`FuzzParseURL_NetURL` checks what `sq` reads from the URLs of rqlite, Cassandra, Databricks and
files against `net/url`. In the drivers' own packages, `FuzzLocation_BigQuery`,
`FuzzLocation_SQLite` and `FuzzLocation_DuckDB` check that `sq` accepts what the driver does, and
hides its secrets. For Postgres, `FuzzOverride_Reading` checks that changing the database or timeout
of a URL keeps the login, hosts and TLS settings that pgx reads from it, and `FuzzOverride_Secrets`
checks that no part of a password is left in text that quotes the changed URL. CI runs only the seeds
of those five.
After you change `clarifyURL` or the code that calls it, run the two for Postgres:

```bash
scripts/fuzz.sh -m '^FuzzOverride' -t 5m ./drivers/postgres
```

CI [runs the others each week](./CI.md#fuzzing). Also run them after you change a parser or upgrade a
library:

```bash
scripts/fuzz.sh -m '^FuzzParse(Postgres|URL_|SQLServer)' -t 5m ./libsq/source/location
```

The rules for masking have their own tests. `FuzzLoc` and the `TestDisplay..._Symbols` tests put
passwords in each place that one can be, and check that they aren't shown. `FuzzRegisterSecrets` and
`FuzzRegisterSecrets_URL` check that no part of a password is left in text that quotes the location,
or what the library read from it.

## Adding a grammar

1. Read the parser of the driver's library, not only its docs. Look for what it accepts by accident.
2. Add the parser, and add your driver to `locData.grammarType`, in
   [`grammar.go`](../libsq/source/location/grammar.go):
   - If the library uses `net/url`, add a row to `urlGrammars`, in
     [`url.go`](../libsq/source/location/url.go). That's all of the parser.
   - Otherwise, write one by hand in a file of its own, as in `postgres.go`: it has to give byte
     offsets, and allow a placeholder in any part. An error has a fixed reason and an offset, and
     never quotes the location. Add a `syntax` for it, and call it from `locData.parse`. Add the
     `syntax` to `parsed.value` too.
3. In [`params.go`](../libsq/source/location/params.go), give each param a class in `paramClasses`.
   It's safe only if its value can't be a secret. If you aren't sure, or if it can set other params,
   leave it off the list. If a param sets the user, password, host or database by another name, add
   it to `loginParams`. Add a test
   such as `TestConnParams_Classified`, which checks each param that the driver's `ConnParams`
   returns.
4. Go through the rules in `display.go`. Check each one against how your library reads a location
   that's typed wrong, and against what it quotes in its errors.
5. Check that `RegisterSecrets` makes [errors and logs](#errors-and-logs) mask what `Display` masks,
   and add cases to `TestLoc_RegisterSecrets`. In the driver, do what
   [Secrets in errors](./DRIVERS.md#secrets-in-errors) says.
6. Write a fuzz test that checks the parser against your driver's library, such as
   `FuzzParseURL_Oracle`. Then add your driver to the masking tests. For one that uses `net/url`,
   add it to `urlPrefixes`, which `FuzzLoc` uses, and to `schemes` and `quoteURL`, which
   `FuzzRegisterSecrets_URL` uses.
7. Add locations to [`corpus.txt`](../testh/loccorpus/corpus.txt), and update the golden files with
   the command in the [driver ship checklist](./DRIVERS.md#driver-ship-checklist). Only lines for
   your driver should change. Check each one.
8. Add the grammar and its rules to this page. If users will see a difference, update
   [Secrets](https://sq.io/docs/secrets) too.
