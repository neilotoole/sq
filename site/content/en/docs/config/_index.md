---
title: Config
description: Config
lead: ""
draft: false
images:
  - sq_config_ls.png
weight: 1310
toc: true
url: /docs/config
sidebar_skip: true
docs_navigation: true
card_list: false
---

`sq` aims to work out of the box with sane defaults, but allows you to configure most
everything. `sq`'s total configuration state consists of a collection of
data [sources](/docs/source) and [groups](/docs/source/#groups), and a plethora
of configuration options. That's what this section is about. There are two levels
of options:

- Base config, consisting of many options. Each option is a key-value pair,
  e.g. `format=json`, or `conn.max-open=50`
- Source-specific config. Each source can have its own value for, say, `conn.max-open`.
  If an option is not explicitly set on a source, the source inherits that
  option value from base config.

To change the colors of `sq`'s output, see [Themes](/docs/config/themes).

## Commands

`sq` provides commands to [locate](#location), [list](#ls), [`get`](#get),
[`set`](#set), and [`edit`](#edit) config. The config commands provide extensive
shell-completion, so feel free to hit `TAB` while
entering a command, and `sq` will guide you.

### `location`

`sq` stores its main config in a `sq.yml` file in its config dir. You don't usually
need to edit the config directly: `sq` provides several mechanisms for managing config.

The location of `sq's` config dir is OS-dependent. On macOS, it's here:

```shell
$ sq config location
/Users/neilotoole/.config/sq
```

You can specify an alternate location by setting envar `SQ_CONFIG`:

```shell
$ export SQ_CONFIG=/tmp/sq
$ sq config location
/tmp/sq
```

You can also specify the config dir via the `--config` flag:

```shell
$ sq --config=/tmp/sq2 config location
/tmp/sq2
```

### `ls`

Use `sq config ls` to list the options that have been set.

```shell
# List config options
$ sq config ls
```

![sq config ls](sq_config_ls.png)

Well, there's more. A lot more. Use `sq config ls -v` to also see unset options,
along with their default values.

![sq config ls -v](sq_config_ls_v.png)

Note in the image above that some options don't have a value. That is to say,
the option is _unset_. When _unset_, an option takes on its default value.

{{< alert icon="👉" >}}
If you want a wall of text, try `sq config ls -yv` (the `-y` flag is for
`--yaml` output). That's the maximum amount of detail available.
{{< /alert >}}

With `--src`, `sq config ls` lists options set on the source and those it inherits from
the base config. A source setting takes precedence, even if it equals the default.
Use `-v` to include defaults and see where each value comes from.

```shell
$ sq config set conn.max-open 5
$ sq config ls --src @actor_csv -v
KEY                         VALUE  DEFAULT  SOURCE
conn.max-open               5      0        base
...
```

The `SOURCE` column shows where each value comes from:

| Value     | Meaning                                         |
| --------- | ----------------------------------------------- |
| `source`  | The source sets the option                      |
| `base`    | The source inherits the option from base config |
| `default` | Neither sets the option                         |

Verbose JSON and YAML have this in the `source` field. With `--src`, `is_set` is true only if the
source itself sets the option, so an inherited value has `source: base` and `is_set: false`.

If you enter `conn.max-open: nonsense` in `sq.yml`, queries use the default of `0`.
Both `sq config ls --src` and `sq config get --src` show `nonsense` so you can find
and correct the invalid setting.

A `null` on the source masks the base setting. For example, if the base sets `conn.max-open` to `5`
and the source sets it to `null`, queries use the default of `0`. Verbose output shows `NULL` in the
`VALUE` column and `source` in the `SOURCE` column. JSON and YAML preserve the `null`.

JSON represents non-finite YAML numbers as the strings `"+Inf"`, `"-Inf"` and `"NaN"`.

### `get`

`sq config get` shows a single option. It follows the same precedence as `sq config ls`.

```shell
# Get base value of "format" option
$ sq config get format
text

# Override the inherited value for this source
$ sq config set --src @actor_csv conn.max-open 10
$ sq config get --src @actor_csv conn.max-open -v
KEY            VALUE  DEFAULT  SOURCE
conn.max-open  10     0        source

# Remove the override to inherit the base value again
$ sq config set --src @actor_csv -D conn.max-open
$ sq config get --src @actor_csv conn.max-open
5
```

### `set`

Use `sq config set` or `sq config set --src` to set an option value.

```shell
# Set base option value
$ sq config set format json

# Set source-specific option value
$ sq config set --src @sakila/pg conn.max-open 20
```

To get help for a specific option, execute `sq config set OPTION --help`.

![sq config set --help](sq_config_set_help.png)

### `edit`

In the spirit of
[`kubectl edit`](https://kubernetes.io/docs/reference/generated/kubectl/kubectl-commands#edit),
you can edit base config or source-specific config via the
default editor, as defined in envar `$EDITOR` or `$SQ_EDITOR`.

```shell
# Edit base config
$ sq config edit

# Edit config for source
$ sq config edit @sakila/pg

# Use a different editor
$ SQ_EDITOR=nano sq config edit
```

![sq config edit src](sq_config_edit_src.png)

If you add the `-v` flag (`sq config edit -v`), the editor will show
additional help for the options.

![sq config edit v](sq_config_edit_v.png)

When you edit a source, `sq` rejects an option that doesn't apply to it, such as a base-only option
or another driver's, and leaves the config unchanged.

The source may already have such an option, for example from an earlier `sq` version. The editor
shows it under a comment, and `sq` keeps it unless you delete its line.

### Editor support

A YAML editor can suggest settings and flag typos such as `conn.max-opeen`. `sq` adds a
`# $schema:` comment when it saves `sq.yml` or opens `sq config edit`. For details and
offline setup, see [`sq jsonschema config`](/docs/cmd/jsonschema-config).

## Upgrades

When the configuration file format changes, `sq` migrates `sq.yml` on the first run after an
upgrade. Before doing so, it saves an exact backup in the same directory. The backup is named
for the version you're upgrading from, such as `sq.v0.53.0.bak.yml`.

The backup has user-only file permissions, but it includes any inline credentials in plaintext.
That's still true if you later move them out of the config, for example with
[`sq config keyring migrate`](/docs/cmd/config-keyring-migrate). `sq` never deletes the backup, so
delete it when you no longer need it.

## Logging

By default, logging is turned off. If you need to submit a `sq`
[bug report](https://github.com/neilotoole/sq/issues), you'll likely
want to include the `sq` log file.

```shell
# Enable logging
$ sq config set log true

# Default log level is DEBUG... you can change it if you want.
# But leave it on DEBUG if you're sending bug reports.
$ sq config set log.level WARN

# The default log format is "text", a human-friendly format. You can
# also change it to "json" if you prefer.
$ sq config set log.format json

# You can also change the log file location.
$ sq config set log.file /tmp/sq.log

# Note that the default log file location is OS-dependent.
$ sq config get log.file -v
KEY       VALUE  DEFAULT
log.file         /Users/neilotoole/Library/Logs/sq/sq.log

# To output just the log file path:
$ sq config get log.file -jv | jq -r .value
/Users/neilotoole/Library/Logs/sq/sq.log
```

{{< alert icon="🤬️" >}}
If there's a problem with `sq`'s bootstrap mechanism (e.g. corrupt config file),
and logs aren't being generated, you can use envars to force logging,
overriding the config file. For example:

```shell
$ export SQ_LOG=true; export SQ_LOG_LEVEL=DEBUG; export SQ_LOG_FORMAT=text; export SQ_LOG_FILE=./sq.log
```

{{< /alert >}}

## Options

Below, all available options are listed. Use `sq config set OPTION` to
modify the option value.

Some options apply only to base config. For example, `format` applies to the `sq` CLI itself, and
not to a particular source such as `@sakila/pg`.

Other options can also be set on a source, which overrides the base config. For example,
`conn.max-open` controls the maximum number of connections that `sq` opens to a database. You can
set it in base config, and set a different value for `@sakila/pg`.

## CLI

### `log`

{{< readfile file="../cmd/options/log.help.txt" code="true" lang="text" >}}

### `log.file`

{{< readfile file="../cmd/options/log.file.help.txt" code="true" lang="text" >}}

### `log.format`

{{< readfile file="../cmd/options/log.format.help.txt" code="true" lang="text" >}}

### `log.level`

{{< readfile file="../cmd/options/log.level.help.txt" code="true" lang="text" >}}

### `error.format`

{{< readfile file="../cmd/options/error.format.help.txt" code="true" lang="text" >}}

### `error.stack`

{{< readfile file="../cmd/options/error.stack.help.txt" code="true" lang="text" >}}

### `error.format.text.verbose`

{{< readfile file="../cmd/options/error.format.text.verbose.help.txt" code="true" lang="text" >}}

### `ping.timeout`

{{< readfile file="../cmd/options/ping.timeout.help.txt" code="true" lang="text" >}}

### `http.request.timeout`

{{< readfile file="../cmd/options/http.request.timeout.help.txt" code="true" lang="text" >}}

### `http.response.timeout`

{{< readfile file="../cmd/options/http.response.timeout.help.txt" code="true" lang="text" >}}

### `https.insecure-skip-verify`

{{< readfile file="../cmd/options/https.insecure-skip-verify.help.txt" code="true" lang="text" >}}

### `download.cache`

{{< readfile file="../cmd/options/download.cache.help.txt" code="true" lang="text" >}}

### `download.refresh.ok-on-err`

{{< readfile file="../cmd/options/download.refresh.ok-on-err.help.txt" code="true" lang="text" >}}

### `progress`

{{< readfile file="../cmd/options/progress.help.txt" code="true" lang="text" >}}

### `progress.delay`

{{< readfile file="../cmd/options/progress.delay.help.txt" code="true" lang="text" >}}

### `progress.max-bars`

{{< readfile file="../cmd/options/progress.max-bars.help.txt" code="true" lang="text" >}}

### `shell-completion.timeout`

{{< readfile file="../cmd/options/shell-completion.timeout.help.txt" code="true" lang="text" >}}

### `shell-completion.group-filter`

{{< readfile file="../cmd/options/shell-completion.group-filter.help.txt" code="true" lang="text" >}}

### `shell-completion.log`

{{< readfile file="../cmd/options/shell-completion.log.help.txt" code="true" lang="text" >}}

### `update.check`

{{< readfile file="../cmd/options/update.check.help.txt" code="true" lang="text" >}}

See [`sq version`](/docs/cmd/version#update-check) for when `sq` checks for a new release.

### `config.lock.timeout`

{{< readfile file="../cmd/options/config.lock.timeout.help.txt" code="true" lang="text" >}}

<a id="formatting"></a>

## Output

### `compact`

{{< readfile file="../cmd/options/compact.help.txt" code="true" lang="text" >}}

### `format`

{{< readfile file="../cmd/options/format.help.txt" code="true" lang="text" >}}

### `format.datetime`

{{< readfile file="../cmd/options/format.datetime.help.txt" code="true" lang="text" >}}

### `format.datetime.number`

{{< readfile file="../cmd/options/format.datetime.number.help.txt" code="true" lang="text" >}}

### `format.date`

{{< readfile file="../cmd/options/format.date.help.txt" code="true" lang="text" >}}

### `format.date.number`

{{< readfile file="../cmd/options/format.date.number.help.txt" code="true" lang="text" >}}

### `format.time`

{{< readfile file="../cmd/options/format.time.help.txt" code="true" lang="text" >}}

### `format.time.number`

{{< readfile file="../cmd/options/format.time.number.help.txt" code="true" lang="text" >}}

### `format.decimal`

{{< readfile file="../cmd/options/format.decimal.help.txt" code="true" lang="text" >}}

### `format.excel.datetime`

{{< readfile file="../cmd/options/format.excel.datetime.help.txt" code="true" lang="text" >}}

See also: [Excel date/time format reference](https://support.microsoft.com/en-gb/office/format-numbers-as-dates-or-times-418bd3fe-0577-47c8-8caa-b4d30c528309#bm2)

### `format.excel.date`

{{< readfile file="../cmd/options/format.excel.date.help.txt" code="true" lang="text" >}}

See also: [Excel date/time format reference](https://support.microsoft.com/en-gb/office/format-numbers-as-dates-or-times-418bd3fe-0577-47c8-8caa-b4d30c528309#bm2)

### `format.excel.time`

{{< readfile file="../cmd/options/format.excel.time.help.txt" code="true" lang="text" >}}

See also: [Excel date/time format reference](https://support.microsoft.com/en-gb/office/format-numbers-as-dates-or-times-418bd3fe-0577-47c8-8caa-b4d30c528309#bm2)

### `format.html.embed-assets`

{{< readfile file="../cmd/options/format.html.embed-assets.help.txt" code="true" lang="text" >}}

This option applies to [`sq inspect`](/docs/inspect)'s HTML output. As with
other options, it can be set per invocation via the matching
`--format.html.embed-assets` flag.

### `format.html.null`

{{< readfile file="../cmd/options/format.html.null.help.txt" code="true" lang="text" >}}

This option applies to record output (`sq --html`). It can be set per invocation via the
matching `--format.html.null` flag.

### `format.markdown.null`

{{< readfile file="../cmd/options/format.markdown.null.help.txt" code="true" lang="text" >}}

This option applies to record output (`sq --markdown`). It can be set per invocation via the
matching `--format.markdown.null` flag.

### `header`

{{< readfile file="../cmd/options/header.help.txt" code="true" lang="text" >}}

### `monochrome`

{{< readfile file="../cmd/options/monochrome.help.txt" code="true" lang="text" >}}

See [Output modifiers: monochrome and environment variables](/docs/output#no_color-and-force_color)
for how `--monochrome` interacts with `NO_COLOR`, `FORCE_COLOR`, and terminal
detection.

### `theme`

{{< readfile file="../cmd/options/theme.help.txt" code="true" lang="text" >}}

See [Themes](/docs/config/themes).

### `theme.mode`

{{< readfile file="../cmd/options/theme.mode.help.txt" code="true" lang="text" >}}

See [Themes: dark and light mode](/docs/config/themes#dark-and-light-mode).

### `verbose`

{{< readfile file="../cmd/options/verbose.help.txt" code="true" lang="text" >}}

### `secrets.reveal`

Controls whether sensitive fields (passwords in source locations, stored
keyring values) are printed verbatim or redacted in output. Default is
`false`: secrets are redacted.

```shell
# Default behavior: password is redacted.
$ sq src -v
@sakila/pg12  postgres  postgres://sakila:xxxxx@192.168.50.132/sakila

# Set secrets.reveal to true.
$ sq config set secrets.reveal true

# Now the password is visible.
$ sq src -v
@sakila/pg12  postgres  postgres://sakila:p_ssW0rd@192.168.50.132/sakila
```

`secrets.reveal` is the persistent form of the global
[`--reveal`](/docs/secrets#redaction) flag. The earlier `--no-redact`
flag still works but is deprecated; use `--reveal` in new scripts.

See [Secrets](/docs/secrets) for the full picture, including how `--reveal`
relates to [`sq config export --expand`](/docs/cmd/config-export) and the
placeholder system.

{{< alert icon="🐥" >}}
**Renamed in v0.54.0.** The earlier `redact` option (default `true`) was
renamed to `secrets.reveal` (default `false`) for polarity-consistency with
the `--reveal` flag. Existing configs migrate automatically on first run.
Scripts that call `sq config get redact` or `sq config set redact ...`
need updating to the new key.
{{< /alert >}}

{{< readfile file="../cmd/options/secrets.reveal.help.txt" code="true" lang="text" >}}

### `secrets.store`

Default storage backend used by [`sq add`](/docs/cmd/add) when the source URL
carries a password: `inline` (write the URL verbatim into `sq.yml`, the
historical default) or `keyring` (write the full conn string to the OS keyring at a
fresh opaque ID and store a bare `${keyring:<id>}` placeholder in YAML).

```shell
# Make keyring the default for new sources
$ sq config set secrets.store keyring
```

The `--store` flag on `sq add` overrides this option per invocation. See
[Secrets](/docs/secrets#keyring) for the keyring scheme and the
threat model.

{{< readfile file="../cmd/options/secrets.store.help.txt" code="true" lang="text" >}}

### `result.column.rename`

{{< readfile file="../cmd/options/result.column.rename.help.txt" code="true" lang="text" >}}

The `result.column.rename` option is rather arcane: it allows you to change
the way `sq` de-duplicates column names. By default, a result set containing
duplicate column names is renamed like this:

```SQL
-- Columns returned from DB...
actor_id, first_name, last_name, last_update, actor_id, film_id, last_update

-- are renamed to
actor_id, first_name, last_name, last_update, actor_id_1, film_id, last_update_1
```

Thus, the second `actor_id` column becomes `actor_id_1`. Let's say you instead
wanted the column to be renamed to `actor_id:1`. Change the template value to
use `:` instead of `_`.

```shell
$ sq config set result.column.rename '{{.Name}}{{with .Recurrence}}:{{.}}{{end}}'
```

The option value must be a valid [Go text template](https://pkg.go.dev/text/template).
In addition to the standard Go functions, the [sprig](https://masterminds.github.io/sprig/)
functions are available. Here's an example of a template using the sprig `upper` function to
rename each column to uppercase.

```text
{{.Name | upper}}{{with .Recurrence}}:{{.}}{{end}}
```

The `.Alpha` template field maps the column index to `A, B ... Y, Z, AA, AB...`,
similar to how Microsoft Excel names columns. To use this style:

```shell
$ sq config set result.column.rename '{{.Alpha}}'
$ sq .actor
```

{{< alert icon="👉" >}}
[`ingest.column.rename`](#ingestcolumnrename) and [`result.column.rename`](#resultcolumnrename) are
different options, and you can use both:

- The _ingest_ option renames the columns of ingested data, such as a CSV file, before the data goes
  to the database.
- The _result_ option renames the columns of query results, after they come back from the database.
  {{< /alert >}}

### `diff.data.format`

{{< readfile file="../cmd/options/diff.data.format.help.txt" code="true" lang="text" >}}

### `diff.lines`

Configures the number of context lines that [`sq diff`](/docs/diff) shows before and after
a difference. You can use the `--unified` (`-U`) flag, e.g.:

```shell
$ sq diff @prod/sales.payments @staging/sales.payments -U4
```

{{< readfile file="../cmd/options/diff.lines.help.txt" code="true" lang="text" >}}

### `diff.stop`

Configures the default stop-after value for [`sq diff`](/docs/diff).
You can use the `--stop` (`-n`) flag, e.g.:

```shell
$ sq diff @prod/sales.payments @staging/sales.payments -n10
```

Note that `diff.stop` only applies to table row data diffs, not to metadata diffs.

{{< readfile file="../cmd/options/diff.stop.help.txt" code="true" lang="text" >}}

### `diff.max-hunk-size`

{{< readfile file="../cmd/options/diff.max-hunk-size.help.txt" code="true" lang="text" >}}

## Tuning

### `conn.max-idle`

{{< readfile file="../cmd/options/conn.max-idle.help.txt" code="true" lang="text" >}}

### `conn.max-idle-time`

{{< readfile file="../cmd/options/conn.max-idle-time.help.txt" code="true" lang="text" >}}

### `conn.max-lifetime`

{{< readfile file="../cmd/options/conn.max-lifetime.help.txt" code="true" lang="text" >}}

### `conn.max-open`

{{< readfile file="../cmd/options/conn.max-open.help.txt" code="true" lang="text" >}}

### `conn.open-timeout`

{{< readfile file="../cmd/options/conn.open-timeout.help.txt" code="true" lang="text" >}}

### `retry.max-interval`

{{< readfile file="../cmd/options/retry.max-interval.help.txt" code="true" lang="text" >}}

### `tuning.errgroup-limit`

{{< readfile file="../cmd/options/tuning.errgroup-limit.help.txt" code="true" lang="text" >}}

### `tuning.output-flush-threshold`

{{< readfile file="../cmd/options/tuning.output-flush-threshold.help.txt" code="true" lang="text" >}}

### `tuning.record-buffer`

{{< readfile file="../cmd/options/tuning.record-buffer.help.txt" code="true" lang="text" >}}

### `tuning.buffer-spill-limit`

{{< readfile file="../cmd/options/tuning.buffer-spill-limit.help.txt" code="true" lang="text" >}}

### `tuning.scan-buffer-limit`

{{< readfile file="../cmd/options/tuning.scan-buffer-limit.help.txt" code="true" lang="text" >}}

## Ingest

### `ingest.cache`

Enable or disable the ingest cache. You can also use the
[`sq cache enable`](/docs/cmd/cache-enable) and [`sq cache disable`](/docs/cmd/cache-disable)
commands.

{{< readfile file="../cmd/options/ingest.cache.help.txt" code="true" lang="text" >}}

### `cache.lock.timeout`

{{< readfile file="../cmd/options/cache.lock.timeout.help.txt" code="true" lang="text" >}}

### `ingest.column.rename`

{{< readfile file="../cmd/options/ingest.column.rename.help.txt" code="true" lang="text" >}}

{{< alert icon="👉" >}}
[`ingest.column.rename`](#ingestcolumnrename) and [`result.column.rename`](#resultcolumnrename) are
different options, and you can use both:

- The _ingest_ option renames the columns of ingested data, such as a CSV file, before the data goes
  to the database.
- The _result_ option renames the columns of query results, after they come back from the database.
  {{< /alert >}}

### `ingest.header`

{{< readfile file="../cmd/options/ingest.header.help.txt" code="true" lang="text" >}}

### `ingest.sample-size`

{{< readfile file="../cmd/options/ingest.sample-size.help.txt" code="true" lang="text" >}}

### `driver.csv.delim`

{{< readfile file="../cmd/options/driver.csv.delim.help.txt" code="true" lang="text" >}}

### `driver.csv.empty-as-null`

{{< readfile file="../cmd/options/driver.csv.empty-as-null.help.txt" code="true" lang="text" >}}

### `driver.csv.text-columns`

{{< readfile file="../cmd/options/driver.csv.text-columns.help.txt" code="true" lang="text" >}}

### `driver.bigquery.max-bytes-billed`

{{< readfile file="../cmd/options/driver.bigquery.max-bytes-billed.help.txt" code="true" lang="text" >}}

See [Cost](/docs/drivers/bigquery#cost).

### `driver.cassandra.allow-full-scan`

{{< readfile file="../cmd/options/driver.cassandra.allow-full-scan.help.txt" code="true" lang="text" >}}

See [Full table scans](/docs/drivers/cassandra#full-table-scans).

### `driver.databricks.ansi-mode`

{{< readfile file="../cmd/options/driver.databricks.ansi-mode.help.txt" code="true" lang="text" >}}

### `driver.mysql.tinyint1-as`

{{< readfile file="../cmd/options/driver.mysql.tinyint1-as.help.txt" code="true" lang="text" >}}
