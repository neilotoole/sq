---
title: "sq group"
description: "Get or set active group"
group: sources
draft: false
images: []
menu:
  docs:
    parent: "cmd"
toc: false
url: /docs/cmd/group
---

Use `sq group --json` to see the active group with its sources and subgroups.
Supplying a group name changes the active group. To preview the JSON structure
without switching groups, run `sq group prod --jsonschema`.

{{< readfile file="group.help.txt" code="true" lang="text" >}}
