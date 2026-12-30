---
title: "sq"
description: "sq data wrangler"
lead: "wrangle data"
draft: false
images: []
---

{{% hero %}}
`sq` is a free/libre [open-source](https://github.com/neilotoole/sq) data wrangling swiss-army knife
to inspect, query, join, import, and export data. You could think of `sq`
as [jq](https://jqlang.github.io/jq/) for databases and documents, facilitating one-liners
like:

```shell
$ sq '@postgres_db | .actor | .first_name, .last_name | .[0:5]'
```

## Installation

{{< tabs name="sq-install" >}}
{{{< tab name="mac" codelang="shell" >}}$ brew install sq{{< /tab >}}

{{< tab name="linux" codelang="shell" >}}$ sudo /bin/sh -c "$(curl -fsSL https://sq.io/install.sh)"{{< /tab >}}}
{{< tab name="win" codelang="shell">}}$ scoop install sq{{< /tab >}}}

{{% tab name="more" %}}For Docker, Nix, binaries and more, see [other ways to install](/docs/install/other). For Arch or Alpine Linux, see the [install page](/docs/install#linux).{{% /tab %}}}
{{< /tabs >}}

For help, `sq help` is your starting point. And then see the [docs](/docs).

<!-- demo -->

{{< asciicast src="/casts/home-quick.cast" poster="npt:0:25" rows=17 autoPlay=true speed=3 idleTimeLimit=3 >}}
{{% /hero %}}

{{% block class="sq-aside" %}}

### Let's get this out of the way

<div class="sq-say">
<p><b>sq</b> <small>the command</small> <span>is pronounced like</span> <em>seek</em></p>
<p><b>SLQ</b> <small>its query language</small> <span>is pronounced like</span> <em>sleek</em></p>
</div>
{{% /block %}}

{{< formats >}}

## One CLI for all your data wrangling

Query a database, a spreadsheet or a JSON file the same way, or join one to another. Here's one query on
each of them: the three shortest R-rated films in the Sakila sample database.

{{< /formats >}}

<div class="sq-features">

{{% block class="sq-section-head" %}}

## Feature Highlights

Some feature highlights are shown below. For more, see the [docs](/docs),
including the [query guide](/docs/query), [tutorial](/docs/tutorial) and [cookbook](/docs/cookbook).
{{% /block %}}

{{% feature %}}

### Diff database tables

Use the [diff](/docs/diff) command to compare source metadata or row values.

<!-- demo -->

```shell {output=diff}
$ sq diff @sakila/staging.actor @sakila/prod.actor --data
sq diff --data @sakila/staging.actor @sakila/prod.actor
--- @sakila/staging.actor
+++ @sakila/prod.actor
@@ -198,5 +198,4 @@
 197       REESE         WEST          2006-02-15T04:34:33Z
 198       MARY          KEITEL        2006-02-15T04:34:33Z
 199       JULIA         FAWCETT       2006-02-15T04:34:33Z
-200       THORA         KELLY         2023-05-26T01:44:35Z
-201       LIAM          FARRELL       2006-02-15T04:34:33Z
+200       THORA         TEMPLE        2006-02-15T04:34:33Z
```

{{% /feature %}}

{{% feature %}}

### Import Excel worksheet into Postgres table

[Insert](/docs/output#insert) the contents of an Excel XLSX worksheet (from a sheet named `actor`)
into a new Postgres table named `xl_actor`. Note that the import mechanism
is reasonably sophisticated in that it tries to preserve data types.

<!-- demo -->

{{< asciicast src="/casts/excel-to-postgres.cast" poster="npt:9:00" rows=10 >}}
{{% /feature %}}

{{% feature %}}

### View metadata for a database

The `--json` flag to [`sq inspect`](/docs/inspect) outputs schema and other metadata in JSON.
Typically the output is piped to jq to select the interesting elements.

<!-- demo -->

{{< asciicast src="/casts/inspect-sakila-mysql-json.cast" poster="npt:9:00" rows=10 >}}
{{% /feature %}}

{{% feature %}}

### Get names of all columns in a MySQL table

<!-- demo -->

{{< asciicast src="/casts/table-column-names-mysql.cast" poster="npt:9:00" rows=10 >}}

Even easier, just get the metadata for the table you want:

```shell
$ sq inspect @sakila_my.actor -j | jq -r '.columns[] | .name'
```

{{% /feature %}}

{{% feature %}}

### Execute SQL query against SQL Server, insert results to SQLite

This snippet adds a (pre-existing) SQL Server source, and creates a
new [SQLite](/docs/drivers/sqlite) source. Then, a raw native SQL query is executed against
[SQL Server](/docs/drivers/sqlserver), and the results are inserted into SQLite.

<!-- demo -->

{{< asciicast src="/casts/sql-query-then-insert.cast" poster="npt:9:00" rows=10 >}}
{{% /feature %}}

{{% feature %}}

### Export all database tables to CSV

Get the (JSON) metadata for the active source; pipe that JSON to jq and
extract the table names; pipe the table names
to `xargs`, invoking `sq` once for each table, outputting a CSV file per table. This snippet
was tested on macOS.

<!-- demo -->

{{< asciicast src="/casts/export-all-tables-to-csv.cast" poster="npt:9:00" idleTimeLimit=0.5 rows=10 speed=2.5 >}}

If you instead wanted to use `sql` mode:

```shell
$ sq inspect -j | jq -r '.tables[] | .name' | xargs -I % sq sql 'SELECT * FROM %' --csv --output %.csv
```

{{% /feature %}}

{{% feature %}}

### Source commands

Commands to [add](/docs/cmd/add), [activate](/docs/cmd/src), [move](/docs/cmd/mv),
[list](/docs/cmd/ls), [group](/docs/cmd/group), [ping](/docs/cmd/ping)
or [remove](/docs/cmd/rm) sources.

<!-- demo -->

```shell
$ sq src                      # show active source
$ sq add ./actor.tsv          # add a source
$ sq src @actor_tsv           # set active source
$ sq ls                       # list sources
$ sq ls -v                    # list sources (verbose)
$ sq group                    # get active group
$ sq group prod               # set active group
$ sq mv @sales @prod/sales    # rename a source
$ sq ping /                   # ping all sources
$ sq rm @actor_tsv            # remove a source
```

{{< asciicast src="/casts/source-cmds.cast" poster="npt:9:00" idleTimeLimit=0.5 rows=10 speed=2 >}}
{{% /feature %}}

{{% feature %}}

### Database table commands

Convenient commands that act on database tables:
[copy](/docs/cmd/tbl-copy), [truncate](/docs/cmd/tbl-truncate), [drop](/docs/cmd/tbl-drop).

Note that `sq tbl copy` only applies within a single database.
If you want to copy a table from one database to another,
use the [`--insert`](/docs/output#insert) mechanism.

<!-- demo -->

```shell
$ sq tbl copy .actor .actor2  # copy table "actor" to "actor2", creating if necessary
$ sq tbl truncate .actor2     # truncate table "actor2"
$ sq tbl drop .actor2         # drop table "actor2"
```

{{< asciicast src="/casts/table-cmds.cast" poster="npt:9:00" idleTimeLimit=0.5 rows=10 speed=2 >}}
{{% /feature %}}

{{% feature %}}

### Query JSONL (e.g. log files)

[JSONL](/docs/output#jsonl) output is a row of JSON per line (hence "JSON Lines").
Lots of log output is like this.
We can use `sq`'s own [log](/docs/config/#logging) output as an example:

<!-- demo -->

```json lines
{"level":"debug","time":"00:07:48.799992","caller":"sqlserver/sqlserver.go:452:(*database).Close","msg":"Close database: @sakila_mssql | sqlserver | sqlserver://sakila:xxxxx@localhost?database=sakila"}
{"level":"debug","time":"00:07:48.800016","caller":"source/files.go:323:(*Files).Close","msg":"Files.Close invoked: has 1 clean funcs"}
{"level":"debug","time":"00:07:48.800031","caller":"source/files.go:61:NewFiles.func1","msg":"About to clean fscache from dir: /var/folders/68/qthwmfm93zl4mqdw_7wvsv7w0000gn/T/sq_files_fscache_2273841732"}
```

{{< asciicast src="/casts/query-jsonl-log-file.cast" poster="npt:9:00" idleTimeLimit=0.5 rows=10 speed=2 >}}
{{% /feature %}}

</div>
