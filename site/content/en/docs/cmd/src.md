---
title: "sq src"
description: "Get or set active data source"
group: sources
draft: false
images: []
menu:
  docs:
    parent: "cmd"
toc: false
url: /docs/cmd/src
---

When no source is active, `sq src` prints nothing. Use `sq src --json` or
`sq src --yaml` to get an explicit `null` in that case.

{{< readfile file="src.help.txt" code="true" lang="text" >}}
