---
title: "sq help"
description: "Show sq help"
group: misc
draft: false
images: []
menu:
  docs:
    identifier: "cmd_help"
    parent: "cmd"
toc: true
url: /docs/cmd/help
---

`sq help` prints the top-level help, the same as `sq --help`. Use `sq help inspect` or
`sq inspect --help` for a specific command. For a nested command, include its full path,
as in `sq help config keyring`.

Use `sq help --json` to explore commands from a script. Supply a command path to
limit the result to that command and its subcommands. The `--help` flag prints
text. For machine-readable help, use the `help` command with `--json`.

```sh
sq help --json | jq '.commands | keys'
sq help inspect --json | jq '.commands.inspect.modes'
sq help driver ls --json | jq '.commands["driver ls"].flags'
```

To get the JSON Schema for a command's output, add `--jsonschema` to the command.
For example, `sq inspect @sales --overview --jsonschema` works without connecting
to `@sales`. Use `sq help --jsonschema` for the schema of the command inventory.

For schemas shared across commands, use `sq help -j | jq '.jsonschema.global'`.
See [`sq jsonschema error`](/docs/cmd/jsonschema-error) for the schema of JSON errors
written to stderr.

## Reference

{{< readfile file="help.help.txt" code="true" lang="text" >}}
