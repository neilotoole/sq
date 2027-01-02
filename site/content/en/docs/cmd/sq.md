---
title: "sq"
description: "Execute SLQ query against data source"
group: query
draft: false
images: []
menu:
  docs:
    parent: "cmd"
toc: true
url: /docs/cmd/sq
---

Use the root `sq` cmd to execute queries against data sources.

## Pipe Data

For file-based sources (such as CSV or XLSX), you can [`sq add`](/docs/cmd/add) the source file,
but you can also use the UNIX pipe mechanism:

```shell
$ cat ./example.xlsx | sq .Sheet1
```

Similarly, you can [`inspect`](/docs/cmd/inspect):

```shell
$ cat ./example.xlsx | sq inspect
```

## Predefined variables

The `--arg` flag passes a value to `sq` as a [predefined variable](/docs/query/#predefined-variables):

```shell
$ sq --arg first "TOM" '.actor | where(.first_name == $first)'
actor_id  first_name  last_name  last_update
38        TOM         MCKELLEN   2020-06-11T02:50:54Z
42        TOM         MIRANDA    2020-06-11T02:50:54Z
```

The value is always a string. To pass a number, a boolean or null, use
[`--argjson`](/docs/query/#numbers-booleans-and-null).

## Output

`sq` can output results in many formats.

| Flag         | Shorthand | Format                                       |
| ------------ | --------- | -------------------------------------------- |
| `--text`     | `-t`      | Text table                                   |
| `--vertical` | `-G`      | One column per line, for wide rows           |
| `--json`     | `-j`      | JSON                                         |
| `--jsona`    | `-A`      | LF-delimited JSON arrays                     |
| `--jsonl`    | `-J`      | LF-delimited JSON objects                    |
| `--raw`      | `-r`      | Raw bytes, without any encoding or delimiter |
| `--xlsx`     | `-x`      | Excel XLSX                                   |
| `--csv`      | `-C`      | CSV                                          |
| `--tsv`      |           | TSV                                          |
| `--markdown` |           | Markdown table                               |
| `--html`     |           | HTML table                                   |
| `--xml`      |           | XML                                          |
| `--yaml`     | `-y`      | YAML                                         |

By default, `sq` outputs to `stdout`. You can use shell redirection to write
`sq` output to a file:

```shell
$ sq --csv .actor  > actor.csv
```

But you can also use `--output` (`-o`) to specify a file:

```shell
$ sq --csv .actor -o actor.csv
```

If the file already exists, `sq` replaces it only when the command succeeds. If the command fails
or is canceled, the file is unchanged. That means the output can also be a file that the query
reads. For example, to remove rows from a CSV file:

```shell
$ sq '@people.data | where(.age > 45)' --csv -o people.csv
```

`sq` writes to a temporary file in the same directory, and then renames it over the old file. That
has some consequences:

- You need permission to create files in the directory, and to replace the old file. In a shared
  directory such as `/tmp`, you usually can't replace another user's file.
- If you run `sq` in a container, mount the output's directory, not only the file.
- Another hard link to the old file, or a program that already has it open (such as `tail -f`), keeps
  the old content.
- The new file has the old one's permissions, but not its extended attributes. Its access control
  list (ACL) is kept only on Linux.
- If you don't own the old file, you become the owner of the new one. If you aren't in the old file's
  group, the new file has a different group, and `sq` removes permissions as needed so that nobody
  else gains access.

The output can't be an existing SQLite or DuckDB database.

## Render SQL

Use `--render-sql` to print the SQL that `sq` would execute against the
target database, instead of running the SLQ query. Handy for debugging,
learning the SLQ-to-SQL mapping, or piping the rendered SQL into another
tool.

```sql
-- $ sq --render-sql '.actor | .[0:2]'
SELECT * FROM "actor" LIMIT 2 OFFSET 0
```

With `--json` or `--yaml`, `sq` prints a structured payload containing the original SLQ, the rendered
SQL, the dialect, the sources the query touches, and any `--arg` and `--argjson`
values. Here, `@sakila/sl3` is the active source:

```yaml
# $ sq --render-sql --yaml --arg first TOM '.actor | where(.first_name == $first) | .[0:2]'
args:
  first: TOM
slq: .actor | where(.first_name == $first) | .[0:2]
sql: SELECT * FROM "actor" WHERE "first_name" = 'TOM' LIMIT 2 OFFSET 0
dialect: sqlite3
sources:
  target: "@sakila/sl3"
  inputs:
    - "@sakila/sl3"
```

For cross-source queries, the rendered SQL targets the synthetic join
database; `sources.target` is the synthetic handle, and `sources.inputs`
lists each user source that would be staged into it. For example, joining
the `actor` table from a Postgres Sakila against the `film_actor` table
from a MySQL Sakila:

```yaml
# $ sq --render-sql --yaml '@sakila/pg.actor | join(@sakila/my.film_actor, .actor_id) | .first_name, .last_name, .film_id | .[0:5]'
slq: "@sakila/pg.actor | join(@sakila/my.film_actor, .actor_id) | .first_name, .last_name, .film_id | .[0:5]"
sql: SELECT "first_name", "last_name", "film_id" FROM "actor" INNER JOIN "film_actor" ON "actor"."actor_id" = "film_actor"."actor_id" LIMIT 5 OFFSET 0
dialect: sqlite3
sources:
  target: "@join_xukcx3ye"
  inputs:
    - "@sakila/pg"
    - "@sakila/my"
```

`sources.target` is the synthesized SQLite join DB into which both
inputs are staged before the rendered SQL runs against it.

A [Cassandra](/docs/drivers/cassandra#queries) source can't run most SQL, so `sq` often stages its
tables too. The CQL that reads each table is in `reads`:

```yaml
# $ sq --render-sql --yaml '@cass.payment | where(.customer_id == 1) | order_by(.amount-) | .[0:3]'
slq: "@cass.payment | where(.customer_id == 1) | order_by(.amount-) | .[0:3]"
sql: SELECT * FROM "payment" ORDER BY "amount" DESC LIMIT 3 OFFSET 0
dialect: sqlite3
sources:
  target: "@join_sy9xj4br"
  inputs:
    - "@cass"
reads:
  - source: "@cass"
    sql: SELECT * FROM "payment" WHERE "customer_id" = 1
```

Without `--json` or `--yaml`, `sq` prints each read as a comment before the SQL. If the join database
runs the SQL, another comment names its dialect:

```sql
-- $ sq --render-sql '@cass.payment | where(.customer_id == 1) | order_by(.amount-) | .[0:3]'
-- @cass: SELECT * FROM "payment" WHERE "customer_id" = 1
-- sqlite3:
SELECT * FROM "payment" ORDER BY "amount" DESC LIMIT 3 OFFSET 0
```

## Override active source

As explained in the [sources](/docs/source#active-source) section,
when you [`add`](/docs/cmd/add) your first source, it becomes the active source. That means
that queries without an explicit `@handle` are assumed to refer to the
active source. You can change the active source using [`sq src @othersrc`](/docs/cmd/src).

Sometimes you may want to override the active source just for a single query.
You can do that using the `--src` flag:

```shell
# Show the active source
$ sq src
@staging

$ sq  '.actor | count'
count
200

# Execute the same query, this time against @prod
$ sq --src @prod '.actor | count'
count
199
```

## Override active schema

Similarly, you can override the active [schema](/docs/concepts#schema--catalog)
using `--src.schema`. For example,
let's say you have a Postgres source `@customers`, with a schema for each
customer. Use `--src.schema=SCHEMA_NAME` to override the active schema:

```shell
$ sq --src.schema=acme '.orders | count'
count
200

$ sq --src.schema=momcorp '.orders | count'
count
300
```

You can use the `sq` builtin [`schema()`](/docs/query/functions#schema) function to output the active schema:

```shell
$ sq --src.schema=acme 'schema()'
schema()
acme
```

`--src.schema` can also override the active [catalog](/docs/concepts#schema--catalog), using the
form `catalog.schema`. For example, say the same Postgres server has another catalog (database)
named `projects`, with a schema named `apollo`:

```shell
$ sq --src.schema=projects.apollo '.missions | count'
count
17
```

There's also an equivalent [`catalog()`](/docs/query/functions#catalog) builtin function
that returns the active catalog:

```shell
$ sq --src.schema=projects.apollo 'catalog(), schema()'
catalog()  schema()
projects   apollo
```

Not every driver can switch catalog this way. See the
[driver comparison](/docs/drivers#schema-and-catalog) for which ones can.
Document sources, such as CSV or Excel, don't accept `--src.schema` at all.

## Reference

Run `sq help --all` to see the full reference, or `sq help` for a short overview.

{{< readfile file="sq.help.txt" code="true" lang="text" >}}
