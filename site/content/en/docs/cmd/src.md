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

Use `sq src --jsonschema` to see both cases. To try a filter on the built-in
examples, run `sq src --jsonschema -M | jq '.examples[] | .handle'`.

{{< readfile file="src.help.txt" code="true" lang="text" >}}
