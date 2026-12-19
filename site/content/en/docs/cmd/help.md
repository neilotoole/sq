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
toc: false
url: /docs/cmd/help
---

Use `sq help` for top-level help or `sq help add` for help with `sq add`.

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

{{< readfile file="help.help.txt" code="true" lang="text" >}}
