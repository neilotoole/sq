---
title: "sq group"
description: "Get or set active group"
group: sources
draft: false
images: []
menu:
  docs:
    parent: "cmd"
toc: true
url: /docs/cmd/group
---

`sq group` gets or sets the active group. See [groups](/docs/source#groups) for how groups
organize sources.

Use `sq group --json` to see the active group with its sources and subgroups.
Supplying a group name changes the active group. To print the
{{< jsonschema "group/group" >}} without switching groups, run `sq group prod --jsonschema`.

## Reference

{{< readfile file="group.help.txt" code="true" lang="text" >}}
