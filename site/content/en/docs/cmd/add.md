---
title: "sq add"
description: "Add data source"
group: sources
draft: false
images: []
menu:
  docs:
    parent: "cmd"
toc: true
url: /docs/cmd/add
---

Use `sq add` to add a data source. The source can be a SQL database, or a document
such as a CSV or Excel file. This action will add an entry to `sq`'s
[config file](/docs/config).

To change the source's location or options later, use
[`sq config edit @handle`](/docs/source#change). To rename it, use [`sq mv`](/docs/cmd/mv).

A data source has three main elements:

- `driver type`: such as `postgres`, or `csv`. You may also see this referred to as the _source type_
  or simply _type_.
- `handle`: such as `@sales_db` or `@sakila/pg`. A handle always starts with `@`, and new
  names in it [must be lowercase](/docs/source#handles). The handle is used to refer to the data
  source.
- `location`: such as `postgres://user:p_ssW0rd@localhost/sakila`. For
  a document source, _location_ may just be a file path, e.g. `/Users/neilotoole/sakila.csv`.

The format of the command is:

```shell
sq add [--handle HANDLE] [--driver DRIVER] [--active] LOCATION
```

For example, to add a Postgres data source:

```shell
$ sq add postgres://alice:hunter2@db.acme.com/sales --handle @sales_db
@sales_db  postgres  alice@db.acme.com/sales
```

`sq` connects to the database before it adds the source. To add a source that you can't connect to
right now, use `--skip-verify`.

If `sq` can't read the location, it doesn't add the source, even with `--skip-verify`. The error says
what's wrong. A common cause is a special character in the password that isn't
[encoded](/docs/secrets#url-encoding), such as this `/`:

```shell
$ sq add 'mysql://carol:hunt/er2@db.acme.com/hr' --skip-verify
sq: invalid mysql location: invalid port at byte 15
```

The error doesn't show the location, because that has the password in it. Byte 15 is where the
port starts: `sq` takes `hunt` for a port, because it's between a `:` and a `/`.

If the location has a [placeholder](/docs/secrets#placeholders), `sq` can check it only when it gets
the value. With both `--driver` and `--skip-verify`, that's when you first use the source.

To add an Oracle data source (experimental):

```shell
$ sq add 'oracle://sakila:p_ssW0rd@localhost:1521/ORCLPDB1'
```

If you omit `--handle`, `sq` normally generates a handle from the location and the driver type. To
choose your own, use a flag such as `--handle @reports`.

If the generated handle could include part of a URL password, `sq` uses `@source` in the active
group instead. If that name is taken, it tries `@source2`, `@source3` and so on. It also logs a
warning if [logging](/docs/config#logging) is on. If `--driver` is the driver of a database server,
such as `postgres`, `sq` also uses `@source` for any location that isn't a URL of that driver or a
single placeholder. An example is a connection string, such as `host=db user=alice dbname=sales`.

When a URL is ambiguous, `sq add` and `sq ls` mask the entire location as `xxxxx` in redacted
output, including JSON and YAML. If `sq` knows the scheme, they keep it, as in `postgres://xxxxx`. This also applies to existing sources and sources with an
explicit handle. The stored URL stays the same.

You can usually omit `--driver` and let `sq` determine the driver type. But if the location is a
connection string that isn't a URL, you need it:

```shell
$ sq add --driver postgres 'host=db.acme.com user=alice password=hunter2 dbname=sales'
```

`--password` works only with a URL.
Use `--active` to make the new source active. If there is no active source,
`sq` does this automatically.

To add a document source, you can generally just add the file path:

```shell
$ sq add ~/customers.csv
```

## Password visibility

In the Postgres example above, the _location_ string includes the database password. That's a
security hazard, because the password is visible on the command line and in your shell history.

Instead, use `--password` (`-p`), and `sq` prompts you for the password. The prompt goes to
`stderr`, so you can still pipe the JSON output to another command. If you supply the password
through `stdin`, `sq` reads it without prompting.

```shell
$ sq add 'postgres://user@localhost/sakila' -p
Password: [ENTER]
```

You can also read the password from a file or a shell variable. For example:

```shell
# Add a source, but read password from an environment variable
$ export PASSWORD='open:;"_Ses@me'
$ sq add 'postgres://user@localhost/sakila' -p <<< $PASSWORD

# Same as above, but instead read password from file
$ echo 'open:;"_Ses@me' > password.txt
$ sq add 'postgres://user@localhost/sakila' -p < password.txt
```

### Storing secrets in the OS keyring

Even with `--password`, the password still lands in `sq.yml` in plaintext.
To keep credentials out of the config file entirely, pass `--store keyring`:

```shell
$ sq add --store keyring postgres://alice:hunter2@db.acme.com/sales --handle @sales
@sales  postgres  alice@db.acme.com/sales
```

`sq` writes the password to the OS keyring at a fresh opaque ID. In the config file, a
`${keyring:<id>}` placeholder takes its place:

```yaml
- handle: "@sales"
  driver: postgres
  location: postgres://alice:${keyring:j2k7m3pxtz}@db.acme.com/sales
```

This also works if the location has another secret in it, such as an access token.

The default storage backend is controlled by the
[`secrets.store`](/docs/config#secretsstore) config option (`inline` |
`keyring`, default `inline`). `--store` overrides the default per
invocation.

See [Secrets](/docs/secrets) for more, such as how to keep only the password in the keyring, or how
to read it from an envar, a file or 1Password.

### Location completion

It can be difficult to remember the format of database URLs (i.e. the source **location**).
To make life easier, `sq` provides shell completion for the `sq add LOCATION` field. To
use it, just press `TAB` after `$ sq add`.

For location completion to work, do not enclose the location in single quotes. However,
this does mean that the inputted location string must escape special shell characters
such as `?` and `&`.

```shell
# Location completion not available, because location is in quotes.
$ sq add 'postgres://sakila@192.168.50.132/sakila?sslmode=disable'

# Location completion available: note the escaped ?.
$ sq add postgres://sakila@192.168.50.132/sakila\?sslmode=disable
```

The location completion mechanism suggests usernames, hostnames (from history),
database names, and even values for query params (e.g. `?sslmode=disable`) for
each supported database. It never suggests passwords.

{{< asciicast src="/casts/src-add-location-completion-pg.cast" poster="npt:0:8" idleTimeLimit=0.5 rows=6 speed=1.5 >}}

## Header row

File formats like CSV/TSV or Excel often have a header row. `sq` can usually auto-detect
if a header row is present. But depending on the nature of the data file,
it may be necessary to explicitly tell `sq` to use a header row (or not).

```shell
$ sq add ./actor.csv --ingest.header
```

Use `sq add ./actor.csv --jsonschema` to print the {{< jsonschema "add/add" >}} for a newly added
source. This works without opening the file or changing your configuration.

## Reference

{{< readfile file="add.help.txt" code="true" lang="text" >}}
