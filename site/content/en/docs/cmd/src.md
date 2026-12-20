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

Source option types assume valid settings in `sq.yml`. If you edit the file by hand,
`sq src --json` can show a null or invalid option value so you can correct it.
That output can fail schema validation even when the command succeeds.

{{< readfile file="src.help.txt" code="true" lang="text" >}}
