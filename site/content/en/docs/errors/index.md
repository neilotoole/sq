---
title: Errors
description: The exit codes that sq returns, its error messages, and how to handle errors in a script.
lead: ""
draft: false
images: []
weight: 1420
toc: true
url: /docs/errors
---

If a command fails, `sq` prints a message and exits with a code other than `0`. This page explains
the exit codes, and how a script or an AI agent can find out what went wrong.

```shell
$ sq inspect @missing
sq: unknown source @missing

$ echo $?
1
```

## Exit codes

| Code  | Meaning                                                                                        |
| ----- | ---------------------------------------------------------------------------------------------- |
| `0`   | The command succeeded. That includes a query that finds no rows.                               |
| `1`   | The command failed, or you canceled it. [`sq diff` and `sq ping`](#diff-and-ping) differ.      |
| `2`   | Any error in [`sq diff`](#diff-and-ping).                                                      |
| `141` | The program reading the output stopped before `sq` had finished, as in `sq ... \| head`.       |
| Any   | If `sq` runs [another program](#other-programs) and it fails, `sq` can use the program's code. |

`141` doesn't mean that the query failed, but it can stop a script that uses `pipefail`. On Windows,
the code is `0` instead.

### Diff and ping

These commands also use `1` for a result:

- [`sq diff`](/docs/diff#exit-status) exits with `1` if it finds a difference. For any error, such
  as an unknown flag, it exits with `2`. It does the same if you cancel it.
- [`sq ping`](/docs/cmd/ping) exits with `1` if any of the sources fail. If you cancel it, it also
  exits with `1`, but doesn't print a message.

A difference or a failed source is part of the normal output, so it goes to `stdout`, and there's no
error message on `stderr`.

### Other programs

`sq` sometimes runs another program. For example, [`sq config edit`](/docs/cmd/config-edit) runs
your editor, and a source with a password in [1Password](/docs/secrets#op) runs `op`.

If the program fails, `sq` normally exits with the program's own code. That can be any number,
including `2`. If the program can't be found, or something kills it, the code is `1`.

## Error messages

Results go to `stdout`, and error messages go to `stderr`.

To find out if a command failed, check its exit code, not whether there's anything on `stderr`. `sq`
also uses `stderr` for other messages, such as the progress bar.

To include a stack trace, for example in a bug report, use `--error.stack` (`-E`). For
[JSON errors](#json-errors), use `--verbose` (`-v`) instead. See also
[logging](/docs/config#logging).

### What a failed command leaves behind

- **Output:** don't use it. If a query fails partway, `sq` can already have printed some of the
  rows. With `--json`, that incomplete output can still be valid JSON. If you use `--output` (`-o`)
  to write to a file, `sq` replaces the file only if the command succeeds.
- **Database changes:** a failed command can already have changed the database. For example, if a
  SQL script fails, the statements before the error have still run. Check before you run it again,
  or you could add the same rows twice. See
  [Errors and transactions](/docs/cmd/sql#errors-and-transactions).

## JSON errors

To get errors as JSON, use `--error.format=json`:

```shell {output=json}
$ sq --error.format=json inspect @missing
{
  "error": "unknown source @missing"
}
```

If the query is in `sq`'s own syntax, and has a syntax error, `parse_error` says where:

```shell {output=json}
$ sq --error.format=json '@sakila/pg.actor || .first_name'
{
  "error": "syntax error at line 1, col 18: unexpected '||'",
  "parse_error": {
    "input": "@sakila/pg.actor || .first_name",
    "issues": [
      {
        "line": 1,
        "col": 18,
        "start_char": 17,
        "stop_char": 18,
        "token": "||",
        "msg": "unexpected '||'"
      }
    ]
  }
}
```

`--error.format` changes only the errors. To get the results as JSON too, add `--json`.

To get JSON errors by default, set the [`error.format`](/docs/config#errorformat) option:

```shell
$ sq config set error.format json
```

`stderr` can still have plain text:

- `sq` can fail before it knows which format you want, for example because of a mistake in a flag,
  or because it can't read its config. Putting `--error.format=json` before the other flags helps.
- If `sq` runs [another program](#other-programs), such as your editor, that program's own messages
  come before the JSON.

All commands use the same JSON Schema for errors, which you can print with
[`sq jsonschema error`](/docs/cmd/jsonschema-error).

## Use in a script

Save `stdout` and `stderr` separately, and check the exit code before you use either. This script
gets the message from a JSON error, or uses the whole text if it isn't JSON. `-M` keeps color codes
out of the JSON.

```shell
if sq --error.format=json -M '@sakila/pg.actor' --json > actor.json 2> error.txt; then
  echo "Got $(jq length actor.json) rows"
else
  code=$?
  message=$(jq -r .error error.txt 2> /dev/null) || message=$(cat error.txt)
  echo "Failed: $message" >&2
  exit $code
fi
```

In a pipeline, the shell normally reports the exit code of only the last command. In Bash or Zsh,
use `set -o pipefail` to see when `sq` fails:

```shell
$ set -o pipefail
$ sq inspect @missing --json | jq .name
sq: unknown source @missing

$ echo $?
1
```

### Empty input

Some tools that run commands for you, such as some CI systems, connect an empty pipe to a command's
`stdin`. A query, or `sq sql`, then expects [data](/docs/query#stdin) from it, and fails:

```text
sq: unable to detect type of stdin
```

If you aren't piping data to `sq`, add `</dev/null` to the command, so that `sq` doesn't expect any:

```shell
$ sq '@sakila/pg.actor' </dev/null
```

If you are, `sq` can't tell what kind of data it is. See [Detect](/docs/source/detect#driver-type).

### AI agents

If an AI agent runs `sq` for you, install the [`sq` skill](/docs/agent-skills), which tells it how to
check for errors.
