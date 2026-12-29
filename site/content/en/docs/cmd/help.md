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

{{< readfile file="sq-overview.help.txt" code="true" lang="text" >}}

Use `sq help flags` to browse query and global flags by purpose. Use `sq help examples` for
more examples or `sq help --all` for the [full reference](/docs/cmd/sq#reference).

For the same views of a specific command, put its name after `help`. For example, the
following commands show the flags, examples and full reference for [`sq inspect`](/docs/cmd/inspect).

```shell
$ sq help inspect flags
$ sq help inspect examples
$ sq help inspect --all
```

For nested commands, use the whole path, as in `sq help config theme show --all`.
The `--all` flag here belongs to `help`. For example, `sq help diff --all` prints the
reference for [`sq diff`](/docs/cmd/diff), while `sq diff --all` compares all metadata and data.

## Machine-readable help

`sq help --json` returns an inventory of the commands, arguments and flags available
in your installed version of `sq`. It works offline without reading your configuration.
Use the `help` command for this purpose. The `--help` flag always prints text.

The `commands` object uses command paths as keys. Supply a path after `help` to limit
the result to that command and its subcommands. For example, use
[jq](https://jqlang.github.io/jq/) to list the commands, then look up the flags for
`sq driver ls`.

```shell
$ sq help --json | jq -r '.commands | keys[]'
$ sq help driver ls --json | jq '.commands["driver ls"].flags | keys'
```

## Finding a command's JSON Schema {#finding-an-output-schema}

If a command supports [`--jsonschema`](/docs/jsonschema#preview-a-command), its `modes` entry
lists the possible outputs and their JSON Schema URLs. For example, the first command below
shows which arguments and flags select each [`sq inspect`](/docs/cmd/inspect) output.
The second prints the JSON Schema for a table's metadata.

```shell
$ sq help inspect --json | jq '.commands.inspect.modes'
$ sq inspect @sales.orders --jsonschema
```

To list all the commands that support `--jsonschema`, look for the ones with a `modes` entry.

```shell
$ sq help --json | jq -r '.commands | to_entries[] | select(.value.modes) | .key'
```

Use `sq help --jsonschema` for the {{< jsonschema "help/help" >}} of the inventory
itself. The inventory lists the JSON Schemas for [`sq.yml`](/docs/cmd/jsonschema-config),
[errors](/docs/cmd/jsonschema-error) and
[theme files](/docs/cmd/jsonschema-theme) under `jsonschema.global`.

## Reference

{{< readfile file="help.help.txt" code="true" lang="text" >}}
