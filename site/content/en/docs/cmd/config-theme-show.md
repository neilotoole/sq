---
title: "sq config theme show"
description: "Show a color theme"
group: config
draft: false
images: []
menu:
  docs:
    parent: "cmd"
toc: true
url: /docs/cmd/config-theme-show
---

Part of the [`sq config theme`](/docs/cmd/config-theme) command group; see
[Themes](/docs/config/themes).

## JSON output

`sq config theme show github --json` describes the theme and its resolved styles.
Use `--verbose` to include every element and where its style came from.
If the selected theme is broken, JSON and YAML output leave `stdout` empty.
`sq` reports the problem on `stderr` and exits with status 1.

Run `sq config theme show --jsonschema` to preview the
{{< jsonschema "config/config-theme-show" >}} for the result. To check a YAML theme file
in your editor, use [`sq jsonschema theme`](/docs/cmd/jsonschema-theme).

## Reference

{{< readfile file="config-theme-show.help.txt" code="true" lang="text" >}}
