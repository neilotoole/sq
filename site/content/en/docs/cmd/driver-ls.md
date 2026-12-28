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

`sq driver ls` lists the drivers available to your installation of `sq`.
See the [driver documentation](/docs/drivers) for details about each driver.

{{< readfile file="driver-ls.output.txt" code="true" lang="text" >}}

## JSON output

`sq driver ls --json` returns an array with one object per driver. For example,
use [jq](https://jqlang.github.io/jq/) to list the installed SQL drivers by type.

```shell
$ sq driver ls --json | jq -r '.[] | select(.is_sql) | .type'
```

Use `sq driver ls --jsonschema` to print the {{< jsonschema "driver/driver-ls" >}}
offline. Place `--jsonschema` after the full command path, including `ls`.

## Reference

{{< readfile file="driver-ls.help.txt" code="true" lang="text" >}}
