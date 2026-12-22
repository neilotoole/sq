---
title: "sq config get"
description: "Show config option"
group: config
draft: false
images: []
menu:
  docs:
    parent: "cmd"
toc: true
url: /docs/cmd/config-get
---

See the [config](/docs/config) section for an overview of `sq` configuration.

## JSON output

`sq config get conn.max-open --json` returns one key. Its value is `null` if the option
is unset. With `--verbose`, the result describes the option, including its default and
effective value. For a source, `source` tells you where that value came from. A value
inherited from the base configuration has `source: "base"` and `is_set: false`.

Use `sq config get conn.max-open --jsonschema` to preview both forms. Supply a valid
option name. The same {{< jsonschema "config/config-get" >}} applies to every option.

If you edit `sq.yml` by hand and enter a value of the wrong type, ordinary output
shows the value as written and may fail JSON Schema validation.

## Reference

{{< readfile file="config-get.help.txt" code="true" lang="text" >}}
