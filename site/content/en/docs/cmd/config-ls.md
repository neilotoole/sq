---
title: "sq config ls"
description: "List config options"
group: config
draft: false
images: []
menu:
  docs:
    parent: "cmd"
toc: true
url: /docs/cmd/config-ls
---

See the [config](/docs/config) section for an overview of `sq` configuration.

## JSON output

`sq config ls --json` returns an object of configured options, or `{}` when none are set.
With `--src`, the result includes applicable options inherited from the base configuration.
Use `--verbose` to include defaults and help for each option. If your configuration enables
verbose output, pass `--verbose=false` to get the plain key-value pairs.

Run `sq config ls --jsonschema` to preview the {{< jsonschema "config/config-ls" >}} for
both forms.

If you edit `sq.yml` by hand and enter a value of the wrong type, ordinary output
shows the value as written and may fail JSON Schema validation.

## Reference

{{< readfile file="config-ls.help.txt" code="true" lang="text" >}}
