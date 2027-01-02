---
title: "Cookbook"
description: Ready-made recipes for common tasks.
draft: false
images: []
weight: 1040
toc: true
url: /docs/cookbook
---

This cookbook demonstrates how to perform various tasks using `sq`.

- If not otherwise specified, assume the `@sakila/sl3` data source is present.
  Download [`sakila.db`](https://sq.io/testdata/sakila.db) and add it with
  `sq add ./sakila.db --handle @sakila/sl3`.
- The snippets were created on macOS (using `zsh`).
- Some of these examples require [jq](https://jqlang.github.io/jq/).

## List table names

List the tables of the active source:

```shell
$ sq inspect -j | jq -r '.tables[] | .name'
actor
address
category
[...]
```

List the tables of a named source (`@sakila/sl3` in this example):

```shell
$ sq inspect @sakila/sl3 -j | jq -r '.tables[] | .name'
actor
address
category
[...]
```

## List foreign keys

List the foreign keys in a source:

```shell
$ sq inspect @sakila/sl3 -j | jq -r '
  .tables[]
  | .fk.outgoing[]?
  | "\(.table).\(.columns | join(",")) -> \(.ref_table).\(.ref_columns | join(","))"'
address.city_id -> city.city_id
city.country_id -> country.country_id
customer.address_id -> address.address_id
customer.store_id -> store.store_id
[...]
```

Each line has the table and columns that declare the foreign key, then the table and columns that it
points to. See [Foreign keys](/docs/inspect#foreign-key-relationships) in the inspect guide.

If the database has schemas, this lists the foreign keys declared in the active schema. A foreign key
that points to a table in another schema also has a `ref_schema` field, which this doesn't print.

## List non-unique indexes

List the indexes that aren't unique, with their columns:

```shell
$ sq inspect @sakila/sl3 -j | jq -r '
  .tables[]
  | .indexes[]?
  | select(.unique == false)
  | "\(.table).\(.name) (\(.columns | join(",")))"'
actor.idx_actor_last_name (last_name)
address.idx_fk_city_id (city_id)
city.idx_fk_country_id (country_id)
customer.idx_customer_last_name (last_name)
[...]
```

If an index uses an expression, such as `lower(title)`, that column's name is blank. An index with only
expressions isn't listed. See
[Unique constraints and indexes](/docs/inspect#unique-constraints-and-indexes) in the inspect guide.

## List partitioned tables

List the tables in a ClickHouse source that are split into partitions. In this example, `@sakila/ch`
has one, the `visits` table that the [inspect guide](/docs/inspect#layout) shows how to create:

```shell
$ sq inspect @sakila/ch -j | jq -r '.tables[] | select(.layout.partitioning) | .name'
visits
```

This isn't useful for Cassandra, where every table is partitioned.

## Export all table data to CSV

With `@sakila/sl3` as the active source:

```shell
$ sq inspect -j | jq -r '.tables[] | .name' | xargs -I % sq .% --csv --output %.csv

$ ls
actor.csv    category.csv  country.csv   film.csv        film_category.csv  inventory.csv  payment.csv  staff.csv
address.csv  city.csv      customer.csv  film_actor.csv  film_text.csv      language.csv   rental.csv   store.csv
```

The above snippet will:

- invoke `sq inspect` on the active source (`@sakila/sl3`) and output in JSON
- pipe that JSON to jq, and filter for just the table names
- pipe those table names to `xargs`
- `xargs` invokes `sq .% --csv --output %.csv` for each table name (e.g. `sq .actor --csv --output actor.csv`)
- thus the content of each table is outputted in CSV format to an individual `.csv` file.

## Import JSON Array to database

```shell {output=json}
$ wget https://github.com/neilotoole/sq/raw/master/drivers/json/testdata/actor.jsona

$ cat actor.jsona
[1, "PENELOPE", "GUINESS", "2006-02-15T04:34:33Z"]
[2, "NICK", "WAHLBERG", "2006-02-15T04:34:33Z"]
[3, "ED", "CHASE", "2006-02-15T04:34:33Z"]
[...]
```

Add the file as a source, and import its data:

```shell
$ sq add actor.jsona --handle @actor_jsona
@actor_jsona  jsona  actor.jsona

# Insert the first 10 rows from that JSONA source into a new table "actor_jsona" in the SQLite source "@sakila/sl3"
$ sq '@actor_jsona.data | .[0:10]' --insert @sakila/sl3.actor_jsona
10 rows inserted into @sakila/sl3.actor_jsona
```

## Import JSON Lines to database

```shell {output=json}
$ wget https://github.com/neilotoole/sq/raw/master/drivers/json/testdata/actor.jsonl

$ cat actor.jsonl
{"actor_id": 1, "first_name": "PENELOPE", "last_name": "GUINESS", "last_update": "2006-02-15T04:34:33Z"}
{"actor_id": 2, "first_name": "NICK", "last_name": "WAHLBERG", "last_update": "2006-02-15T04:34:33Z"}
{"actor_id": 3, "first_name": "ED", "last_name": "CHASE", "last_update": "2006-02-15T04:34:33Z"}
[...]
```

Add the file as a source, and import its data:

```shell
$ sq add actor.jsonl --handle @actor_jsonl
@actor_jsonl  jsonl  actor.jsonl

# Insert the first 10 rows from that JSONL source into a new table "actor_jsonl" in the SQLite source "@sakila/sl3"
$ sq '@actor_jsonl.data | .[0:10]' --insert @sakila/sl3.actor_jsonl
10 rows inserted into @sakila/sl3.actor_jsonl
```

## Access macOS Messages.app DB

Being that macOS `Messages.app` uses SQLite to store its data, you can use `sq`
to poke around.

Here we'll count the number of messages sent and received over the years.

```shell
$ cat ~/Library/Messages/chat.db | sq '.message | count'
count
215439
```

I'm sure millennials will scoff at that amateur number 👴🏻.

{{< alert icon="👉" >}}
Note that you'll need to enable macOS [Full Disk Access](https://spin.atomicobject.com/search-imessage-sql/)
to read the `chat.db` file.
{{< /alert >}}

You can also pipe `chat.db` to `sq inspect` for a look at the schema.

![sq_inspect_macos_messages_chatdb.png](sq_inspect_macos_messages_chatdb.png)

{{< alert icon="👉" >}}
Like any other data source, if you find yourself piping `chat.db` to `sq` often,
just add it as a source.

```shell
$ sq add ~/Library/Messages/chat.db
@chat  sqlite3  chat.db

$ sq '@chat | .message | where(.is_from_me > 0) | count'
count
96294
```

{{< /alert >}}
