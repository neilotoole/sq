---
title: Tutorial
description: Learn sq by using it, with three small files.
lead: ""
draft: false
images: []
weight: 1030
toc: true
url: /docs/tutorial
---

In this tutorial, you'll use `sq` to explore a sample database, query it, join it to a CSV file, and
import data from Excel. Everything runs on your own computer, using three small files.

## Before you start

[Install `sq`](/docs/install) if you haven't already, then check that it works:

```shell
$ sq version
sq v0.59.0
```

The output on this page is from v0.59.0. If your version is older,
[upgrade](/docs/install#upgrade) first.

Next, create a directory for the tutorial, and download the sample files:

```shell
$ mkdir sq-tutorial && cd sq-tutorial
$ curl -fsSLO https://sq.io/testdata/sakila.db
$ curl -fsSLO https://sq.io/testdata/film.csv
$ curl -fsSLO https://sq.io/testdata/xl_demo.xlsx
```

{{< alert icon="👉" >}}
`sq` can complete commands, flags, handles and table names. Press `TAB` as you type to try it. If
nothing happens, set up [shell completion](/docs/install#shell-completion).
{{< /alert >}}

## Add a source {#basics}

`sakila.db` is a SQLite database for a fictional DVD rental store. To use it, add it to `sq` as a
[source](/docs/source):

```shell
$ sq add ./sakila.db --handle @tutorial_db --active
@tutorial_db  sqlite3  sakila.db
```

`@tutorial_db` is the source's _handle_, the name you use to refer to it. `sq` worked out for
itself that the file is a SQLite database.

To list your sources, use `sq ls`:

```shell
$ sq ls
@tutorial_db*  sqlite3  sakila.db
```

The asterisk marks the [active source](/docs/source#active-source), the one that `sq` uses if you
don't name another. That's what `--active` did. If you already use `sq`, you'll see your other
sources here too.

## Look around

Use [`sq inspect`](/docs/inspect) to see what's in the database:

```shell
$ sq inspect @tutorial_db
SOURCE        DRIVER   NAME       FQ NAME         SIZE   TABLES  VIEWS  LOCATION
@tutorial_db  sqlite3  sakila.db  sakila.db.main  5.9MB  16      7      sqlite3:///private/tmp/sq-tutorial/sakila.db

NAME                        TYPE   ROWS   COLS
actor                       table  200    actor_id, first_name, last_name, last_update
address                     table  603    address_id, address, address2, district, city_id, postal_code, phone, last_update
category                    table  16     category_id, name, last_update
[...]
```

To look at one table, add its name to the handle. Add `-v` (`--verbose`) for more detail, such as
column types, keys and indexes:

```shell
$ sq inspect @tutorial_db.actor -v
NAME   TYPE   ROWS  COLS  NAME         TYPE         PK  AUTO      FK  INDEXES              UNIQUE
actor  table  200   4     actor_id     INTEGER      pk  auto_inc
                          first_name   VARCHAR(45)
                          last_name    VARCHAR(45)                    idx_actor_last_name
                          last_update  TIMESTAMP
```

To browse the same details interactively, try [`sq explore`](/docs/cmd/explore), which is in early
beta.

## Query

A query starts with a table. Each `|` passes the result to the next step, as in
[jq](https://jqlang.github.io/jq/). This one gets the first three rows of `actor`:

```shell
$ sq '@tutorial_db.actor | .[0:3]'
actor_id  first_name  last_name  last_update
1         PENELOPE    GUINESS    2006-02-15T04:34:33Z
2         NICK        WAHLBERG   2006-02-15T04:34:33Z
3         ED          CHASE      2006-02-15T04:34:33Z
```

Put a query in single quotes if it contains spaces, or characters such as `|`, `(` or `[`.
Otherwise, your shell tries to interpret them.

Because `@tutorial_db` is the active source, you can leave out the handle.

To filter rows, use [`where`](/docs/query#filter-results-where):

```shell
$ sq '.actor | where(.first_name == "MARY")'
actor_id  first_name  last_name  last_update
66        MARY        TANDY      2006-02-15T04:34:33Z
198       MARY        KEITEL     2006-02-15T04:34:33Z
```

You can also sort the rows, and choose which columns to show:

```shell
$ sq '.customer | order_by(.last_name) | .first_name, .last_name | .[0:3]'
first_name  last_name
RAFAEL      ABNEY
NATHANIEL   ADAM
KATHLEEN    ADAMS
```

To summarize, use [`group_by`](/docs/query#group_by) with a function such as `count`. This counts
the films with each rating:

```shell
$ sq '.film | group_by(.rating) | .rating, count'
rating  count
G       178
NC-17   210
PG      194
PG-13   223
R       195
```

There's much more in the [query guide](/docs/query).

### Use SQL instead

If you'd rather write SQL, use [`sq sql`](/docs/cmd/sql):

```shell
$ sq sql 'SELECT first_name, last_name FROM actor LIMIT 3'
first_name  last_name
PENELOPE    GUINESS
NICK        WAHLBERG
ED          CHASE
```

To see the SQL that `sq` generates for a query, use `--render-sql`. This doesn't run the query:

```shell
$ sq --render-sql '.actor | where(.first_name == "MARY")'
SELECT * FROM "actor" WHERE "first_name" = 'MARY'
```

## Join

The `film_actor` table links actors to films. To list actors with their films,
[join](/docs/query#joins) the three tables on the columns they share. A long query is easier to read
on several lines:

```shell
$ sq '.actor
  | join(.film_actor, .actor_id)
  | join(.film, .film_id)
  | .first_name, .last_name, .title
  | .[0:3]'
first_name  last_name  title
PENELOPE    GUINESS    ACADEMY DINOSAUR
PENELOPE    GUINESS    ANACONDA CONFESSIONS
PENELOPE    GUINESS    ANGELS LIFE
```

## Change the output

So far, the output has been text for reading. For a script, you might want
[JSON](/docs/output#json):

```shell {output=json}
$ sq '.actor | .first_name, .last_name | .[0:2]' --json
[
  {
    "first_name": "PENELOPE",
    "last_name": "GUINESS"
  },
  {
    "first_name": "NICK",
    "last_name": "WAHLBERG"
  }
]
```

Or CSV:

```shell
$ sq '.actor | .first_name, .last_name | .[0:2]' --csv
first_name,last_name
PENELOPE,GUINESS
NICK,WAHLBERG
```

To save the result to a file, add `--output` (`-o`). This creates an Excel workbook:

```shell
$ sq .actor --xlsx --output actor.xlsx
```

See [output](/docs/output) for the other formats.

## Work with files {#stdin}

`sq` queries files in the same way as databases. For a quick look at a file, pipe it in. A CSV file
has one table, named `data`:

```shell
$ cat film.csv | sq '.data | .title, .release_year | .[0:3]'
title             release_year
ACADEMY DINOSAUR  2006
ACE GOLDFINGER    2006
ADAPTATION HOLES  2006
```

If you'll use a file more than once, add it as a source. Add both the CSV file and the Excel
workbook:

```shell
$ sq add film.csv
@film  csv  film.csv

$ sq add xl_demo.xlsx
@xl_demo  xlsx  xl_demo.xlsx
```

This time, `sq` chose the handles, based on the file names.

In an Excel workbook, each sheet is a table:

```shell
$ sq inspect @xl_demo
SOURCE    DRIVER  NAME          FQ NAME       SIZE   TABLES  VIEWS  LOCATION
@xl_demo  xlsx    xl_demo.xlsx  xl_demo.xlsx  9.7KB  2       0      /private/tmp/sq-tutorial/xl_demo.xlsx

NAME     TYPE   ROWS  COLS
address  table  2     address_id, street, city, state, zip, country
person   table  7     uid, username, email, address_id
```

You can even join sheets:

```shell
$ sq '@xl_demo.person | join(.address, .address_id) | .username, .city | .[0:3]'
username    city
neilotoole  Washington
ksoze       Ulan Bator
tesla       Washington
```

### Join across sources

A join can also use tables from different sources. Here, the actors come from the SQLite database,
and the film titles come from the CSV file:

```shell
$ sq '.actor
  | join(.film_actor, .actor_id)
  | join(@film.data, .film_id)
  | .first_name, .last_name, .title
  | .[0:3]'
first_name  last_name  title
PENELOPE    GUINESS    ACADEMY DINOSAUR
PENELOPE    GUINESS    ANACONDA CONFESSIONS
PENELOPE    GUINESS    ANGELS LIFE
```

## Write to a database {#insert--modify}

Use [`--insert`](/docs/output#insert) to write a query's results to a database table instead of the
terminal. This imports two columns from the Excel workbook:

```shell
$ sq '@xl_demo.person | .uid, .username' --insert @tutorial_db.person
7 rows inserted into @tutorial_db.person

$ sq '.person | .[0:3]'
uid  username
1    neilotoole
2    ksoze
3    kubla
```

The `person` table didn't exist, so `sq` created it.

### Compare tables

Before you change some data, make a copy of the table with [`sq tbl copy`](/docs/cmd/tbl-copy):

```shell
$ sq tbl copy .person .person_backup
Copied table: @tutorial_db.person --> @tutorial_db.person_backup (7 rows copied)
```

Then change a row. This uses SQL, because `sq`'s own query language only reads data:

```shell
$ sq sql "UPDATE person SET username = 'caesar' WHERE uid = 6"
1 row affected
```

[`sq diff`](/docs/diff) shows what's different between two tables:

```shell {output=diff}
$ sq diff @tutorial_db.person_backup @tutorial_db.person --data
--- @tutorial_db.person_backup
+++ @tutorial_db.person
@@ -3,5 +3,5 @@
 3  kubla
 4  tesla
 5  augustus
-6  julius
+6  caesar
 7  plato
… (no usable primary key; rows aligned by position, so an insert, a delete, or the same rows in a different order show as changes)
```

The last line is there because the imported table has no primary key, so `sq` compares the rows in
order.

### Undo the change

To go back, empty the table with [`sq tbl truncate`](/docs/cmd/tbl-truncate), then fill it from the
copy:

```shell
$ sq tbl truncate .person
Truncated 7 rows from @tutorial_db.person

$ sq .person_backup --insert @tutorial_db.person
7 rows inserted into @tutorial_db.person
```

If you run `sq diff` again, it prints nothing, because the tables match. You can now delete both
tables with [`sq tbl drop`](/docs/cmd/tbl-drop):

```shell
$ sq tbl drop .person .person_backup
Dropped table @tutorial_db.person
Dropped table @tutorial_db.person_backup
```

## Connect to a database server {#sql-sources}

You can do all of this with a database server too. If you have
[Docker](https://docs.docker.com/get-started/get-docker/), you can try it with a Postgres version of
the same sample database:

```shell
$ docker run -d --rm --name sakila_pg -p 5432:5432 sakiladb/postgres:latest
```

If port 5432 is already in use, use `-p 5433:5432` instead, and change `localhost` to
`localhost:5433` in the next command.

Give it a few seconds to start, then add it as a source. With `-p`, `sq` asks for the password, so
that it doesn't end up in your shell history. The password is `p_ssW0rd`:

```shell
$ sq add 'postgres://sakila@localhost/sakila' -p --handle @sakila_pg
Password: [ENTER]
@sakila_pg  postgres  sakila@localhost/sakila
```

{{< alert icon="👉" >}}
By default, `sq` saves the password in its config file. For a real database, add `--store keyring`
to save it in your operating system's keyring instead. See [Secrets](/docs/secrets).
{{< /alert >}}

You can query Postgres in the same way as SQLite:

```shell
$ sq '@sakila_pg.actor | .[0:3]'
actor_id  first_name  last_name  last_update
1         PENELOPE    GUINESS    2006-02-15T04:34:33Z
2         NICK        WAHLBERG   2006-02-15T04:34:33Z
3         ED          CHASE      2006-02-15T04:34:33Z
```

You can also copy data from one database to another. This copies a table from Postgres to SQLite:

```shell
$ sq @sakila_pg.actor --insert @tutorial_db.actor_pg
200 rows inserted into @tutorial_db.actor_pg
```

When you've finished, stop the container. This also deletes it:

```shell
$ docker stop sakila_pg
```

## Clean up

Remove the tutorial's sources from `sq`. This doesn't delete the files:

```shell
$ sq rm @tutorial_db @film @xl_demo @sakila_pg
```

If you skipped the Postgres step, leave out `@sakila_pg`.

If you had a different active source before the tutorial, make it active again with
[`sq src`](/docs/cmd/src), for example `sq src @sales`.

You can now delete the `sq-tutorial` directory.

## Next steps

- [Add your own databases and files](/docs/source#add) as sources. Each type has
  [its own page](/docs/drivers) with more details.
- Learn the rest of the query language in the [query guide](/docs/query).
- Browse the [cookbook](/docs/cookbook) for ready-made recipes.
- Use `sq help` to find a command, or `sq help inspect` for help with one.
