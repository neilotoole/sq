---
title: Sources
description: Sources
lead: ""
draft: false
images: []
weight: 1110
toc: true
url: /docs/source
---

A _source_ is an individual data source, such as a database connection, or
a CSV or Excel document.

## Overview

A source has three main elements:

- _**driver:**_ a [driver](/docs/drivers) type such as `postgres`, or `csv`.
- _**handle:**_ such as `@sakila_pg`. A handle always starts with `@`. The handle is used to refer
  to the data source. A handle can also specify a [group](#groups), e.g. `@prod/sakila`.
- _**location:**_ such as `postgres://user:p_ssW0rd@localhost/sakila`. For
  a document source, _location_ may just be a file path, e.g. `/Users/neilotoole/sakila.csv`.

In the `sq.yml` [config](/docs/config) file, these elements manifest as:

```yaml
- handle: "@sakila_pg"
  driver: postgres
  location: postgres://user:p_ssW0rd@localhost/sakila
```

{{< alert icon="👉" >}}
When `sq` prints a location containing security credentials (such as the password in the
postgres string above), the password is redacted by default. Thus, that location string
would be printed as `postgres://user:xxxxx@localhost/sakila`.

You can override this behavior via the global `--reveal` flag, or by setting
the [`secrets.reveal`](/docs/config#secretsreveal) config option to `true`. See
[Secrets](/docs/secrets) for the full picture.
{{< /alert >}}

A location can also contain `${scheme:path}` placeholders that fetch the
real value at connect time from the OS keyring, an environment variable,
or a file:

```yaml
location: postgres://alice:${keyring:j2k7m3pxtz}@db/sakila
location: postgres://alice:${env:DB_PROD_PASSWORD}@db/sakila
location: postgres://alice:${file:/run/secrets/db_pw}@db/sakila
```

See [Secrets](/docs/secrets#placeholders) for the placeholder
grammar, the three shipped schemes, and how to migrate inline-credential
sources to the keyring with
[`sq add --store keyring`](/docs/cmd/add) or
[`sq config keyring migrate`](/docs/cmd/config-keyring-migrate).

`sq` provides a set of commands to [add](#add), [list](#list-sources), [rename](#move)
and [remove](#remove) sources.

## Add

To add a source, use `sq add`. The command packs in a lot of functionality:
see the [docs](/docs/cmd/add) for detail.

```shell
# Add a postgres database
$ sq add postgres://sakila:p_ssW0rd@localhost/sakila
@sakila_pg  postgres  sakila@localhost/sakila

# Add a CSV source, specifying the handle.
$ sq add ./actor.csv --handle @actor

# Add a postgres database, storing the conn string in the OS keyring
# instead of inline in sq.yml.
$ sq add --store keyring postgres://sakila:p_ssW0rd@localhost/sakila
@sakila_pg  postgres  ${keyring:j2k7m3pxtz}
```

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

## List sources

Use [`sq ls`](/docs/cmd/ls) to list sources.

```shell
$ sq ls
@dev/customer   csv  customer.csv
@dev/sales      csv  sales.csv
@prod/customer  csv  customer.csv
@prod/sales     csv  sales.csv
```

In practice, colorization makes things a little easier to parse.

![sq ls](/images/sq_ls.png)

Note that the `@dev/sales` source is highlighted. This means that it's
the [active source](#active-source) (you can get the active source
at any time via `sq src`).

Pass the `-v` (`--verbose`) flag to see more detail:

```shell
$ sq ls -v
HANDLE          ACTIVE  DRIVER  LOCATION                                                                   OPTIONS
@dev/customer           csv     /Users/neilotoole/sakila-csv/customer.csv
@dev/sales      active  csv     /Users/neilotoole/sakila-csv/sales.csv
@prod/customer          csv     /Users/neilotoole/sakila-csv/customer.csv
@prod/sales             csv     /Users/neilotoole/sakila-csv/sales.csv
```

`sq ls` lists the sources in the active group. By default, this is the root group, `/`. To list the
sources in another group, name the group:

```shell
# List sources in the "prod" group.
$ sq ls prod
@prod/customer  csv  customer.csv
@prod/sales     csv  sales.csv
```

## List groups

Use `sq ls -g` (`--group`) to list [groups](#groups) instead of sources.

```shell
$ sq ls -g
/
dev
prod
```

See more detail by adding `-v`:

![sq ls -gv](/images/sq_ls_gv_short.png)

Like the plain `sq ls` command, you can pass an argument to `ls -g` to
see just the subgroups of the argument.

```shell
$ sq ls -gv prod
GROUP  SOURCES  TOTAL  SUBGROUPS  TOTAL  ACTIVE
prod   2        2
```

## Active source

The _active source_ is the source upon which `sq` acts if no other source is specified.

By default, `sq` requires that the first element of a query be the source handle:

```shell
$ sq '@sakila | .actor | .first_name, .last_name'
```

But if an active source is set, you can omit the handle:

```shell
$ sq '.actor | .first_name, .last_name'
```

{{< alert icon="👉" >}}
Various other commands (such as [`sq ls`](/docs/cmd/ls) and [`sq ping`](/docs/cmd/ping)) also make
use of the active source.
{{< /alert >}}

Use [`sq src`](/docs/cmd/src) to get or set the active source.

```shell
# Get active source
$ sq src
@sakila_sl3  sqlite3  sakila.db

# Set active source
$ sq src @sakila_pg
@sakila_pg  postgres  sakila@192.168.50.132/sakila
```

{{< alert icon="👉" >}}
If no active source is set (like when you first start using `sq`), and
you `sq add` a source, that source becomes the active source.

When you `sq rm` the active source, there will no longer be an active source.
{{< /alert >}}

Like the active source, there is an [active group](#groups). Use
the equivalent [`sq group`](/docs/cmd/group) command to get or set the active group.

### Source override

Many commands accept a source handle as an argument. If you omit it, `sq` uses the active source.

```shell
# Inspect the @sakila_pg source
$ sq inspect @sakila_pg

# Inspect the active source
$ sq inspect
```

Other commands, such as `sq sql`, don't take a handle. Use `--src` to override the active source for
a single command.

```shell
# Execute a SQL query against the active source
$ sq sql 'SELECT * FROM actor'

# Execute a SQL query against the @sakila_pg source
$ sq sql 'SELECT * FROM actor' --src @sakila_pg
```

#### Catalog and schema

By default, `sq` uses the [catalog and schema](/docs/concepts#schema--catalog) in the source's
location, or else the database's own defaults. For example, a [Postgres](/docs/drivers/postgres)
source defaults to the `public` schema. Use `--src.schema` to override them for a single command.

```shell
# Use the "public" schema in the source's default catalog.
$ sq sql 'SELECT * FROM products' --src.schema public

# Use the "public" schema in the "inventory" catalog.
$ sq sql 'SELECT * FROM products' --src.schema inventory.public

# Use the default schema in the "inventory" catalog. Note the trailing period.
$ sq sql 'SELECT * FROM products' --src.schema inventory.

# Combine --src and --src.schema.
$ sq sql 'SELECT * FROM products' --src @sakila_pg --src.schema inventory.public
```

The trailing period also lets you list the schemas in a catalog other than the default:

```shell
# List the schemas in the "inventory" catalog of @sakila_pg.
$ sq inspect @sakila_pg --schemata --src.schema=inventory.
```

`--src.schema` applies to only one source:

| Command                                                       | Applies to                                                 |
| ------------------------------------------------------------- | ---------------------------------------------------------- |
| Names a source, with `--src` or as in `sq inspect @sakila_pg` | That source                                                |
| A query that reads one source, such as `@other.actor`         | That source                                                |
| A query that joins sources, including the active source       | The [active source](#active-source)                        |
| A query that joins sources, but not the active source         | None: `sq` returns an error, because the flag is ambiguous |
| Any other command                                             | The active source                                          |

A document source, such as CSV, JSON or Excel, has no schemas, so `sq` rejects `--src.schema`
for it. That includes data piped into `sq`, which becomes the [`@stdin`](/docs/query#stdin) source.

## Remove

Use [`sq rm`](/docs/cmd/rm) to remove a source (or [group](#groups) of sources).

{{< alert icon="👉" >}}
Rest assured, `sq rm` only removes the reference to the source
from `sq`'s configuration.
It doesn't do anything destructive to the source itself.
{{< /alert >}}

```shell
# Remove a single source.
$ sq rm @sakila_pg

# Remove multiple sources at once.
$ sq rm @sakila_pg @sakila_sqlite

# Remove all sources in the "dev" group.
$ sq rm dev

# Remove a mix of sources and groups.
$ sq rm @prod/customer staging
```

## Move

Use `sq mv` to move (rename) sources and groups. `sq mv` works analogously
to the UNIX `mv` command, where source handles are equivalent to files,
and [groups](#groups) are equivalent to directories.

```shell
# Rename a source
$ sq mv @dev/sales @dev/europe/sales
@dev/europe/sales  csv  sales.csv

# Move a source into a group (the group need not exist beforehand).
$ sq mv @dev/customer dev/europe
@dev/europe/customer  csv  customer.csv

# Rename a group (and by extension, rename all of the group's sources).
$ sq mv dev/europe dev/europa
dev/europa
```

## Ping

Use [`sq ping`](/docs/cmd/ping) to check the connection health of your sources.
If invoked without arguments, `sq ping` pings the active source. Otherwise, supply
a list of sources or groups to ping.

```shell
# Ping the active source.
$ sq ping

# Ping all sources.
$ sq ping /

# Ping @sakila_my, and sources in the "prod" and "staging" groups
$ sq ping @sakila_my prod staging
```

![sq ping](/images/sq_ping_sakila.png)

## Groups

If you find yourself dealing with a large number of sources, `sq` provides a
simple mechanism to structure groups of sources. A typical handle looks like `@sales`.
But if you use a path structure in the handle like `@prod/sales`,
`sq` interprets that `prod` path as a _group_.

For example, let's say you had two databases, `customer` and `sales`, and two
environments, `dev` and `prod`. You might naively add sources `@dev_customer`,
`@dev_sales`, `@prod_customer`, and `@prod_sales`.

```shell
# This example is using a CSV data source, but it could be postgres, mysql, etc.
$ sq ls
@dev_customer   csv  customer.csv
@dev_sales      csv  sales.csv
@prod_customer  csv  customer.csv
@prod_sales     csv  sales.csv
```

Now, if you have dozens (or hundreds) of sources, interacting with them
becomes burdensome. Enter the _groups_ mechanism. Let's add these sources instead:
`@dev/customer`, `@dev/sales`, `@prod/customer`, `@prod/sales`.

```shell
$ sq ls
@dev/customer   csv  customer.csv
@dev/sales      csv  sales.csv
@prod/customer  csv  customer.csv
@prod/sales     csv  sales.csv
```

So, the `_` char has been replaced with `/`... what's the big difference you ask?

`sq` interprets `/`-separated path values in the handle as groups. By default,
you start out in the root group, represented by `/`. Use `sq group` to see
the active group:

```shell
$ sq group
/
```

Now, let's set the active group to `dev`, and note the different behavior of `sq ls`:

```shell
# Set the active group to "dev".
$ sq group dev
dev

# Now "sq ls" will only list the sources under "dev".
$ sq ls
@dev/customer  csv  customer.csv
@dev/sales     csv  sales.csv
```

You can use `sq group /` to reset the active group to the root group. But you can
also list the sources in a group without changing the active group:

```shell
$ sq ls prod
@prod/customer  csv  customer.csv
@prod/sales     csv  sales.csv
```

If you want to list the groups (as opposed to listing sources), use `ls -g`:

```shell
# Equivalent to "sq ls --group"
$ sq ls -g
/
dev
prod
```

As you can see above, there are three groups: `/` (the root group), `dev`, and `prod`.

You're not restricted to one level of grouping. A handle such as `@mom_corp/prod/europe/sales`
is perfectly valid, and the commands work intuitively. For example, to list all the subgroups
of `mom_corp/prod`:

```shell
$ sq ls -g mom_corp/prod
mom_corp/prod/europe
mom_corp/prod/na
mom_corp/prod/africa
```

{{< alert icon="👉" >}}
Groups effectively form a hierarchy, like a filesystem, where source handles
are equivalent to files, and groups are equivalent to directories.
{{< /alert >}}

When you have lots of sources and groups, use `sq ls -gv` (`--group --verbose`)
to see more detail on the hierarchical structure.

```shell
$ sq ls -gv
GROUP  SOURCES  TOTAL  SUBGROUPS  TOTAL  ACTIVE
/               4      2          2
dev    2        2                        active
prod   2        2
```

Here's a real-world example:

![sq ls -gv](/images/sq_ls_gv.png)

If you want to get really crazy, try the JSON output (`sq ls -gj`).

{{< alert icon="👉" >}}
You may have noticed by now that groups are _implicit_. A group "exists" when
there exists a source that has the group's path in the handle. Thus, there
is no command to "add a group". However, you can rename ([move](#move))
and [remove](#remove) groups.

```shell
# Rename a group, i.e. rename all the sources in the group.
$ sq mv old/group new/group

# Remove a group, i.e. remove all the sources in the group.
$ sq rm my/group
```

These commands are effectively batch operations on the sources in each group.
{{< /alert >}}

## Document source

A _document source_ is a source backed by a document or file such as [CSV](/docs/drivers/csv) or
[Excel](/docs/drivers/xlsx). Some functionality is not available for document sources.
For example, `sq` doesn't provide a mechanism to [insert](/docs/output#insert) query
results into an Excel file.

A document source's location can be a local file path, or an HTTP URL. For example:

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

[Parquet](/docs/drivers/parquet) is the exception: `sq` doesn't ingest it, because
[DuckDB](/docs/drivers/duckdb) can query the file directly.

You can also pipe data into `sq`:

```shell
$ cat actor.csv | sq '.data | .first_name, .last_name'
$ cat actor.csv | sq inspect
```

The piped data becomes a source with the handle [`@stdin`](/docs/query#stdin). If `sq` can't detect
the data's format, or detects the wrong format, specify the driver, e.g. `--ingest.driver csv`.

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

Each document source has its own on-disk cache, in a subdirectory of the main `sq`
[cache dir](/docs/cmd/cache-location). It holds the [ingest DB](#ingest) and, for a remote source,
the [downloaded](#download) document.

You don't usually need to think about the cache, but you can control it, for one source or for all
of them:

```shell
# Clear the cache for the active source
$ sq cache clear @active

# Clear the entire cache
$ sq cache clear

# Disable the ingest cache for @sakila_csv
$ sq cache disable @sakila_csv

# Disable the ingest cache by default
$ sq cache disable
```

See [`sq cache clear`](/docs/cmd/cache-clear), [`sq cache enable`](/docs/cmd/cache-enable),
[`sq cache disable`](/docs/cmd/cache-disable), and the
[`ingest.cache`](/docs/config#ingestcache) option. Disabling the ingest cache doesn't turn off
[download caching](#download).
