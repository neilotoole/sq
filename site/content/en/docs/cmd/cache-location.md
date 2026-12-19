---
title: "sq cache location"
description: "Print cache location"
group: cache
draft: false
images: []
menu:
  docs:
    parent: "cmd"
toc: false
url: /docs/cmd/cache-location
---

For background on `sq`'s caching mechanism, see the [sources](/docs/source#cache) section.

To get the directory path in a script, run `sq cache location -jM | jq -r '.location'`.
Use `sq cache location --jsonschema` to preview the response structure.

## Reference

{{< readfile file="cache-location.help.txt" code="true" lang="text" >}}
