# Source locations

A source's location is text such as `postgres://alice:hunter2@db/sakila`. It can hold a password,
and placeholders such as `${env:PW}`. This page is for contributors who use a location in Go code,
or who change how `sq` reads one. For what users see, read [Secrets](https://sq.io/docs/secrets).

- [Using a `Loc`](#using-a-loc)
- [Placeholders](#placeholders)
- [What's shown for Postgres](#whats-shown-for-postgres)
- [Errors and logs](#errors-and-logs)
- [The Postgres grammar](#the-postgres-grammar)
- [Checking the parser against pgx](#checking-the-parser-against-pgx)
- [Adding a grammar](#adding-a-grammar)

For Postgres, `sq` has a parser that reads a location in the same way as
[pgx](https://github.com/jackc/pgx), the library that connects to it. **The other drivers don't have
one yet.** For those, older code in [`location.go`](../libsq/source/location/location.go) and
[`short_dsn.go`](../libsq/source/location/short_dsn.go) looks for the secrets, and can miss one.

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

`String` and `Display` differ only for an HTTP URL: `String` leaves out its path and params.

There are also:

- `Err`, which says why a location doesn't parse, without quoting it, such as `invalid postgres
  location: invalid port at byte 18`. It's nil for a driver that has no grammar.
- `Ambiguous`, which says when not to show the library's error. See [Errors](#errors).
- `HasSecret`, which says whether there's a secret in the text itself. That's anything that `Display`
  masks, except for a placeholder, an empty password, or part of a file's path.
  `sq config keyring migrate` and `sq add` use it to decide what goes in the keyring.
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

## What's shown for Postgres

The rules are in [`display.go`](../libsq/source/location/display.go). All output is the original
text with some parts replaced. Nothing is decoded and encoded again, so `a%20b` stays `a%20b`.

Most of the rules are for a password that's typed wrong. pgx often accepts it, and reads part of it
as something else. In `postgres://alice:hun@ter2@db/sakila`, the password ends at the first `@`, and
the host is `ter2@db`.

### Masked in full

If any part of a location could be the password, all of it is masked. It's then shown as
`postgres://xxxxx` or, if it's a keyword string, `xxxxx`.

| Rule                                                                                     | Example                                          | Reason                                                          |
| ---------------------------------------------------------------------------------------- | ------------------------------------------------ | --------------------------------------------------------------- |
| 1. It doesn't parse                                                                      | `postgres://alice:hunter2/sakila`                | There's no `@db`, so the password is in place of the port       |
| 2. A port isn't valid, but a param replaces it                                           | `postgres://alice:hunter2/sakila?port=5432`      | The same, but pgx accepts it                                    |
| 3. A host has an `@` in it                                                               | `postgres://alice:hun@ter2@h1,h2/d`              | `ter2` is the end of the password                               |
| 4. The user, host or database has a `=` in it, or the user has a `?`                     | `postgres://localhost?password=hun@ter2`         | The user is `localhost?password=hun`, and the host is `ter2`    |
| 5. The password has a `?` or `#` with a `=` after it, or `password=` in it (in any case) | `postgres://localhost:5432?password=hun@ter2`    | The same, but the password is `5432?password=hun`               |
| 6. The user, host or database has a login in it: `://`, or a `:` with an `@` after it    | `postgres://h/postgres://alice:hunter2@h/d`      | The database is another URL                                     |
| 7. The name of a param has a character other than a letter, digit, `_`, `.` or `-`       | `postgres://h/d?hunter2;user=alice`              | Names are shown, and `hunter2;user` isn't one                   |
| 8. There's a `:` in or before the hosts, and an `@` or `%40` in the path or params       | `postgres://alice:2024/Winter@db.example/sakila` | The host is `alice`, but the password is probably `2024/Winter` |

- Only rules 1 and 7 are for keyword strings too. Rules 4 to 6 are for a URL's own user, password,
  hosts and database. For the values of params, see [Masked in part](#masked-in-part).
- **Rule 3:** in a URL that has a user, a `%40` in the path of a socket doesn't count.
  `postgres://alice:hunter2@%2Fvar%2Fa%40b/d` isn't masked in full. The rule is also for a `host`
  param, but only if it has an `@` that isn't encoded.
- **Rule 6** looks at the decoded text, so `%3A` and `%40` count. If the URL has no password, or an
  empty one, any `:` in the user counts, as in `postgres://alice%3Ahunter2@h/d`. If it has one, the
  `:` can be part of a user name such as Amazon Redshift's `IAM:alice`. So
  `postgres://IAM%3Aalice:hunter2@h/d` is shown as `postgres://IAM%3Aalice:xxxxx@h/d`.
- **Rule 7:** a placeholder can be part of a name.
- **Rule 8:** if the URL has a user, an `@` in the params is ordinary, as in
  `postgres://alice:hunter2@h:5432/d?user=a@b`. If it has none, a placeholder counts as a `:`, since
  it can supply one. The rule doesn't apply if every host is an IPv6 address.
- **Rule 8** is also for a `/` that's typed for the `:`, as in Oracle's `alice/hunter2@db`. If the
  URL has no user, and no `:` in its hosts, an `@` in the path counts, so
  `postgres://alice/hunter2@db/sakila` is masked in full. A `%40` doesn't count, because the name of
  a database can have one. This doesn't apply if there's no host, or if every host is an IPv6
  address or the path of a socket.

### Masked in part

Otherwise, only these parts are masked. "Param" also means a field of a keyword string.

| Part                                                                     | Example                                      | Shown as                                   | Reason                                       |
| ------------------------------------------------------------------------ | -------------------------------------------- | ------------------------------------------ | -------------------------------------------- |
| The password of a URL, even if it's empty or a placeholder               | `postgres://alice:${env:PW}@h/d`             | `postgres://alice:xxxxx@h/d`               | Nothing in this position is ever shown       |
| If a URL has no password, what follows the first placeholder in its user | `postgres://${env:U}hunter2@h/d`             | `postgres://${env:U}xxxxx@h/d`             | `U` can be `alice:`                          |
| The value of a param that isn't on the safe list                         | `postgres://h/d?foo=hunter2&sslmode=disable` | `postgres://h/d?foo=xxxxx&sslmode=disable` | `sq` can't tell if it's a secret             |
| The value of a safe param, if there's a login in it                      | `postgres://h/d?user=alice:hunter2`          | `postgres://h/d?user=xxxxx`                | The login is in the wrong place              |
| The value of `port`, if it isn't digits and commas, or one placeholder   | `port=hunter2 port=5432 host=h`              | `port=xxxxx port=5432 host=h`              | pgx uses the last one, and ignores the first |
| The value of a safe param, if there's a `=` in it                        | `host=db;user=alice;password=hunter2`        | `host=xxxxx`                               | pgx reads all of it as the host              |

- The safe list is `postgresParams` in [`postgres.go`](../libsq/source/location/postgres.go).
  `options` isn't on it, because it can set anything.
- In a URL, a `=` in a value is typed as `%3D`. So `postgres://h/d?user=bob;password%3Dhunter2` is
  shown as `postgres://h/d?user=xxxxx`.
- A value that's empty, or only placeholders, is shown: `postgres://h/d?password=${env:PW}`.
- In the value of `user`, any `:` counts as a login. In `host`, a `:` counts unless it's before a
  port, or in an IPv6 address or the path of a socket.

### Short and stripped

`Short` of a URL is its user, hosts, ports and database, each as `Display` shows it. For a keyword
string, it's the same as `Display`.

`Stripped` removes what `Display` masks:

- The `:` before a URL's password goes too. A password that's only placeholders is kept.
- A value in a keyword string becomes `''`: `host=h password=hunter2 user=alice` gives
  `host=h password='' user=alice`. Without the quotes, pgx would read `user=alice` as the password.
- It's empty if the location is masked in full, if there's text after a placeholder at the start, or
  if the result would be masked in full. `postgres://IAM%3Aalice@h/d` would be, so it's empty for
  `postgres://IAM%3Aalice:hunter2@h/d`.

### Errors

If pgx can't connect, its error quotes the user, host and database. `Ambiguous` says if one of those
could have a password in it. A connection error then gives only the reason, such as `connection
refused`, and for a URL, `sq add` suggests the handle `@source`. With `--driver postgres`, `sq add`
also suggests that for any location that isn't a URL or a single placeholder, whether or not it's
ambiguous. `Ambiguous` is true if:

- The location is masked in full, or there's text after a placeholder at the start.
- The value of a `user`, `host` or `database` param has a login in it.
- One of those three has a `=` in its value.
- In a keyword string, any other safe param has a `=` in its value.

If it's false, the whole error is shown, with the location's secrets masked. See
[Errors and logs](#errors-and-logs). The exception is if a host that pgx reads has an `@` in it, as
in `postgres:///d?host=h1,a%40b`, and isn't the path of a socket. Then too, the error gives only the
reason. For an ambiguous location, masking isn't enough: a server can cut a long name short, and
then what it quotes doesn't match.

### What can still show

- **Part of a password, if the location looks ordinary.** In `postgres://alice:hun@ter2/sakila`,
  somebody typed the password `hun@ter2`, and no host. `sq` can't know that `ter2` isn't the host.
  In the same way, `ter2` is the name of a param in `postgres://h/d?password=hun&ter2=x`.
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
are for Postgres:

| Rule                                                                                                             | Location                                     | Text                                               | Shown as                                           |
| ---------------------------------------------------------------------------------------------------------------- | -------------------------------------------- | -------------------------------------------------- | -------------------------------------------------- |
| 1. What's [masked in part](#masked-in-part) is masked, both as it's typed and decoded                            | `postgres://alice:hun%40ter2@h/d`            | `"hun%40ter2" "hun@ter2"`                          | `"xxxxx" "xxxxx"`                                  |
| 2. The value of a param that `sq` doesn't know isn't masked if it's a boolean, punctuation or up to three digits | `postgres://h/d?jit=off&role=reader`         | `off, role "reader" does not exist`                | `off, role "xxxxx" does not exist`                 |
| 3. The value of each setting in `options` is masked, unless the setting is on the safe list                      | `postgres://h/d?options=-c%20work_mem%3Dbig` | `invalid value for parameter "work_mem": "big"`    | `invalid value for parameter "work_mem": "xxxxx"`  |
| 4. The value of a placeholder is masked, unless `sq ls -v --expand` shows it                                     | `postgres://alice:${env:PW}@${env:HOST}/d`   | The values of `PW` and `HOST`                      | `xxxxx`, and the value of `HOST`                   |
| 5. A name isn't masked, even if a secret is the same                                                             | `postgres://alice:sales@h/sales`             | `database "sales" does not exist`                  | `database "sales" does not exist`                  |
| 6. If the location is [masked in full](#masked-in-full), so is each word in it                                   | `postgres://alice:2024/Winter@h/d`           | `could not translate host name "alice" to address` | `could not translate host name "xxxxx" to address` |

- **Rule 2** is also for a setting in `options`. It's for the value of a placeholder too, but not in
  a password or a param that `sq` knows is secret. So if `PW` is `123`, that's masked for
  `postgres://alice:${env:PW}@h/d`.
- **Rule 3** is needed because the server quotes only the setting that it rejects. A value isn't
  masked if `sq ls` shows it elsewhere in the location, as in `options=endpoint%3Dep-1` for the host
  `ep-1.example.com`.
- **Rules 1 and 4:** if a value has a URL in it, the password of that URL is masked on its own too.
- **Rule 5:** the names are the user, the hosts, the database and `postgres`. A source doesn't add
  its own names, but a value that another source in the same run added is masked everywhere.
- **Rule 6** is for any [ambiguous](#errors) location, and replaces the others. A word is what's
  between two delimiters, such as `/` and `@`. These are left out: `postgres`, the name of a param
  that `sq` knows, and a value as in rule 2. The last two are masked if they're the value of a
  placeholder, unless it's only punctuation.

The Postgres driver also adds the password that pgx reads. That can come from outside the location,
such as from `PGPASSWORD` or `~/.pgpass`.

For the other drivers, `sq` masks the passwords and secret params that `Display` masks in a URL or a
file path. A param with no `=`, as in `?hunter2`, is also masked, except as in rule 2, or if it's in
the list `paramNames`, as `tls` is. If the location isn't ambiguous, rules 4 and 5 apply, with the
driver's name in place of `postgres`.

If the location is ambiguous, `sq` also masks each word after the first `:` that follows the `://`.
These are left out: the driver's name, a value as in rule 2, and the text between a `?` or `&` and a
`=`, if it's in `paramNames`.

A server or proxy can quote the header of a request, which has the base64 form of `user:password`.
So `sq` masks that form of each login in the location that's sent over HTTP. For ClickHouse, that
includes a login in the `username` and `password` params, and the login in `http_proxy`. For DuckDB,
it's the login of a proxy, as in `http_proxy_username` and `http_proxy_password`. A login with no
password is masked only in ClickHouse's `http_proxy` and in the URL of a file, where the username can
be an access token.

### How a value is found

- A value is found as it is, as Go or JSON writes it in quotes, and URL-encoded.
- A value of eight characters or more is masked anywhere. A shorter one is masked only if it's a
  whole word: `abc1` is masked in `token=abc1`, but not in `xabc12`.

So an error can be harder to read. If the password is `password`, the error is `xxxxx authentication
failed for user "alice"`.

### What still shows in errors and logs

- **The password in a SQL Server keyword string,** such as `server=db;password=hunter2`, if it's
  typed there. To find it, `sq` has to split the string as the driver does. A password from a
  placeholder is masked, except as in rule 2.
- **The username in an HTTP URL,** which can be an access token.
- **Part of a secret in a parsing error,** for a driver other than Postgres. If the driver's library
  can't parse a location, `sq` can show the library's error, with the secrets masked. But the
  library can split the location differently from `sq`, and quote only a piece of a secret.
- **The login of a proxy in an envar,** such as `HTTP_PROXY`. It isn't part of a location.
- **A secret that isn't quoted as it is,** such as one that a server cuts short.
- **The query in an SLQ syntax error.** The error gives positions in the query, and masking would
  make them wrong.

The first three are part of the work on the location model in
[#2101](https://github.com/neilotoole/sq/issues/2101).

## The Postgres grammar

The parser is in [`postgres.go`](../libsq/source/location/postgres.go). It follows pgx v5, which
reads some locations differently from `libpq` and `net/url`. In this grammar, `a - b` is an `a` that
has no `b` in it.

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

any      = ref | any character except NUL
ref      = "${" scheme ":" path "}"         (* only in a template *)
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
- At least one host has no `@`, or is the path of a socket. pgx accepts a URL in which every host
  has an `@`, but can't connect to it. If there's a `host` param, that's checked instead, but only
  if it has an `@` that isn't encoded.

## Checking the parser against pgx

If `sq` and pgx read a location differently, `sq` can show part of the password. So
`FuzzParsePostgres` in [`postgres_test.go`](../libsq/source/location/postgres_test.go) gives both
the same text. If pgx accepts it, `sq` must accept it too, and read the same user, password, hosts,
ports and database. The only exception is text in which every host has an `@`. `sq` can accept text
that pgx rejects.

CI [runs it each week](./CI.md#fuzzing). Also run it after you change the parser or upgrade pgx:

```bash
scripts/fuzz.sh -m '^FuzzParsePostgres$' -t 5m ./libsq/source/location
```

The rules for masking have their own tests, in
[`display_internal_test.go`](../libsq/source/location/display_internal_test.go). `FuzzLoc` and
`TestDisplayPostgres_Symbols` put passwords in each place that one can be, and check that they
aren't shown.

## Adding a grammar

1. Read the parser of the driver's library, not only its docs. Look for what it accepts by accident.
2. Write a parser in a file of its own, as in `postgres.go`, and call it from `locData.parse` in
   [`grammar.go`](../libsq/source/location/grammar.go). Write it by hand: it has to give byte
   offsets, and allow a placeholder in any part. An error has a fixed reason and an offset, and
   never quotes the location.
3. Give each param a class in `ClassifyParam`. It's safe only if its value can't be a secret. If you
   aren't sure, or if it can set other params, leave it off the list. Add a test such as
   `TestConnParams_Classified`, which checks each param that the driver's `ConnParams` returns.
4. Go through the rules in `display.go`, which are written for pgx. Check each one against how your
   library reads a location that's typed wrong, and against what it quotes in its errors.
5. Add your driver's rules to `RegisterSecrets`, so that [errors and logs](#errors-and-logs) mask
   what `Display` masks, and add cases to `TestLoc_RegisterSecrets`. In the driver, do what
   [Secrets in errors](./DRIVERS.md#secrets-in-errors) says.
6. Write two fuzz tests that check against your driver's library: one like `FuzzParsePostgres`, and
   one like `FuzzRegisterSecrets`. Also add each place where a password can be to `FuzzLoc`.
7. Add locations to [`corpus.txt`](../testh/loccorpus/corpus.txt), and update the golden files with
   the command in the [driver ship checklist](./DRIVERS.md#driver-ship-checklist). Only lines for
   your driver should change. Check each one.
8. Add the grammar and its rules to this page. If users will see a difference, update
   [Secrets](https://sq.io/docs/secrets) too.
