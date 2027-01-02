---
name: sq
description: >-
  Use when the user mentions sq, SLQ, an @handle data source, or wants to
  query, inspect, convert, diff or copy data in SQL databases (Postgres,
  MySQL, SQL Server, SQLite, DuckDB, ClickHouse, Oracle, rqlite,
  Databricks, BigQuery, Cassandra) or files (CSV, TSV, JSON, Excel) from the
  command line, including joins across sources and writing query results to
  another database.
license: MIT
compatibility: Requires the sq CLI on PATH; install from https://sq.io/docs/install/
metadata:
  author: Todd Papaioannou
  homepage: https://sq.io
---

# sq (CLI)

`sq` queries SQL databases and data files with SLQ, a jq-like language, or with
native SQL, and writes the results as text, JSON, CSV, Excel and more, or into
another database. Docs: [sq.io](https://sq.io/). This skill is for using an
installed `sq`. Use `sq help <command> flags` for the complete flag list. On older
versions that don't recognize the `flags` topic, use `sq <command> --help`.

## Sources and handles

Each data source has a **handle** such as `@sakila_pg`. `sq add` creates one:

```shell
sq add ./data.csv                                          # handle derived from the name: @data
sq add 'postgres://alice@db.acme.com/sakila' -p --handle @pg    # prompts for the password
sq add https://sq.io/testdata/actor.csv                    # remote file, downloaded
sq ls                                                      # list sources; -j for JSON
sq src @pg                                                 # set the active source
sq ping @pg
sq rm @pg; sq mv @pg @prod/pg                              # remove; rename (groups: @group/name)
```

New handles and groups must be lowercase: `@sales_db`, not `@Sales_DB`.

`sq add` connects to the source before saving it, and fails if it can't reach
it. `--skip-verify` saves the source without connecting.

A query without a handle runs against the **active source**. `--src @h`
overrides it for one command, and `--src.schema` picks a schema (and/or
catalog) for one command.

### Passwords without a prompt

`-p` prompts, which an agent cannot answer. Use one of these instead:

```shell
# A placeholder, resolved at connect time. Schemes: env, file, keyring, op.
# The config stores only the reference, never the password.
sq add 'postgres://alice:${env:DB_PASSWORD}@db/sakila'
sq add 'postgres://alice:${file:/run/secrets/db_pw}@db/sakila'

# -p reads the password from stdin when stdin has input. The password is then
# stored in the config file, unless you also pass --store keyring.
sq add 'postgres://alice@db/sakila' -p <<< "$DB_PASSWORD"
```

Prefer a placeholder for anything that matters.

Single-quote placeholders so the shell does not expand them. `sq add` resolves
the placeholder to detect the driver and to connect, so the secret must be
available then. If it isn't, pass both `--driver` and `--skip-verify`.
`--store keyring` saves the secret in the OS keyring instead of the config file.
Output redacts passwords: `--reveal` shows them, and `--reveal --expand` also
shows the resolved values of placeholders. See
[Secrets](https://sq.io/docs/secrets/).

## Query with SLQ

A query is a pipeline of segments: a table, then filters, columns, and so on.

```shell
sq '@sakila.actor | .first_name, .last_name | .[0:10]'      # columns, first 10 rows
sq '@sakila.actor | where(.actor_id < 3 && .first_name != "NICK")'  # filter
sq '@sakila.actor | where(startswith(.last_name, "B"))'      # string match
sq '@sakila.film | order_by(.length-) | .title, .length'     # sort; trailing - is descending
sq '@sakila.film | group_by(.rating) | .rating, count'       # group
sq '@sakila.payment | sum(.amount), avg(.amount), max(.amount)'  # aggregates
sq '@sakila.actor | count'                                   # row count
sq '@sakila | .actor | join(.film_actor, .actor_id)'          # join on a shared column
sq '@csv_people.data | join(@pg.address, .address_id)'      # join across sources
sq --render-sql '@sakila.actor | .[0:2]'                     # show the SQL, don't run it
```

File sources expose their rows as the table `.data`; an Excel source has one
table per sheet. String functions: `contains`, `startswith`, `endswith`, `like`
(SQL wildcards), each with a case-insensitive `i` form (`icontains`). Aggregates:
`count`, `count_unique`, `sum`, `avg`, `min`, `max`. Full syntax:
[Query language](https://sq.io/docs/query/).

Native SQL goes through `sq sql`, which also runs statements:

```shell
sq sql --src @pg 'SELECT COUNT(*) AS n FROM film'
sq sql --src @pg --insert @local.recent 'SELECT * FROM rental WHERE rental_date > now() - interval '"'"'7 days'"'"''
```

The argument can have several statements. They run as a script does, and every result is printed.
With `--insert`, it must be a single query. In v0.59.0 and earlier, pass exactly one
statement. To run a SQL script, use `--script`, which all of the SQL databases support:

```shell
sq sql --src @local --script schema.sql
sq sql --src @local --script - < schema.sql  # without --script -, stdin is a data source
```

It stops at the first error, whose message has the line number, and adds no transaction of its own.

## Output

Default output is a text table. Format flags: `-j` JSON, `-J` JSON Lines, `-A`
JSON arrays, `-C` CSV, `--tsv`, `-y` YAML, `--xml`, `--markdown`, `--html`,
`-x` XLSX, `-r` raw, `--vertical` one column per line, so that a person can read
wide rows; `-H` drops the header row (but not the names in `--vertical`), `-c` compacts,
`-o FILE` writes to a file. See [Output](https://sq.io/docs/output/).

```shell
sq -j '@sakila.actor | .[0:5]'                              # JSON for parsing
sq -x '@sakila.actor' -o actor.xlsx                          # Excel file
sq --insert @pg.actor_copy '@sakila.actor'                   # write rows to a table (created if missing, except on Cassandra)
```

To write into a new local database, add an empty SQLite file first:
`sq add --driver=sqlite3 ./out.db --handle @out`, then `--insert @out.tbl`.

## JSON output and schemas

For programmatic use, prefer `-j`, and put `--error.format json` right after `sq`:
`sq --error.format json inspect @h`. If `FORCE_COLOR` is set, add `-M` to keep color codes out of the
JSON.

Check the exit code before you use the output:

| Code  | Meaning                                                                              |
| ----- | ------------------------------------------------------------------------------------ |
| `0`   | Success, including a query that finds no rows                                        |
| `1`   | Error. Also, a failed `sq ping`, or a difference found by `sq diff`                  |
| `2`   | Any error in `sq diff`                                                               |
| `141` | Harmless: the reader closed the pipe early, as in `sq ... \| head`                   |
| Any   | If `sq` runs a program that fails, such as an editor or `op`, the program's own code |

- An error is an object with an `error` field on stderr. It's still plain text if `sq` fails early,
  for example on a bad flag or an unreadable config. If `sq` runs another program, such as an
  editor, that program's messages come before the JSON.
- A failed `sq ping` and an `sq diff` difference are results, so they go to stdout, with no error
  message on stderr.
- If a query fails partway, stdout can have valid JSON that's missing rows, so don't use it.
- A failed write or `--script` can already have changed the database. Check before you retry.

See [Errors](https://sq.io/docs/errors/).

Query results with `-j` are an array of row objects keyed by column name. `--insert` and
a single statement run with `sq sql` print an object with `target` and `rows_affected` instead. A
script, or an argument with several statements, prints an object with `target`, `statements` and
`rows_affected`. If it has queries, stdout has one array for each, and that object goes to stderr.

A count that `sq` doesn't know is `null`: `rows_affected`, and `row_count` in `sq inspect`. Don't take
it for zero. For a script, `rows_affected` is the sum of what the database reports, which usually
leaves out the rows that a procedure or a block changes. In v0.61.0, `row_count` is `-1` instead, and
`rows_affected` is `-1`, or absent for a script. In earlier versions, an unknown `row_count` can also
be `0`, as for a ClickHouse view.

From v0.57.0 (see `sq version`), the JSON output of these commands has a JSON Schema: `inspect`,
`ls`, `src`, `add`, `mv`, `rm`, `group`, `driver ls`, `version`, `cache location`, `cache stat`,
`config location` and `help`. So does that of `tbl copy` and `tbl truncate`, in versions after
v0.61.0. Queries and `sq sql` have none. Put `--jsonschema` after the full command, in place of
`-j`, to print the schema without running the command. It reads no config and makes no connection,
and the source doesn't have to exist, so you can learn the shape of the output before you write a
`jq` filter:

```shell
sq inspect @sakila.actor --jsonschema | jq '.examples[0]'  # sample output
sq inspect @sakila.actor --jsonschema | jq '.required'     # ["columns","name","row_count"]
sq inspect @sakila --overview --jsonschema                 # arguments and flags pick the schema
sq help inspect --json | jq '.commands.inspect.modes'      # each schema and what selects it
sq jsonschema error                                        # schema for --error.format json
```

`required` lists the fields that are always present in the object it describes; other fields can
be absent. Array items and nested objects are described under `$defs`, each with its own
`required`. `sq src -j` prints `null` when no source is active. `sq help <command> --json`
describes a command's arguments, flags and examples; name the command, because `sq help --json`
alone is about 500 KB. An older `sq` rejects `--jsonschema` and `help --json` as unknown flags;
use `sq <command> --help` instead. See [JSON Schema](https://sq.io/docs/jsonschema/).

## Piping data in

`sq` reads a file from stdin and queries it as `.data` (by sheet for Excel, and by table for a
SQLite or DuckDB file).
Detection fails on a CSV or TSV with only one column, or with two columns and fewer than three
rows, and can pick CSV for a TSV whose values contain commas; name the driver with
`--ingest.driver`. `sq` detects a header row when
a first-row value is a different type from the values below and doesn't fit them. If every column is
text (UUIDs count as text), it assumes a header unless a first-row value looks like data: blank,
`NULL`, a number, date, email or URL, or repeated in its column. When you know the answer, say so
with `--ingest.header` or `--ingest.header=false`. Without the latter, headerless all-text data can
lose its first row to the column names:

```shell
cat people.csv | sq --ingest.driver=csv '.data | .name, .email'
cat no_header.csv | sq --ingest.driver=csv --ingest.header=false '.data | .A, .B'
cat data.xlsx | sq '.sheet1 | .[0:10]'
```

Piped data is the source `@stdin`, and it is the active source for that command unless `--src`
names another. In a join, a table without a handle comes from the leftmost table's source, so name
`@stdin` when the leftmost table comes from another source:

```shell
cat actor.csv | sq '@db.film_actor | join(@stdin.data, .actor_id)'
```

## Inspect, diff, tables

| Command                             | Purpose                                                                              |
| ----------------------------------- | ------------------------------------------------------------------------------------ |
| `sq inspect @h` / `@h.table`        | Schema, columns, row counts. `-j` for JSON. [Docs](https://sq.io/docs/inspect/)      |
| `sq inspect @h -f mermaid-erd`      | Entity-relationship diagram; also `--markdown`, `--html`, `-f svg-erd`, `-f png-erd` |
| `sq diff @a @b` (BETA)              | Compare metadata or row data of sources or tables. [Docs](https://sq.io/docs/diff/)  |
| `sq tbl copy` / `truncate` / `drop` | Table operations. [Copy](https://sq.io/docs/cmd/tbl-copy/)                           |
| `sq driver ls`                      | Drivers in this build                                                                |
| `sq config ls` / `get` / `set`      | Options. [Config](https://sq.io/docs/config/)                                        |
| `sq cache clear @h`                 | Drop cached ingest data for a file source (stale results after a file change)        |

## Driver notes (load on demand)

When the task involves a specific driver (connection strings, versions,
caveats), open its reference file:

| Driver (`sq driver ls`) | Reference                                            |
| ----------------------- | ---------------------------------------------------- |
| `sqlite3`               | [references/sqlite3.md](references/sqlite3.md)       |
| `duckdb`                | [references/duckdb.md](references/duckdb.md)         |
| `postgres`              | [references/postgres.md](references/postgres.md)     |
| `mysql`                 | [references/mysql.md](references/mysql.md)           |
| `sqlserver`             | [references/sqlserver.md](references/sqlserver.md)   |
| `clickhouse`            | [references/clickhouse.md](references/clickhouse.md) |
| `oracle`                | [references/oracle.md](references/oracle.md)         |
| `rqlite`                | [references/rqlite.md](references/rqlite.md)         |
| `databricks`            | [references/databricks.md](references/databricks.md) |
| `bigquery`              | [references/bigquery.md](references/bigquery.md)     |
| `cassandra`             | [references/cassandra.md](references/cassandra.md)   |
| `csv`                   | [references/csv.md](references/csv.md)               |
| `tsv`                   | [references/tsv.md](references/tsv.md)               |
| `json`                  | [references/json.md](references/json.md)             |
| `jsona`                 | [references/jsona.md](references/jsona.md)           |
| `jsonl`                 | [references/jsonl.md](references/jsonl.md)           |
| `xlsx`                  | [references/xlsx.md](references/xlsx.md)             |

More: [Drivers](https://sq.io/docs/drivers/), [Tutorial](https://sq.io/docs/tutorial/),
[Cookbook](https://sq.io/docs/cookbook/), [Concepts](https://sq.io/docs/concepts/).
