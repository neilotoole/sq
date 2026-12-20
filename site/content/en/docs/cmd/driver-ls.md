---
title: "sq driver ls"
description: "List available drivers"
group: sources
draft: false
images: []
menu:
  docs:
    parent: "cmd"
toc: true
url: /docs/cmd/driver-ls
aliases:
  - /docs/cmd/driver_ls
---

`sq driver ls` lists the drivers available to `sq`. See the [driver documentation](/docs/drivers).

Run `sq driver ls --jsonschema` to print the JSON Schema for the output of
`sq driver ls --json`. Place `--jsonschema` after both `driver` and `ls`. This works
offline.

{{< readfile file="driver-ls.output.txt" code="true" lang="text" >}}

## Reference

{{< readfile file="driver-ls.help.txt" code="true" lang="text" >}}
