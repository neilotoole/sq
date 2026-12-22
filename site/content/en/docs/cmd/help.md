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

`sq help` prints the same text as `sq --help`. For help with a specific command, use
`sq help inspect` or `sq inspect --help`. For a nested command, include its full path,
as in `sq help driver ls`.

## Machine-readable help

`sq help --json` returns an inventory of the commands, arguments and flags available
in your installed version of `sq`. It works offline without reading your configuration.
Use the `help` command for this purpose. The `--help` flag always prints text.

The `commands` object uses command paths as keys. Supply a path after `help` to limit
the result to that command and its subcommands. For example, use
[jq](https://jqlang.github.io/jq/) to list the commands, then look up the flags for
`sq driver ls`.

```sh
sq help --json | jq -r '.commands | keys[]'
sq help driver ls --json | jq '.commands["driver ls"].flags | keys'
```

## Finding an output schema

If a command supports [`--jsonschema`](/docs/jsonschema#preview-a-command), its `modes` entry
lists the possible outputs and their schema URLs. For example, the first command below
shows which arguments and flags select each [`sq inspect`](/docs/cmd/inspect) output.
The second prints the schema for a table.

```sh
sq help inspect --json | jq '.commands.inspect.modes'
sq inspect @sales.orders --jsonschema
```

Use `sq help --jsonschema` for the {{< jsonschema "help/help" >}} of the inventory
itself. The inventory lists the [error schema](/docs/cmd/jsonschema-error) and the
[theme file schema](/docs/cmd/jsonschema-theme) under `jsonschema.global`.

## Reference

{{< readfile file="help.help.txt" code="true" lang="text" >}}
