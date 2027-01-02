---
title: Output
description: Print sq results as text, JSON, CSV, Excel and more, or write them to a file or database.
lead: ""
draft: false
images: []
weight: 1240
toc: true
url: /docs/output
---

By default, `sq` prints a text table. To get another format, add a flag such as `--json` or `--csv`:

```shell
$ sq '.actor | .[0:2]' --csv
actor_id,first_name,last_name,last_update
1,PENELOPE,GUINESS,2006-02-15T04:34:33Z
2,NICK,WAHLBERG,2006-02-15T04:34:33Z
```

You can also [write the results to a file](#write-to-a-file), or [insert them](#insert) into a
database.

## Formats

| Format                  | Flag              | Use it for                                         |
| ----------------------- | ----------------- | -------------------------------------------------- |
| [`text`](#text)         | `--text` `-t`     | Reading in the terminal. This is the default.      |
| [`vertical`](#vertical) | `--vertical` `-G` | Reading rows that are too wide for the terminal    |
| [`json`](#json)         | `--json` `-j`     | Scripts, and tools such as jq                      |
| [`jsonl`](#jsonl)       | `--jsonl` `-J`    | JSON with one object per line, such as for logs    |
| [`jsona`](#jsona)       | `--jsona` `-A`    | JSON with one array per line, without column names |
| [`csv`](#csv-tsv)       | `--csv` `-C`      | Spreadsheets and data tools                        |
| [`tsv`](#csv-tsv)       | `--tsv`           | The same, but separated by tabs                    |
| [`xlsx`](#xlsx)         | `--xlsx` `-x`     | Microsoft Excel                                    |
| [`markdown`](#markdown) | `--markdown`      | A table in a document, or a GitHub comment         |
| [`html`](#html)         | `--html`          | A table on a web page                              |
| [`xml`](#xml)           | `--xml`           | Tools that need XML                                |
| [`yaml`](#yaml)         | `--yaml` `-y`     | YAML files, or output that's easy to read          |
| [`raw`](#raw)           | `--raw` `-r`      | Binary data, such as an image or a PDF             |

Instead of a flag such as `--json`, you can use `--format json` (`-f json`). To change the default
format, set the [`format`](/docs/config#format) option:

```shell
$ sq config set format json
```

Queries can use all of these formats, but other commands support only some of them. To see which
ones, use `sq help COMMAND flags`, such as `sq help inspect flags`. [`sq inspect`](/docs/inspect) can also
print [diagrams](/docs/inspect/diagrams).

If a command doesn't support a format, its flag, such as `--csv`, gives an error. But if you choose
the format with `--format` or the `format` option, the command prints text instead.

### text

```shell
$ sq '.actor | .[0:2]'
actor_id  first_name  last_name  last_update
1         PENELOPE    GUINESS    2006-02-15T04:34:33Z
2         NICK        WAHLBERG   2006-02-15T04:34:33Z
```

### vertical

If a table has many columns, each row wraps in the terminal, and it's hard to tell which value belongs
to which column. `--vertical` (`-G`) prints one column per line instead, with a blank line between
rows:

```shell
$ sq --vertical '.customer | .[0:2]'
customer_id  1
store_id     1
first_name   MARY
last_name    SMITH
email        MARY.SMITH@sakilacustomer.org
address_id   5
active       1
create_date  2006-02-14T22:04:36Z
last_update  2006-02-15T04:57:20Z

customer_id  2
store_id     1
first_name   PATRICIA
last_name    JOHNSON
email        PATRICIA.JOHNSON@sakilacustomer.org
address_id   6
active       1
create_date  2006-02-14T22:04:36Z
last_update  2006-02-15T04:57:20Z
```

It's like `\G` in MySQL, or `\x` in `psql`. Values look the same as in [`text`](#text). To use it in a
script, choose a format such as [`json`](#json), which is easier to parse.

With [`sq diff --data`](/docs/diff#--format), it marks the values that changed, instead of whole rows.

### json

For a query, `--json` (`-j`) prints an array with one object per row:

```shell {output=json}
$ sq '.actor | .[0:2]' --json
[
  {
    "actor_id": 1,
    "first_name": "PENELOPE",
    "last_name": "GUINESS",
    "last_update": "2006-02-15T04:34:33Z"
  },
  {
    "actor_id": 2,
    "first_name": "NICK",
    "last_name": "WAHLBERG",
    "last_update": "2006-02-15T04:34:33Z"
  }
]
```

To remove the line breaks and extra spaces, add [`--compact`](#compact).

<span id="json-schema"></span>Other commands print different fields. To see which ones, use
`--jsonschema` instead of `--json`. This doesn't run the command:

```shell
$ sq inspect @sakila/pg.actor --jsonschema
```

See the [JSON Schema guide](/docs/jsonschema).

### jsonl

`--jsonl` (`-J`) prints [JSON Lines](https://jsonlines.org): one JSON object per line.

```shell {output=json}
$ sq '.actor | .[0:2]' --jsonl
{"actor_id": 1, "first_name": "PENELOPE", "last_name": "GUINESS", "last_update": "2006-02-15T04:34:33Z"}
{"actor_id": 2, "first_name": "NICK", "last_name": "WAHLBERG", "last_update": "2006-02-15T04:34:33Z"}
```

### jsona

`--jsona` (`-A`) prints one JSON array per line. It doesn't include the column names.

```shell {output=json}
$ sq '.actor | .[0:2]' --jsona
[1, "PENELOPE", "GUINESS", "2006-02-15T04:34:33Z"]
[2, "NICK", "WAHLBERG", "2006-02-15T04:34:33Z"]
```

<span id="csv"></span><span id="tsv"></span>

### csv, tsv

`--csv` (`-C`) separates the values with commas, and `--tsv` with tabs:

```shell
$ sq '.actor | .[0:2]' --tsv
actor_id	first_name	last_name	last_update
1	PENELOPE	GUINESS	2006-02-15T04:34:33Z
2	NICK	WAHLBERG	2006-02-15T04:34:33Z
```

### xlsx

`--xlsx` (`-x`) creates an Excel file. Use it with [`--output`](#write-to-a-file):

```shell
$ sq '.actor | .[0:2]' --xlsx --output actor.xlsx
```

![An Excel sheet with the first two rows of the actor table](sq_query_xlsx_excel.png)

The worksheet is named `data`. If [`sq sql`](/docs/cmd/sql#results) returns several results, the
file has a worksheet for each: `data`, `data2`, `data3` and so on.

Dates and times in the file use Excel's own formats. To change them, see
[Dates and times](#datetime).

Excel allows 32,767 characters in a cell, and counts some characters, such as emoji, as two. If a
value is longer, `sq` returns an error. Binary data is written as base64, so its limit is about
24 KB.

### markdown

```shell
$ sq '.actor | .[0:2]' --markdown
| actor_id | first_name | last_name | last_update |
| --- | --- | --- | --- |
| 1 | PENELOPE | GUINESS | 2006-02-15T04:34:33Z |
| 2 | NICK | WAHLBERG | 2006-02-15T04:34:33Z |
```

### html

`--html` prints a complete HTML page with one table. Some lines are left out here:

```shell {output=html}
$ sq '.actor | .[0:2]' --html
<!doctype html>
<html>
...
  <tbody>
    <tr>
      <td>1</td>
      <td>PENELOPE</td>
      <td>GUINESS</td>
      <td>2006-02-15T04:34:33Z</td>
    </tr>
...
</html>
```

### xml

```shell {output=xml}
$ sq '.actor | .[0:2]' --xml
<?xml version="1.0"?>
<records>
  <record>
    <actor_id>1</actor_id>
    <first_name>PENELOPE</first_name>
    <last_name>GUINESS</last_name>
    <last_update>2006-02-15T04:34:33Z</last_update>
  </record>
  <record>
    <actor_id>2</actor_id>
    <first_name>NICK</first_name>
    <last_name>WAHLBERG</last_name>
    <last_update>2006-02-15T04:34:33Z</last_update>
  </record>
</records>
```

### yaml

```shell {output=yaml}
$ sq '.actor | .[0:2]' --yaml
- actor_id: 1
  first_name: PENELOPE
  last_name: GUINESS
  last_update: 2006-02-15T04:34:33Z
- actor_id: 2
  first_name: NICK
  last_name: WAHLBERG
  last_update: 2006-02-15T04:34:33Z
```

### raw

Use `--raw` (`-r`) to get binary data, such as an image or a PDF, out of a database. It prints the
exact bytes of each value, with nothing added. For example, if the `product` table has an image in
its `photo` column, this saves one to a file:

```shell
$ sq '.product | where(.id == 1) | .photo' --raw --output photo.png
```

Select a single value, because `--raw` doesn't put anything between values, not even a line break.

### NULL values

Each format shows `NULL` in its own way:

| Format                           | `NULL` value                               |
| -------------------------------- | ------------------------------------------ |
| `text`, `vertical`               | `NULL`                                     |
| `json`, `jsonl`, `jsona`, `yaml` | `null`                                     |
| `csv`, `tsv`                     | An empty field, the same as for empty text |
| `xlsx`                           | An empty cell                              |
| `markdown`, `html`               | An empty cell, unless you set another text |
| `xml`                            | The element is left out                    |
| `raw`                            | Nothing                                    |

To set the text for `markdown` or `html`, use
[`--format.markdown.null`](/docs/config#formatmarkdownnull) or
[`--format.html.null`](/docs/config#formathtmlnull).

JSON can't represent `NaN` or infinity, so `json`, `jsonl` and `jsona` print `null` for those
numbers too.

## Write to a file

Use `--output` (`-o`) to write the results to a file:

```shell
$ sq .actor --csv --output actor.csv
```

If the file exists, `sq` replaces it, but only if the command succeeds. The file's name doesn't
affect the format, so add a flag such as `--csv` too.

## Insert

Use `--insert @SOURCE.TABLE` to write the results of a query to a database table. The table can be
in a different database from the data:

```shell
$ sq '.actor | .[0:2]' --insert @sakila/pg.actor_import
2 rows inserted into @sakila/pg.actor_import
```

The destination has to be a database. To create a CSV or Excel file, for example, use
[`--output`](#write-to-a-file).

If the table doesn't exist, `sq` creates it, except on
[Cassandra](/docs/drivers/cassandra#writes), where you have to create it first.

If the table exists, `sq` adds the rows to it, so running the same command twice can give you
duplicate rows. The columns are matched by name, and the table must have every column in the
results.

### Insert from `stdin`

You can pipe a CSV or JSON file into `sq` and insert it straight into a database table.
The piped data is the [`@stdin`](/docs/query#stdin) source, and its single table is `.data`.
In these examples, `@sakila/sl3` is a SQLite database.

```shell
# Insert a CSV file
$ cat actor.csv | sq .data --insert @sakila/sl3.actor_import
200 rows inserted into @sakila/sl3.actor_import

# Insert JSON
$ echo '[{"name":"alice","score":90}]' | sq .data --insert @sakila/sl3.score
1 row inserted into @sakila/sl3.score
```

If `sq` can't detect the format of the piped data, or detects the wrong format, specify the driver
with `--ingest.driver`. For example, `sq` doesn't detect piped CSV or TSV data that has only one
column, or only two columns with fewer than three rows:

```shell
$ printf 'name,score\nbob,85\n' |
  sq .data --ingest.driver csv --insert @sakila/sl3.score
1 row inserted into @sakila/sl3.score
```

### Options for the destination

Flags such as `--ingest.header` apply to the source that you're reading from. To set an option for
the destination, use [`sq config set --src`](/docs/config#set).

<span id="modifiers"></span>

## Output options

These flags change how the output looks. To change the default for any of them, set the
[config option](/docs/config#output) of the same name.

<span id="header"></span>

### Header row

`text`, `csv`, `tsv` and `xlsx` start with a header row. To leave it out, use `--no-header` (`-H`):

```shell
$ sq '.actor | .[0:2]' --no-header
1  PENELOPE  GUINESS   2006-02-15T04:34:33Z
2  NICK      WAHLBERG  2006-02-15T04:34:33Z
```

`--no-header` also leaves out the column names in `vertical`, and prints only the values.

If you've turned the header off in the [config](/docs/config#header), `--header` (`-h`) prints it.

<span id="compact"></span>

### Compact output

`--compact` (`-c`) removes line breaks and extra spaces. It's mostly used with JSON:

```shell {output=json}
$ sq '.actor | .[0:2] | .actor_id, .first_name' --json --compact
[{"actor_id":1,"first_name":"PENELOPE"},{"actor_id":2,"first_name":"NICK"}]
```

<span id="datetime"></span>

### Dates and times

By default, a timestamp looks like `2006-02-15T04:34:33Z`. To change that, use
[`--format.datetime`](/docs/config#formatdatetime) with a named format, such as `unix`, or a
[`strftime`](https://pubs.opengroup.org/onlinepubs/009695399/functions/strftime.html) pattern:

```shell
$ sq '.actor | .first_name, .last_update | .[0:1]' --format.datetime unix
first_name  last_update
PENELOPE    1139978073

$ sq '.actor | .first_name, .last_update | .[0:1]' --format.datetime '%Y/%m/%d %H:%M:%S'
first_name  last_update
PENELOPE    2006/02/15 04:34:33
```

For dates and times on their own, use [`--format.date`](/docs/config#formatdate) and
[`--format.time`](/docs/config#formattime).

If a timestamp has a time zone, the default format includes it, as in `2026-01-02T03:04:05+05:00`.
To convert timestamps to UTC, use `--format.datetime RFC3339Z`.

Excel has its own patterns, such as `yyyy-mm-dd hh:mm`, so `xlsx` has separate options:
[`--format.excel.datetime`](/docs/config#formatexceldatetime),
[`--format.excel.date`](/docs/config#formatexceldate) and
[`--format.excel.time`](/docs/config#formatexceltime).

<span id="decimal"></span>

### Decimals

In JSON and YAML, `sq` prints a decimal, such as a price, as a string. That keeps every digit,
because many programs round large numbers when they read them. To print numbers instead, use
[`--format.decimal=number`](/docs/config#formatdecimal):

```shell {output=json}
$ sq '.payment | .payment_id, .amount | .[0:1]' --json
[
  {
    "payment_id": 1,
    "amount": "2.99"
  }
]

$ sq '.payment | .payment_id, .amount | .[0:1]' --json --format.decimal=number
[
  {
    "payment_id": 1,
    "amount": 2.99
  }
]
```

In an `xlsx` file, a decimal is a number unless Excel would round it. If so, it's text.

<span id="monochrome"></span><span id="no_color-and-force_color"></span>

### Color

`sq` prints color in a terminal, but not to a file or a pipe. To choose the colors, see
[Themes](/docs/config/themes).

To turn color off, use `--monochrome` (`-M`), or set the [`NO_COLOR`](https://no-color.org) envar to
any value. To keep color when you pipe the output, set
[`FORCE_COLOR`](https://force-color.org):

```shell
$ FORCE_COLOR=1 sq .actor | less -R
```

If you use more than one of these, `--monochrome` comes first, then `NO_COLOR`, then `FORCE_COLOR`.
Setting `FORCE_COLOR` to `0` or `false` turns color off. So does `TERM=dumb`, unless `FORCE_COLOR`
is set.

<span id="verbose"></span>

### Verbose output

With many commands, `--verbose` (`-v`) prints more detail. It doesn't change the results of a query.

```shell
$ sq ls
@sales_db*  postgres  alice@db.acme.com/sales

$ sq ls -v
HANDLE     ACTIVE  DRIVER    LOCATION                                  OPTIONS
@sales_db  active  postgres  postgres://alice:xxxxx@db.acme.com/sales
```
