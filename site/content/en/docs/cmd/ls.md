---
title: "sq ls"
description: "List data sources"
group: sources
draft: false
images: []
menu:
  docs:
    parent: "cmd"
toc: true
url: /docs/cmd/ls
---

`sq ls` [lists sources](/docs/source#list-sources) in the active group and its
descendants. Use `sq ls --group` to [list groups](/docs/source#list-groups) starting
at the root. Supply a group path, such as `prod`, to start either listing there.

## JSON output

| Command                | Result                                                                | JSON Schema                       |
| ---------------------- | --------------------------------------------------------------------- | --------------------------------- |
| `sq ls --json`         | An object with a flat `sources` array and the active source and group | {{< jsonschema "ls/ls" >}}        |
| `sq ls --group --json` | A group object with nested `groups` and `sources` where present       | {{< jsonschema "ls/ls--group" >}} |

Use `--jsonschema` to try [jq](https://jqlang.github.io/jq/) filters on the built-in
examples without reading your configuration. The first filter prints source handles.
The second walks the group tree and prints the name of each group, starting at the root.

```shell
$ sq ls --jsonschema -M | jq -r '.examples[0].sources[].handle'
$ sq ls --group --jsonschema -M | jq -r '.examples[0] | recurse(.groups[]?) | .name'
```

## Reference

{{< readfile file="ls.help.txt" code="true" lang="text" >}}
