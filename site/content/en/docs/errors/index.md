---
title: Errors
description: The exit codes that sq returns, its error messages, and how to handle errors in a script.
lead: ""
draft: false
images: []
weight: 1260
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

| Code  | Meaning                                                                                           |
| ----- | ------------------------------------------------------------------------------------------------- |
| `0`   | The command succeeded. That includes a query that finds no rows.                                  |
| `1`   | The command failed, or you canceled it. For `sq diff` and `sq ping`, see below.                   |
| `2`   | Only for [`sq diff`](/docs/diff#exit-status): the comparison itself failed.                       |
| `141` | The program reading the output stopped early, as in `sq ... \| head`. This isn't used on Windows. |

Two commands also use `1` for a result that isn't an error in the command itself:

- [`sq diff`](/docs/diff#exit-status) exits with `1` if it finds a difference.
- [`sq ping`](/docs/cmd/ping) exits with `1` if any of the sources fail.

Both print the result to `stdout` as usual, and nothing to `stderr`.

Some commands run another program. For example, [`sq config edit`](/docs/cmd/config-edit) runs your
editor, and `sq db dump` can run `pg_dump`. If that program fails, `sq` exits with the program's own
code, which can be any number.

## Error messages

Results go to `stdout`, and error messages go to `stderr`.

To find out if a command failed, check its exit code, not whether there's anything on `stderr`. `sq`
also uses `stderr` for other messages, such as the progress bar.

{{< alert icon="👉" >}}
Don't use the output of a command that failed. If a query fails partway, `sq` can already have
printed some of the rows. With `--json`, that incomplete output can still be valid JSON.

If you use `--output` (`-o`) to write to a file, `sq` replaces the file only if the command
succeeds.
{{< /alert >}}

To include a stack trace, for example in a bug report, use `--error.stack` (`-E`). See also
[logging](/docs/config#logging).

## JSON errors

To get errors as JSON, use `--error.format=json`:

```shell {output=json}
$ sq --error.format=json inspect @missing
{
  "error": "unknown source @missing"
}
```

If the query has a syntax error, `parse_error` says where:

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

Put `--error.format=json` first. If there's a mistake in a flag before it, such as a misspelled
name, the error is plain text. To get JSON errors every time, set the
[`error.format`](/docs/config#errorformat) option instead:

```shell
$ sq config set error.format json
```

All commands use the same JSON Schema for errors, which you can print with
[`sq jsonschema error`](/docs/cmd/jsonschema-error).

## Use in a script

Save `stdout` and `stderr` separately, and check the exit code before you use either:

```shell
if sq --error.format=json '@sakila/pg.actor' --json > actor.json 2> error.json; then
  echo "Got $(jq length actor.json) rows"
else
  echo "Failed: $(jq -r .error error.json)"
fi
```

In a pipeline, the shell normally reports the exit code of only the last command. In Bash or Zsh,
use `set -o pipefail` to see when `sq` fails:

```shell
$ set -o pipefail
$ sq '@sakila/pg.actr' --json | jq length
$ echo $?
1
```

If an AI agent runs `sq` for you, install the [`sq` skill](/docs/agent-skills), which covers this
too.
