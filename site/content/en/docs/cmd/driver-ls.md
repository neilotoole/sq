---
title: "sq driver ls"
description: "List available drivers"
group: sources
draft: false
images: []
menu:
  docs:
    parent: "cmd"
toc: false
url: /docs/cmd/driver-ls
aliases:
  - /docs/cmd/driver_ls
---

{{< readfile file="driver-ls.help.txt" code="true" lang="text" >}}

Run `sq driver ls --jsonschema` to print the JSON Schema for the output of
`sq driver ls --json`. Place `--jsonschema` after both `driver` and `ls`. This works
offline.

## Default Output

{{< readfile file="driver-ls.output.txt" code="true" lang="text" >}}
