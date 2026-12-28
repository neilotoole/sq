---
title: Config
description: Change how sq works, for every command, for one source, or for one command.
lead: ""
draft: false
images: []
weight: 1310
toc: true
url: /docs/config
sidebar_skip: true
docs_navigation: true
card_list: false
---

You can use `sq` without setting any options, but there are many available. They control things such
as the output format, how long to wait for a database connection, where passwords are stored, and
how CSV files are read.

For example, this option prints dates and times like `2006-02-15 04:34:33`, instead of the default
`2006-02-15T04:34:33Z`:

```shell
$ sq config set format.datetime DateTime
```

That changes the format for every command. You can also set many of the options for just
[one source](#for-one-source) or [one command](#for-one-command). For the full list, see
[Options](#options).

To change the colors of `sq`'s output, see [Themes](/docs/config/themes).

<span id="location"></span>

## The config file

`sq` saves your options and [sources](/docs/source) in a file called `sq.yml`. Here's an example.
We've added comments to explain it:

```yaml
# $schema: https://sq.io/jsonschema/latest/config.schema.json

# The version of the file format, not of sq
config.version: v0.54.0

# Base config: applies to every command and source
options:
  conn.max-open: 50
  format.datetime: DateTime

collection:
  # The source that sq uses if you don't name one
  active.source: "@sales_db"
  # The group that "sq ls" lists. If empty, it lists every source.
  active.group: ""
  # The sources that you've added
  sources:
    - handle: "@sales_db"
      driver: postgres
      # The password is stored in the OS keyring
      location: postgres://alice:${keyring:sales_pw}@db.acme.com/sales
      # Config for this source only
      options:
        conn.max-open: 10
```

You don't usually need to edit this file yourself. The `sq config` commands change it for you, and
[`sq add`](/docs/cmd/add) adds your sources to it. If you do edit it, don't add comments of your own:
`sq` removes them the next time that it saves the file.

By default, `sq add` saves a password in the file as plain text. To keep it in your keyring instead,
as in the example, see [Secrets](/docs/secrets#keep-only-the-password-in-the-keyring).

The file is in the `.config/sq` directory of your home directory, on every OS. To see where that is,
use [`sq config location`](/docs/cmd/config-location):

```shell
$ sq config location
/Users/alice/.config/sq
```

To use another directory, set envar `SQ_CONFIG`, or use the `--config` flag for one command. Give the
path of the directory, not of the file: `sq` looks for `sq.yml` directly inside it. If the directory
or file doesn't exist, `sq` creates it when it first saves your config. If you use both the envar and
the flag, the flag wins:

```shell
$ export SQ_CONFIG=/tmp/sq
$ sq config location
/tmp/sq

$ sq --config /tmp/sq2 config location
/tmp/sq2
```

<span id="commands"></span><span id="set"></span>

## Set an option

Use [`sq config set`](/docs/cmd/config-set) with the option's name and its new value:

```shell
$ sq config set conn.max-open 50
```

This changes your _base config_, which applies to every command and every source. Press `TAB` to
complete the names of options, and the values of many of them.

To see what an option does and which values it accepts, add `--help`:

```shell
$ sq config set conn.max-open --help
Set config value.

Usage:
  sq config set conn.max-open 0

Maximum number of open connections to the database.

A value of zero indicates no limit.

See docs for more: https://sq.io/docs/config
```

### For one source

Some options, such as `conn.max-open`, can have a different value for a source. Use `--src`:

```shell
$ sq config set --src @sales_db conn.max-open 10
```

You can do this with the options under [Connections and network](#connections-and-network),
[Ingest](#ingest) and [Drivers](#drivers). The other options, such as `format`, are only for your
base config.

### For one command

Many options are also flags, which change one command and leave your config alone:

```shell
$ sq '.actor | .first_name, .last_update | .[0:2]' --format.datetime DateOnly
first_name  last_update
PENELOPE    2006-02-15
NICK        2006-02-15
```

To see which options have a flag, look at the tables under [Options](#options).

[`sq add`](/docs/cmd/add) is different. It saves flags such as `--ingest.header` as options of the
new source.

### Reset an option

Use `-D` to go back to the default value. With `--src`, the source goes back to using the value from
your base config:

```shell
# Reset the option in your base config
$ sq config set -D format.datetime

# Reset the option for a source
$ sq config set --src @sales_db -D conn.max-open
```

### Which value is used

If an option is set in more than one place, `sq` uses the first of these:

1. The flag, such as `--format.datetime`
2. The source's value
3. The value in your base config
4. The default value

The logging options can also come from [envars](#if-sq-cant-read-its-config), which come after flags
and before your config.

<span id="ls"></span>

## See your options

[`sq config ls`](/docs/cmd/config-ls) lists the options that you've set in your base config:

```shell
$ sq config ls
conn.max-open    50
format.datetime  DateTime
```

Add `-v` to list every option and its default value. If `VALUE` is empty, the option isn't set, and
`sq` uses the default:

```shell
$ sq config ls -v
KEY                               VALUE     DEFAULT
conn.max-open                     50        0
format.datetime                   DateTime  RFC3339
format                                      text
format.decimal                              string
...
```

For the help text of every option as well, use `sq config ls -yv`, which prints YAML.

To see the values that a source uses, add `--src`. With `-v`, the `SOURCE` column shows where each
value comes from:

```shell
$ sq config ls --src @sales_db -v
KEY                         VALUE  DEFAULT  SOURCE
conn.max-open               10     0        source
http.request.timeout        10s    10s      default
...
```

| `SOURCE`  | Where the value comes from                |
| --------- | ----------------------------------------- |
| `source`  | The option is set on the source           |
| `base`    | The option is set in your base config     |
| `default` | The option isn't set, so it's the default |

For values that are invalid or `null`, see
[`sq config ls`](/docs/cmd/config-ls#invalid-and-null-values).

<span id="get"></span>

### See one option

[`sq config get`](/docs/cmd/config-get) prints the value of one option:

```shell
$ sq config get conn.max-open
50

$ sq config get --src @sales_db conn.max-open
10
```

If the option isn't set, `sq config get` prints nothing. Add `-v` to see the default:

```shell
$ sq config get format -v
KEY     VALUE  DEFAULT
format         text
```

<span id="edit"></span>

## Edit config in an editor

To change several options at once, use [`sq config edit`](/docs/cmd/config-edit):

```shell
# Edit your base config
$ sq config edit

# Edit a source
$ sq config edit @sales_db
```

By default, `sq` opens `vi`, or Notepad on Windows. To use another editor, set envar `EDITOR`:

```shell
$ EDITOR=nano sq config edit
```

To use it every time, add this line to your shell's startup file, such as `~/.zshrc`:

```shell
export EDITOR=nano
```

Many other tools use `EDITOR` too. To choose an editor just for `sq`, set `SQ_EDITOR` instead. An
editor that opens in its own window needs a flag to make `sq` wait until you close the file. For VS
Code, that's `EDITOR="code --wait"`.

For a source, the editor shows something like this:

```yaml
handle: "@sales_db"
driver: postgres
location: postgres://alice:${keyring:sales_pw}@db.acme.com/sales
options:
  conn.max-open: 10
  #http.request.timeout: 10s
  #http.response.timeout: 0s
  #conn.max-idle: 2
  # ...
```

Options that aren't set are commented out, and show their default values. To set one, remove the `#`
and change the value. Add `-v` to also see the help text for each option.

You're editing a temporary copy. When you save it and quit the editor, `sq` checks the changes, and
then updates your config. To cancel, quit without saving.

If a value has the wrong type, or an option doesn't apply to the source, `sq` prints an error and
leaves your config as it was. Your edits are lost, so you need to make them again.

`sq` doesn't warn you about an option name that it doesn't recognize. It leaves that option out, and
saves the rest. Check your spelling, or set up your editor to do it, as below.

### Editor support

A YAML editor can suggest settings and flag typos such as `conn.max-opeen`. To make
that work, `sq` adds the `# $schema:` comment to the top of [`sq.yml`](#the-config-file), and to the
file that `sq config edit` opens. For details and offline setup, see
[`sq jsonschema config`](/docs/cmd/jsonschema-config).

## Upgrades

When the format of the file changes, `sq` migrates `sq.yml` on the first run after an upgrade.
Before doing so, it saves an exact backup in the same directory. The backup is named for the version
you're upgrading from, such as `sq.v0.53.0.bak.yml`.

The backup has user-only file permissions, but it includes any inline credentials in plaintext.
That's still true if you later move them out of the config, for example with
[`sq config keyring migrate`](/docs/cmd/config-keyring-migrate). `sq` never deletes the backup, so
delete it when you no longer need it.

## Logging

`sq` doesn't write a log unless you ask it to. If you're reporting a
[bug](https://github.com/neilotoole/sq/issues), add `--log` to the command that
fails, and include the log file in your report:

```shell
$ sq ping @sales_db --log --log.file sq.log
```

To log every command, turn logging on in your config:

```shell
$ sq config set log true
```

By default, the log file is in one of these places:

| OS      | Log file                   |
| ------- | -------------------------- |
| macOS   | `~/Library/Logs/sq/sq.log` |
| Linux   | `~/.cache/sq/sq.log`       |
| Windows | `%LocalAppData%\sq\sq.log` |

On Linux, if envar `$XDG_CACHE_HOME` is set, `sq` uses that directory instead of `~/.cache`. To see
the path on your computer, use `-v`. To change it, set [`log.file`](#logfile).

```shell
$ sq config get log.file -v
KEY       VALUE  DEFAULT
log.file         /Users/alice/Library/Logs/sq/sq.log
```

You can also change the [level](#loglevel) and the [format](#logformat). For a bug report, leave the
level at `DEBUG`, which is the default and logs the most.

### If `sq` can't read its config

If `sq.yml` is damaged, `sq` can't read your logging options from it. The `--log` and `--log.file`
flags still work. You can also use envars:

```shell
$ export SQ_LOG=true SQ_LOG_FILE=sq.log
$ sq ls
```

There's also `SQ_LOG_LEVEL` and `SQ_LOG_FORMAT`.

<span id="cli"></span>

## Options

Each table shows the default value, and whether there's a flag to set the option for
[one command](#for-one-command). "Yes" means that the flag has the same name as the option, such as
`--format.datetime` for `format.datetime`. Not every command has every flag.

<div class="config-options">

<span id="formatting"></span>

### Output

See [Output](/docs/output) for examples.

| Option                                                | What it does                                          | Default         | Flag |
| ----------------------------------------------------- | ----------------------------------------------------- | --------------- | ---- |
| [`format`](#format)                                   | Output format, such as `json` or `csv`                | `text`          | Yes  |
| [`format.decimal`](#formatdecimal)                    | Print decimals as strings or numbers in JSON and YAML | `string`        | Yes  |
| [`header`](#header)                                   | Print a header row                                    | `true`          | Yes  |
| [`compact`](#compact)                                 | Print compact JSON or XML                             | `false`         | Yes  |
| [`verbose`](#verbose)                                 | Print more detail                                     | `false`         | Yes  |
| [`monochrome`](#monochrome)                           | Print without color                                   | `false`         | Yes  |
| [`theme`](#theme)                                     | Color theme                                           | `default`       | Yes  |
| [`theme.mode`](#thememode)                            | Use a theme's dark or light colors                    | `auto`          | No   |
| [`format.html.embed-assets`](#formathtmlembed-assets) | Make HTML from `sq inspect` work offline              | `false`         | Yes  |
| [`format.html.null`](#formathtmlnull)                 | Text for `NULL` in HTML                               | Empty           | Yes  |
| [`format.markdown.null`](#formatmarkdownnull)         | Text for `NULL` in Markdown                           | Empty           | Yes  |
| [`result.column.rename`](#resultcolumnrename)         | Rename result columns, such as duplicates             | Adds `_1`, `_2` | No   |

#### `format`

{{< readfile file="../cmd/options/format.help.txt" code="true" lang="text" >}}

#### `format.decimal`

{{< readfile file="../cmd/options/format.decimal.help.txt" code="true" lang="text" >}}

#### `header`

{{< readfile file="../cmd/options/header.help.txt" code="true" lang="text" >}}

#### `compact`

{{< readfile file="../cmd/options/compact.help.txt" code="true" lang="text" >}}

#### `verbose`

{{< readfile file="../cmd/options/verbose.help.txt" code="true" lang="text" >}}

#### `monochrome`

{{< readfile file="../cmd/options/monochrome.help.txt" code="true" lang="text" >}}

See [Color](/docs/output#color) for how this works with `NO_COLOR` and `FORCE_COLOR`.

#### `theme`

{{< readfile file="../cmd/options/theme.help.txt" code="true" lang="text" >}}

See [Themes](/docs/config/themes).

#### `theme.mode`

{{< readfile file="../cmd/options/theme.mode.help.txt" code="true" lang="text" >}}

See [Dark and light mode](/docs/config/themes#dark-and-light-mode).

#### `format.html.embed-assets`

{{< readfile file="../cmd/options/format.html.embed-assets.help.txt" code="true" lang="text" >}}

#### `format.html.null`

{{< readfile file="../cmd/options/format.html.null.help.txt" code="true" lang="text" >}}

#### `format.markdown.null`

{{< readfile file="../cmd/options/format.markdown.null.help.txt" code="true" lang="text" >}}

#### `result.column.rename`

{{< readfile file="../cmd/options/result.column.rename.help.txt" code="true" lang="text" >}}

The template can also use the [sprig](https://masterminds.github.io/sprig/) functions. For example,
to number duplicate columns as `actor_id:1` instead of `actor_id_1`:

```shell
$ sq config set result.column.rename '{{.Name}}{{with .Recurrence}}:{{.}}{{end}}'
```

To name the columns `A`, `B`, `C` and so on, as Excel does, use `'{{.Alpha}}'`. To print every name
in uppercase, use `'{{.Name | upper}}{{with .Recurrence}}_{{.}}{{end}}'`.

To rename the columns of a file such as a CSV as `sq` reads it, use
[`ingest.column.rename`](#ingestcolumnrename) instead.

### Dates and times

See [Dates and times](/docs/output#dates-and-times) for examples.

| Option                                            | What it does                                        | Default            | Flag |
| ------------------------------------------------- | --------------------------------------------------- | ------------------ | ---- |
| [`format.datetime`](#formatdatetime)              | Format of a date with a time                        | `RFC3339`          | Yes  |
| [`format.datetime.number`](#formatdatetimenumber) | In JSON and YAML, print it as a number if it is one | `true`             | Yes  |
| [`format.date`](#formatdate)                      | Format of a date                                    | `DateOnly`         | Yes  |
| [`format.date.number`](#formatdatenumber)         | In JSON and YAML, print it as a number if it is one | `true`             | Yes  |
| [`format.time`](#formattime)                      | Format of a time                                    | `TimeOnly`         | Yes  |
| [`format.time.number`](#formattimenumber)         | In JSON and YAML, print it as a number if it is one | `true`             | Yes  |
| [`format.excel.datetime`](#formatexceldatetime)   | Excel format of a date with a time                  | `yyyy-mm-dd hh:mm` | Yes  |
| [`format.excel.date`](#formatexceldate)           | Excel format of a date                              | `yyyy-mm-dd`       | Yes  |
| [`format.excel.time`](#formatexceltime)           | Excel format of a time                              | `hh:mm:ss`         | Yes  |

#### `format.datetime`

{{< readfile file="../cmd/options/format.datetime.help.txt" code="true" lang="text" >}}

#### `format.datetime.number`

{{< readfile file="../cmd/options/format.datetime.number.help.txt" code="true" lang="text" >}}

#### `format.date`

{{< readfile file="../cmd/options/format.date.help.txt" code="true" lang="text" >}}

#### `format.date.number`

{{< readfile file="../cmd/options/format.date.number.help.txt" code="true" lang="text" >}}

#### `format.time`

{{< readfile file="../cmd/options/format.time.help.txt" code="true" lang="text" >}}

#### `format.time.number`

{{< readfile file="../cmd/options/format.time.number.help.txt" code="true" lang="text" >}}

#### `format.excel.datetime`

{{< readfile file="../cmd/options/format.excel.datetime.help.txt" code="true" lang="text" >}}

Microsoft's [date and time format reference](https://support.microsoft.com/en-us/office/format-numbers-as-dates-or-times-418bd3fe-0577-47c8-8caa-b4d30c528309)
lists the codes for this option and the next two.

#### `format.excel.date`

{{< readfile file="../cmd/options/format.excel.date.help.txt" code="true" lang="text" >}}

#### `format.excel.time`

{{< readfile file="../cmd/options/format.excel.time.help.txt" code="true" lang="text" >}}

### Errors and logging

See [Errors](/docs/errors) and [Logging](#logging) for examples.

| Option                                                 | What it does                             | Default                       | Flag |
| ------------------------------------------------------ | ---------------------------------------- | ----------------------------- | ---- |
| [`error.format`](#errorformat)                         | Print errors as `text` or `json`         | `text`                        | Yes  |
| [`error.format.text.verbose`](#errorformattextverbose) | Print the full report for a syntax error | `true`                        | No   |
| [`error.stack`](#errorstack)                           | Print a stack trace with a text error    | `false`                       | Yes  |
| [`log`](#log)                                          | Write a log                              | `false`                       | Yes  |
| [`log.file`](#logfile)                                 | Path of the log file                     | [Depends on the OS](#logging) | Yes  |
| [`log.level`](#loglevel)                               | How much to log                          | `DEBUG`                       | Yes  |
| [`log.format`](#logformat)                             | Write the log as `text` or `json`        | `text`                        | Yes  |

#### `error.format`

{{< readfile file="../cmd/options/error.format.help.txt" code="true" lang="text" >}}

#### `error.format.text.verbose`

{{< readfile file="../cmd/options/error.format.text.verbose.help.txt" code="true" lang="text" >}}

#### `error.stack`

{{< readfile file="../cmd/options/error.stack.help.txt" code="true" lang="text" >}}

#### `log`

{{< readfile file="../cmd/options/log.help.txt" code="true" lang="text" >}}

#### `log.file`

{{< readfile file="../cmd/options/log.file.help.txt" code="true" lang="text" >}}

#### `log.level`

{{< readfile file="../cmd/options/log.level.help.txt" code="true" lang="text" >}}

#### `log.format`

{{< readfile file="../cmd/options/log.format.help.txt" code="true" lang="text" >}}

### Secrets

See [Secrets](/docs/secrets) for how `sq` stores and hides passwords.

| Option                             | What it does                                         | Default  | Flag       |
| ---------------------------------- | ---------------------------------------------------- | -------- | ---------- |
| [`secrets.store`](#secretsstore)   | Where `sq add` stores a location that has a password | `inline` | `--store`  |
| [`secrets.reveal`](#secretsreveal) | Show passwords in output                             | `false`  | `--reveal` |

#### `secrets.store`

{{< readfile file="../cmd/options/secrets.store.help.txt" code="true" lang="text" >}}

#### `secrets.reveal`

{{< readfile file="../cmd/options/secrets.reveal.help.txt" code="true" lang="text" >}}

```shell
# By default, the password is hidden
$ sq src -v
@hr_db  postgres  postgres://alice:xxxxx@db.acme.com/hr

$ sq src -v --reveal
@hr_db  postgres  postgres://alice:abc123@db.acme.com/hr
```

Before v0.54.0, this option was called `redact`, with the opposite meaning. `sq` updates your config
for you, but you need to update any script that uses the old name.

### Diff

These options are for [`sq diff`](/docs/diff).

| Option                                     | What it does                              | Default | Flag        |
| ------------------------------------------ | ----------------------------------------- | ------- | ----------- |
| [`diff.data.format`](#diffdataformat)      | Output format for rows that differ        | `text`  | `--format`  |
| [`diff.lines`](#difflines)                 | Lines to show around each difference      | `3`     | `--unified` |
| [`diff.stop`](#diffstop)                   | Most differences to show for each table   | `3`     | `--stop`    |
| [`diff.max-hunk-size`](#diffmax-hunk-size) | Largest hunk, in lines, to keep in memory | `5000`  | No          |

#### `diff.data.format`

{{< readfile file="../cmd/options/diff.data.format.help.txt" code="true" lang="text" >}}

#### `diff.lines`

{{< readfile file="../cmd/options/diff.lines.help.txt" code="true" lang="text" >}}

#### `diff.stop`

{{< readfile file="../cmd/options/diff.stop.help.txt" code="true" lang="text" >}}

This applies to rows (`--data`), and not to differences in metadata.

#### `diff.max-hunk-size`

{{< readfile file="../cmd/options/diff.max-hunk-size.help.txt" code="true" lang="text" >}}

<span id="tuning"></span>

### Connections and network

You can set each of these for [one source](#for-one-source).

| Option                                                     | What it does                                               | Default         | Flag |
| ---------------------------------------------------------- | ---------------------------------------------------------- | --------------- | ---- |
| [`conn.max-open`](#connmax-open)                           | Most connections to open to a database                     | `0` (no limit)  | No   |
| [`conn.max-idle`](#connmax-idle)                           | Most idle connections to keep                              | `2`             | No   |
| [`conn.max-idle-time`](#connmax-idle-time)                 | How long to keep an idle connection                        | `2s`            | No   |
| [`conn.max-lifetime`](#connmax-lifetime)                   | How long to keep any connection                            | `10m0s`         | No   |
| [`conn.open-timeout`](#connopen-timeout)                   | How long to wait for a connection to open                  | `10s`           | No   |
| [`retry.max-interval`](#retrymax-interval)                 | How long to keep retrying, such as when a database is busy | `3s`            | No   |
| [`http.request.timeout`](#httprequesttimeout)              | How long to wait for a server to respond                   | `10s`           | No   |
| [`http.response.timeout`](#httpresponsetimeout)            | How long to wait for a whole download                      | `0s` (no limit) | No   |
| [`https.insecure-skip-verify`](#httpsinsecure-skip-verify) | Accept a certificate that `sq` can't verify                | `false`         | No   |
| [`download.cache`](#downloadcache)                         | Keep a copy of each downloaded file                        | `true`          | No   |
| [`download.refresh.ok-on-err`](#downloadrefreshok-on-err)  | Use the old copy if a download fails                       | `true`          | No   |

#### `conn.max-open`

{{< readfile file="../cmd/options/conn.max-open.help.txt" code="true" lang="text" >}}

#### `conn.max-idle`

{{< readfile file="../cmd/options/conn.max-idle.help.txt" code="true" lang="text" >}}

#### `conn.max-idle-time`

{{< readfile file="../cmd/options/conn.max-idle-time.help.txt" code="true" lang="text" >}}

#### `conn.max-lifetime`

{{< readfile file="../cmd/options/conn.max-lifetime.help.txt" code="true" lang="text" >}}

#### `conn.open-timeout`

{{< readfile file="../cmd/options/conn.open-timeout.help.txt" code="true" lang="text" >}}

#### `retry.max-interval`

{{< readfile file="../cmd/options/retry.max-interval.help.txt" code="true" lang="text" >}}

#### `http.request.timeout`

{{< readfile file="../cmd/options/http.request.timeout.help.txt" code="true" lang="text" >}}

#### `http.response.timeout`

{{< readfile file="../cmd/options/http.response.timeout.help.txt" code="true" lang="text" >}}

#### `https.insecure-skip-verify`

{{< readfile file="../cmd/options/https.insecure-skip-verify.help.txt" code="true" lang="text" >}}

#### `download.cache`

{{< readfile file="../cmd/options/download.cache.help.txt" code="true" lang="text" >}}

#### `download.refresh.ok-on-err`

{{< readfile file="../cmd/options/download.refresh.ok-on-err.help.txt" code="true" lang="text" >}}

### Ingest

These options are for sources such as [CSV](/docs/drivers/csv), [JSON](/docs/drivers/json) and
[Excel](/docs/drivers/xlsx) files. You can set each of them for [one source](#for-one-source).

| Option                                        | What it does                         | Default                                         | Flag         |
| --------------------------------------------- | ------------------------------------ | ----------------------------------------------- | ------------ |
| [`ingest.header`](#ingestheader)              | Whether the data has a header row    | `false`, but `sq` tries to detect it if not set | Yes          |
| [`ingest.cache`](#ingestcache)                | Keep the ingested data for next time | `true`                                          | `--no-cache` |
| [`ingest.column.rename`](#ingestcolumnrename) | Rename columns, such as duplicates   | Adds `_1`, `_2`                                 | No           |
| [`ingest.sample-size`](#ingestsample-size)    | Rows to read when detecting types    | `256`                                           | No           |

#### `ingest.header`

{{< readfile file="../cmd/options/ingest.header.help.txt" code="true" lang="text" >}}

#### `ingest.cache`

{{< readfile file="../cmd/options/ingest.cache.help.txt" code="true" lang="text" >}}

You can also use [`sq cache enable`](/docs/cmd/cache-enable) and
[`sq cache disable`](/docs/cmd/cache-disable).

#### `ingest.column.rename`

{{< readfile file="../cmd/options/ingest.column.rename.help.txt" code="true" lang="text" >}}

To rename the columns of query results, use [`result.column.rename`](#resultcolumnrename) instead.

#### `ingest.sample-size`

{{< readfile file="../cmd/options/ingest.sample-size.help.txt" code="true" lang="text" >}}

### Drivers

Each of these is for one driver. You can set them for [one source](#for-one-source) of that type.

| Option                                                                | What it does                                                              | Default                        | Flag |
| --------------------------------------------------------------------- | ------------------------------------------------------------------------- | ------------------------------ | ---- |
| [`driver.csv.delim`](#drivercsvdelim)                                 | Delimiter in CSV and TSV files                                            | `comma` for CSV, `tab` for TSV | Yes  |
| [`driver.csv.empty-as-null`](#drivercsvempty-as-null)                 | Read an empty CSV or TSV field as `NULL`                                  | `true`                         | Yes  |
| [`driver.csv.text-columns`](#drivercsvtext-columns)                   | CSV or TSV columns to read as text                                        | None                           | Yes  |
| [`driver.bigquery.max-bytes-billed`](#driverbigquerymax-bytes-billed) | Most bytes that a BigQuery query can bill                                 | `10737418240` (10 GiB)         | Yes  |
| [`driver.cassandra.allow-full-scan`](#drivercassandraallow-full-scan) | Allow a query that reads a whole Cassandra table to return only some rows | `false`                        | Yes  |
| [`driver.databricks.ansi-mode`](#driverdatabricksansi-mode)           | Make a bad cast or an overflow an error in Databricks                     | `true`                         | Yes  |
| [`driver.mysql.tinyint1-as`](#drivermysqltinyint1-as)                 | Read a signed `TINYINT(1)` in MySQL as `bool` or `int`                    | `bool`                         | No   |

#### `driver.csv.delim`

{{< readfile file="../cmd/options/driver.csv.delim.help.txt" code="true" lang="text" >}}

#### `driver.csv.empty-as-null`

{{< readfile file="../cmd/options/driver.csv.empty-as-null.help.txt" code="true" lang="text" >}}

#### `driver.csv.text-columns`

{{< readfile file="../cmd/options/driver.csv.text-columns.help.txt" code="true" lang="text" >}}

#### `driver.bigquery.max-bytes-billed`

{{< readfile file="../cmd/options/driver.bigquery.max-bytes-billed.help.txt" code="true" lang="text" >}}

See [Cost](/docs/drivers/bigquery#cost).

#### `driver.cassandra.allow-full-scan`

{{< readfile file="../cmd/options/driver.cassandra.allow-full-scan.help.txt" code="true" lang="text" >}}

See [Full table scans](/docs/drivers/cassandra#full-table-scans).

#### `driver.databricks.ansi-mode`

{{< readfile file="../cmd/options/driver.databricks.ansi-mode.help.txt" code="true" lang="text" >}}

#### `driver.mysql.tinyint1-as`

{{< readfile file="../cmd/options/driver.mysql.tinyint1-as.help.txt" code="true" lang="text" >}}

### Performance

You don't usually need to change these.

| Option                                                           | What it does                                       | Default | Flag |
| ---------------------------------------------------------------- | -------------------------------------------------- | ------- | ---- |
| [`tuning.errgroup-limit`](#tuningerrgroup-limit)                 | Most tasks to run at once in each group of tasks   | `16`    | No   |
| [`tuning.record-buffer`](#tuningrecord-buffer)                   | Rows to hold in memory between reading and writing | `1024`  | No   |
| [`tuning.output-flush-threshold`](#tuningoutput-flush-threshold) | Bytes to hold before printing                      | `1000B` | No   |
| [`tuning.buffer-spill-limit`](#tuningbuffer-spill-limit)         | Memory to use before writing to a temporary file   | `1MB`   | No   |
| [`tuning.scan-buffer-limit`](#tuningscan-buffer-limit)           | Longest line to read, such as from a JSONL file    | `32MB`  | No   |

#### `tuning.errgroup-limit`

{{< readfile file="../cmd/options/tuning.errgroup-limit.help.txt" code="true" lang="text" >}}

#### `tuning.record-buffer`

{{< readfile file="../cmd/options/tuning.record-buffer.help.txt" code="true" lang="text" >}}

#### `tuning.output-flush-threshold`

{{< readfile file="../cmd/options/tuning.output-flush-threshold.help.txt" code="true" lang="text" >}}

#### `tuning.buffer-spill-limit`

{{< readfile file="../cmd/options/tuning.buffer-spill-limit.help.txt" code="true" lang="text" >}}

#### `tuning.scan-buffer-limit`

{{< readfile file="../cmd/options/tuning.scan-buffer-limit.help.txt" code="true" lang="text" >}}

### Other

| Option                                                           | What it does                                                    | Default | Flag            |
| ---------------------------------------------------------------- | --------------------------------------------------------------- | ------- | --------------- |
| [`ping.timeout`](#pingtimeout)                                   | How long `sq ping` waits                                        | `10s`   | Yes             |
| [`progress`](#progress)                                          | Show progress bars                                              | `true`  | `--no-progress` |
| [`progress.delay`](#progressdelay)                               | How long to wait before showing one                             | `2s`    | No              |
| [`progress.max-bars`](#progressmax-bars)                         | Most progress bars to show at once                              | `5`     | No              |
| [`shell-completion.timeout`](#shell-completiontimeout)           | How long shell completion can take                              | `500ms` | No              |
| [`shell-completion.group-filter`](#shell-completiongroup-filter) | Suggest only the active group's sources at first                | `true`  | No              |
| [`shell-completion.log`](#shell-completionlog)                   | Log what shell completion does                                  | `false` | No              |
| [`update.check`](#updatecheck)                                   | Check for a new version of `sq`                                 | `true`  | No              |
| [`config.lock.timeout`](#configlocktimeout)                      | How long to wait for another `sq` to finish changing the config | `5s`    | No              |
| [`cache.lock.timeout`](#cachelocktimeout)                        | How long to wait for another `sq` to finish with the cache      | `5s`    | No              |

#### `ping.timeout`

{{< readfile file="../cmd/options/ping.timeout.help.txt" code="true" lang="text" >}}

#### `progress`

{{< readfile file="../cmd/options/progress.help.txt" code="true" lang="text" >}}

#### `progress.delay`

{{< readfile file="../cmd/options/progress.delay.help.txt" code="true" lang="text" >}}

#### `progress.max-bars`

{{< readfile file="../cmd/options/progress.max-bars.help.txt" code="true" lang="text" >}}

#### `shell-completion.timeout`

{{< readfile file="../cmd/options/shell-completion.timeout.help.txt" code="true" lang="text" >}}

#### `shell-completion.group-filter`

{{< readfile file="../cmd/options/shell-completion.group-filter.help.txt" code="true" lang="text" >}}

#### `shell-completion.log`

{{< readfile file="../cmd/options/shell-completion.log.help.txt" code="true" lang="text" >}}

#### `update.check`

{{< readfile file="../cmd/options/update.check.help.txt" code="true" lang="text" >}}

See [`sq version`](/docs/cmd/version#update-check) for when `sq` checks.

#### `config.lock.timeout`

{{< readfile file="../cmd/options/config.lock.timeout.help.txt" code="true" lang="text" >}}

#### `cache.lock.timeout`

{{< readfile file="../cmd/options/cache.lock.timeout.help.txt" code="true" lang="text" >}}

</div>
