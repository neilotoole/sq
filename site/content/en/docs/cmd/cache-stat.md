---
title: "sq cache stat"
description: "Show cache info"
group: cache
draft: false
images: []
menu:
  docs:
    parent: "cmd"
toc: true
url: /docs/cmd/cache-stat
---

For background on `sq`'s caching mechanism, see the [sources](/docs/source#cache) section.

In `sq cache stat --json`, `enabled` reports whether ingest caching is on by
default. The `size` field gives the total size in bytes when available. Use
`sq cache stat --jsonschema` to print the {{< jsonschema "cache/cache-stat" >}}, which describes the
fields and includes a sample result.

## Reference

{{< readfile file="cache-stat.help.txt" code="true" lang="text" >}}
