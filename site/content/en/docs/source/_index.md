---
title: Sources
description: Add, group, list, change and check the databases and files that sq works with.
lead: ""
draft: false
images: []
weight: 1110
toc: true
url: /docs/source
sidebar_skip: true
docs_navigation: true
card_list: false
---

A _source_ is a database or file that `sq` can query, such as a Postgres database or a CSV file.
This page shows how to add sources, organize them into groups, and choose the one that `sq` uses by
default. It also explains how `sq` reads [files](#document-source).

## Overview

A source has three main parts:

- **Driver**: the type of source, such as `postgres` or `csv`. See [drivers](/docs/drivers).
- **Handle**: the name that you use for the source, such as `@sales_db` or `@sakila/pg`.
- **Location**: where the source is. For a database, this is usually a URL, such as
  `postgres://alice:hunter2@db.acme.com/sales`. For a file, it's a path, such as
  `/Users/alice/data/actor.csv`, or an HTTP URL.

`sq` stores your sources in its [config file](/docs/config), `sq.yml`, under `collection.sources`.
This is one entry from that list:

```yaml
- handle: "@sales_db"
  driver: postgres
  location: postgres://alice:${keyring:e7cfd0nwf3}@db.acme.com/sales
```

This source was added with `--store keyring`, so its password is in your operating system's keyring
instead of in `sq.yml`. `${keyring:e7cfd0nwf3}` is a placeholder that tells `sq` where to find it.
See [Passwords](#passwords).

### Handles

A handle starts with `@`, and can be a single name, such as `@sales_db`. If you have a lot of
sources, you can also put them in [groups](#groups). In `@sakila/pg`, `sakila` is the group. Groups
are optional.

Each name starts with a letter, and the rest can be letters, digits or underscores. Letters must be
lowercase:

```shell
$ sq add ./actor.csv --handle @Actor
sq: invalid handle "@Actor": new name "Actor" must be lowercase
```

Older versions of `sq` allowed uppercase letters. If you have a handle such as `@MyData`, it still
works, and so does a group such as `Dev`: you can still add a source to it. To change one to
lowercase, use [`sq mv`](#move), as in `sq mv @MyData @mydata` or `sq mv Dev dev`.

A handle can't have the same name as a group. For example, if you have `@sakila/pg`, you can't add a
source called `@sakila`:

```shell
$ sq add ./actor.csv --handle @sakila
sq: conflict: handle @sakila clashes with existing group "sakila"
```

The same goes for names that differ only by case. If you have an old handle `@Actor`, you can't add
`@actor`.

A few handles, such as `@active` and `@stdin`, are reserved.

### Passwords

When `sq` prints a location, it hides the password: `postgres://alice:xxxxx@db.acme.com/sales`. To
show it, use the `--reveal` flag, or set the [`secrets.reveal`](/docs/config#secretsreveal) option
to `true`.

By default, if you add a source with a password, `sq` saves the password in `sq.yml`. To keep it out
of the file, use [`sq add --store keyring`](/docs/cmd/add#storing-secrets-in-the-os-keyring). It
saves the password in the keyring, and puts a placeholder in `sq.yml`, as in the
[example above](#overview). `sq` gets the password when it connects.

A placeholder can also read from an envar, a file or 1Password:

```yaml
location: postgres://alice:${env:SALES_PASSWORD}@db.acme.com/sales
```

For a location with a placeholder, `--reveal` shows only the placeholder. Add
[`--expand`](/docs/secrets#expanding-placeholders) to see the password.

See [Secrets](/docs/secrets#placeholders) for more.

## Add

Use [`sq add`](/docs/cmd/add) to add a source. For a file, you usually need only the path:

```shell
$ sq add ./actor.csv
@actor  csv  actor.csv
```

`sq` worked out the driver, and made a handle from the file name. To choose your own handle, use
`--handle`. For a database that needs a password, use `-p`, and `sq` prompts you for it. That keeps
the password out of your shell history.

```shell
$ sq add postgres://alice@db.acme.com/sales --handle @sales_db -p
Password: [ENTER]
@sales_db  postgres  alice@db.acme.com/sales
```

`sq` connects to the database before it adds the source. If it can't connect, it doesn't add the
source. To add it anyway, use `--skip-verify`.

With `-p`, the password is still saved in `sq.yml`. To save it in the OS keyring instead, use
[`--store keyring`](/docs/cmd/add#storing-secrets-in-the-os-keyring).

<span id="location-completion"></span>

If you don't remember the format of a database URL, press `TAB` as you type it. See
[location completion](/docs/cmd/add#location-completion).

## Groups

If you have a lot of sources, you can organize them into _groups_. A group is the part of the handle
before the last `/`: `@prod/sales` is in the group `prod`. Groups work like directories, and handles
like files.

For example, here are two sources in each of the groups `dev` and `prod`. [`sq ls`](#list-sources)
lists them all, or just one group:

```shell
$ sq ls
@dev/customer   csv  customer.csv
@dev/sales*     csv  sales.csv
@prod/customer  csv  customer.csv
@prod/sales     csv  sales.csv

$ sq ls prod
@prod/customer  csv  customer.csv
@prod/sales     csv  sales.csv
```

There's no command to create a group. A group exists as long as it has a source in it. To rename or
remove a group, use [`sq mv`](#move) or [`sq rm`](#remove), which act on every source in the group.

Groups can be nested, as in `@acme/prod/europe/sales`.

### Active group

The _active group_ is the group that [`sq ls`](/docs/cmd/ls) lists by default. At first, that's the
root group, `/`, which contains all your sources. Use [`sq group`](/docs/cmd/group) to get or set
the active group:

```shell
$ sq group
/

$ sq group dev
dev

$ sq ls
@dev/customer  csv  customer.csv
@dev/sales*    csv  sales.csv
```

You can still list another group, as in `sq ls prod`. That doesn't change the active group.

If you add a source without `--handle`, `sq` puts it in the active group. For example, if `dev` is
active, `sq add ./actor.csv` adds `@dev/actor`.

To go back to the root group, use `sq group /`.

### List groups

Use `sq ls -g` (`--group`) to list groups instead of sources. It starts at the root group, even if
another group is active.

```shell
$ sq ls -g
/
dev
prod
```

To list one group and its subgroups, name the group, as in `sq ls -g dev`.

Add `-v` to count the sources and subgroups:

```shell
$ sq ls -gv
GROUP  SOURCES  TOTAL  SUBGROUPS  TOTAL  ACTIVE
/               4      2          2      active
dev    2        2
prod   2        2
```

`SOURCES` and `SUBGROUPS` count only what's directly in the group. The `TOTAL` after each one also
counts what's in its subgroups. Here, the root group has no sources of its own, but there are four
in `dev` and `prod`.

## List sources

Use [`sq ls`](/docs/cmd/ls) to list the sources in the [active group](#active-group). The `*` marks
the [active source](#active-source).

```shell
$ sq ls
@dev/customer   csv  customer.csv
@dev/sales*     csv  sales.csv
@prod/customer  csv  customer.csv
@prod/sales     csv  sales.csv
```

Add `-v` (`--verbose`) to see the full locations, and any [options](#change) set on each source:

```shell
$ sq ls -v
HANDLE          ACTIVE  DRIVER  LOCATION                        OPTIONS
@dev/customer           csv     /Users/alice/data/customer.csv
@dev/sales      active  csv     /Users/alice/data/sales.csv
@prod/customer          csv     /Users/alice/data/customer.csv
@prod/sales             csv     /Users/alice/data/sales.csv
```

To list another group, name it, as in `sq ls prod`. To list all your sources when another group is
active, use `sq ls /`.

## Active source

The _active source_ is the one that `sq` uses if you don't name a source. For example, this query
names its source:

```shell
$ sq '@sakila/pg | .actor | .first_name, .last_name | .[0:2]'
first_name  last_name
PENELOPE    GUINESS
NICK        WAHLBERG
```

If `@sakila/pg` is the active source, you can leave out the handle:

```shell
$ sq '.actor | .first_name, .last_name | .[0:2]'
first_name  last_name
PENELOPE    GUINESS
NICK        WAHLBERG
```

Other commands, such as [`sq inspect`](/docs/inspect) and [`sq ping`](#ping), also use the active
source.

Use [`sq src`](/docs/cmd/src) to get or set the active source:

```shell
# Get the active source.
$ sq src
@sakila/sl3

# Set the active source.
$ sq src @sakila/pg
@sakila/pg
```

{{< alert icon="👉" >}}
If there's no active source when you add a source, the new source becomes the active source. If you
remove the active source, there's no active source until you add or choose another.
{{< /alert >}}

### Source override

Many commands accept a source handle as an argument. If you omit it, `sq` uses the active source.

```shell
# Inspect the @sakila/pg source.
$ sq inspect @sakila/pg

# Inspect the active source.
$ sq inspect
```

Other commands, such as `sq sql`, don't take a handle. Use `--src` to override the active source for
a single command.

```shell
# Execute a SQL query against the active source.
$ sq sql 'SELECT * FROM actor'

# Execute a SQL query against the @sakila/pg source.
$ sq sql 'SELECT * FROM actor' --src @sakila/pg
```

<span id="catalog-and-schema"></span>

### Override the schema

By default, `sq` uses the [catalog and schema](/docs/concepts#schema--catalog) in the source's
location, or else the database's own defaults. For example, a [Postgres](/docs/drivers/postgres)
source defaults to the `public` schema. Use `--src.schema` to override them for a single command. In
these examples, the active source is `@sakila/pg`:

```shell
# Use the "information_schema" schema.
$ sq sql 'SELECT current_database(), current_schema()' --src.schema information_schema
current_database  current_schema
sakila            information_schema

# Use the "public" schema in the "postgres" catalog.
$ sq sql 'SELECT current_database(), current_schema()' --src.schema postgres.public
current_database  current_schema
postgres          public

# Use the default schema in the "postgres" catalog. Note the trailing period.
$ sq sql 'SELECT current_database(), current_schema()' --src.schema postgres.
current_database  current_schema
postgres          public
```

The trailing period also lets you list the schemas in another catalog:

```shell
$ sq inspect @sakila/pg --schemata --src.schema=postgres.
SCHEMA
information_schema
pg_catalog
public
```

On SQL Server, `--src.schema` doesn't change the schema for `sq sql`, so put the schema in the SQL
instead. See [SQL Server](/docs/drivers/sqlserver#native-sql-and-the-default-schema). Some
databases, such as MySQL, don't have catalogs.

To change the schema permanently, set `schema` in the [source's config](#change).

`--src.schema` applies to only one source:

| Command                                                       | Applies to                                                 |
| ------------------------------------------------------------- | ---------------------------------------------------------- |
| Names a source, with `--src` or as in `sq inspect @sakila/pg` | That source                                                |
| A query that reads one source, such as `@other.actor`         | That source                                                |
| A query that joins sources, including the active source       | The [active source](#active-source)                        |
| A query that joins sources, but not the active source         | None: `sq` returns an error, because the flag is ambiguous |
| Any other command that has the flag                           | The active source                                          |

A document source, such as CSV, JSON or Excel, has no schemas, so `sq` rejects `--src.schema` for
it. That includes a document that you pipe into `sq`. You can use the flag with a piped SQLite or
DuckDB database. See [`@stdin`](/docs/query#stdin).

## Change

To change a source's location or options, use [`sq config edit`](/docs/cmd/config-edit). It opens
the source's config in your editor:

```shell
$ sq config edit @dev/sales
```

If the password is in the keyring, the editor shows a placeholder for it. To change the password, use
[`sq config keyring update`](/docs/cmd/config-keyring-update).

To set one option, use [`sq config set`](/docs/cmd/config-set) with `--src`. This tells `sq` that
the first row of `sales.csv` is a header. `sq ls -v` then shows the option:

```shell
$ sq config set --src @dev/sales ingest.header true

$ sq ls -v
HANDLE          ACTIVE  DRIVER  LOCATION                        OPTIONS
@dev/customer           csv     /Users/alice/data/customer.csv
@dev/sales      active  csv     /Users/alice/data/sales.csv     ingest.header=true
@prod/customer          csv     /Users/alice/data/customer.csv
@prod/sales             csv     /Users/alice/data/sales.csv
```

An option set on a source overrides the default for that source only. See
[Config](/docs/config) for the options. To change a source's handle, [move](#move) it.

## Move

Use [`sq mv`](/docs/cmd/mv) to move or rename sources and groups. It works like the UNIX `mv`
command, where sources are files and [groups](#groups) are directories.

```shell
# Rename a source.
$ sq mv @dev/sales @dev/europe/sales
@dev/europe/sales  csv  sales.csv

# Move a source into a group. The group doesn't have to exist.
$ sq mv @dev/customer dev/europe
@dev/europe/customer  csv  customer.csv

# Rename a group, and so all of its sources.
$ sq mv dev/europe dev/europa
dev/europa

# Move a source to the root group.
$ sq mv @dev/europa/sales /
@sales  csv  sales.csv
```

## Remove

Use [`sq rm`](/docs/cmd/rm) to remove a source, or a [group](#groups) of sources.

```shell
# Remove a single source.
$ sq rm @sales

# Remove multiple sources at once.
$ sq rm @sakila/pg @sakila/sl3

# Remove all sources in the "dev" group.
$ sq rm dev

# Remove a mix of sources and groups.
$ sq rm @prod/customer staging
```

{{< alert icon="👉" >}}
`sq rm` only removes the source from `sq`'s config. It doesn't delete the database or file.

If the source's password is in the keyring, it stays there too. To delete it, use [`sq config keyring rm`](/docs/cmd/config-keyring-rm).
{{< /alert >}}

## Ping

Use [`sq ping`](/docs/cmd/ping) to check that `sq` can connect to your sources. By default, it pings
the active source:

```shell
$ sq ping
@sakila/pg     130ms  pong
```

You can also name sources and groups. Use `sq ping /` for all your sources. If any of them fail,
`sq ping` prints the reason, and exits with code `1`:

```shell
$ sq ping sakila
@sakila/my       2ms  fail  ping @sakila/my: dial tcp [::1]:3399: connect: connection refused
@sakila/pg     186ms  pong
```

## Document source

A _document source_ is a source backed by a document or file such as [CSV](/docs/drivers/csv) or
[Excel](/docs/drivers/xlsx). Some functionality is not available for document sources.
For example, `sq` doesn't provide a mechanism to [insert](/docs/output#insert) query
results into an Excel file.

A document source's location can be a local file path, or an HTTP URL. A
[Parquet](/docs/drivers/parquet#s3-and-other-remotes) file can also be in an object store, such as
S3. For example:

```shell
# Local file path
$ sq add ./actor.csv

# Remote URL
$ sq add https://sq.io/testdata/actor.csv
```

### Ingest

Before `sq` can query a document source, it _ingests_ the data into a local database, the "ingest
DB". You don't need to manage this database. `sq` creates it, [caches](#cache) it, and uses it again
the next time. If the document changes on disk, `sq` notices, and ingests it again.

[Parquet](/docs/drivers/parquet) is the exception. [DuckDB](/docs/drivers/duckdb) can query a Parquet
file directly, so `sq` doesn't ingest, [download](#download) or [cache](#cache) it.

You can also pipe data into `sq`:

```shell
$ cat actor.csv | sq '.data | .first_name, .last_name'
$ cat actor.csv | sq inspect
```

The piped data becomes a source with the handle [`@stdin`](/docs/query#stdin). If `sq` can't detect
the data's format, or detects the wrong format, specify the driver, e.g. `--ingest.driver csv`.

To see how `sq` works out a file's format, header row and column types, and what to do if it gets
them wrong, see [Detect](/docs/source/detect).

{{< alert icon="👉" >}}
`sq` can't cache piped data, so it ingests the data every time. If you're going to use the same data
repeatedly, [`sq add`](#add) it instead.
{{< /alert >}}

### Download

For a remote document source, `sq` downloads the document and caches it. What happens the next time
you use the source depends on the cached copy:

| Cached copy                          | Result                                                                          |
| ------------------------------------ | ------------------------------------------------------------------------------- |
| Fresh                                | Uses the cached copy.                                                           |
| Stale                                | Asks the server whether the document has changed, and downloads it again if so. |
| Stale, but the server is unavailable | Uses the cached copy, and logs a warning. This is a sort of "airplane mode".    |
| In use by another `sq` process       | Uses the [ingest DB](#ingest), if it's valid, without checking the server.      |

`sq` mostly follows the HTTP caching rules
([RFC 7234](https://datatracker.ietf.org/doc/html/rfc7234)) to decide whether a copy is fresh, so it
depends on the server following them too.

You can change this behavior:

- To download a fresh copy now, use [`sq cache clear @remote_src`](/docs/cmd/cache-clear).
- To get an error when the server is unavailable, set
  [`download.refresh.ok-on-err`](/docs/config#downloadrefreshok-on-err) to `false`.
- To turn off download caching, set [`download.cache`](/docs/config#downloadcache) to `false`. `sq`
  then downloads and ingests the document each time you use it. It also does that if the server
  forbids storing the document, with `Cache-Control: no-store`.

### Cache

Each document source, except [Parquet](/docs/drivers/parquet), has its own on-disk cache, in a subdirectory of the main `sq`
[cache dir](/docs/cmd/cache-location). It holds the [ingest DB](#ingest) and, for a remote source,
the [downloaded](#download) document.

You don't usually need to think about the cache, but you can control it, for one source or for all
of them:

```shell
# Clear the cache for the active source
$ sq cache clear @active

# Clear the entire cache
$ sq cache clear

# Disable the ingest cache for @actor
$ sq cache disable @actor

# Disable the ingest cache by default
$ sq cache disable
```

See [`sq cache clear`](/docs/cmd/cache-clear), [`sq cache enable`](/docs/cmd/cache-enable),
[`sq cache disable`](/docs/cmd/cache-disable), and the
[`ingest.cache`](/docs/config#ingestcache) option. Disabling the ingest cache doesn't turn off
[download caching](#download).
