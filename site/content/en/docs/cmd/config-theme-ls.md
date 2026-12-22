---
title: "sq config theme ls"
description: "List color themes"
group: config
draft: false
images: []
menu:
  docs:
    parent: "cmd"
toc: true
url: /docs/cmd/config-theme-ls
---

Part of the [`sq config theme`](/docs/cmd/config-theme) command group; see
[Themes](/docs/config/themes).

## JSON output

`sq config theme ls --json` lists themes and reports the terminal's background and color
depth. Each entry includes `active` and `builtin`. Check `broken` and `skipped` for files
that `sq` couldn't use.

Run `sq config theme ls --jsonschema` to preview the
{{< jsonschema "config/config-theme-ls" >}} without reading any theme files.

## Reference

{{< readfile file="config-theme-ls.help.txt" code="true" lang="text" >}}
