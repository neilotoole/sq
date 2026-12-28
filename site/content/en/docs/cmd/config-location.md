---
title: "sq config location"
description: "Print config location"
group: config
draft: false
images: []
menu:
  docs:
    parent: "cmd"
toc: true
url: /docs/cmd/config-location
---

See the [config](/docs/config) section for an overview of `sq` configuration.

Use `sq config location --json` to see the path and how `sq` selected it.
Use `sq config location --jsonschema` to print the {{< jsonschema "config/config-location" >}},
which describes the fields and includes an example.

## Reference

{{< readfile file="config-location.help.txt" code="true" lang="text" >}}
