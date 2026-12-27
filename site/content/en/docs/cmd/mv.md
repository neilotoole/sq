---
title: "sq mv"
description: "Move/rename sources and groups"
group: sources
draft: false
images: []
menu:
  docs:
    parent: "cmd"
toc: true
url: /docs/cmd/mv
---

`sq mv` moves or renames sources and groups. See [move](/docs/source#move) in the
sources guide.

## JSON output

The first argument determines what `sq mv --json` returns. Use `--jsonschema` to
print the JSON Schema for either result, **without moving or renaming anything**. The sources and
groups in these examples don't need to exist.

| Command                           | JSON Schema                                                                          |
| --------------------------------- | ------------------------------------------------------------------------------------ |
| `sq mv @pg prod --jsonschema`     | {{< jsonschema "mv/mv--source" "The source with its new handle, `@prod/pg`" >}}      |
| `sq mv staging prod --jsonschema` | {{< jsonschema "mv/mv--group" "The renamed group with its sources and subgroups" >}} |

A handle such as `@pg` selects a source, even when the destination is a group.
A group name such as `staging` selects the group tree.

## Reference

{{< readfile file="mv.help.txt" code="true" lang="text" >}}
