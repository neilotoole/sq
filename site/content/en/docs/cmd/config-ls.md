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

With `--src` and `--verbose`, `source` tells you where each value came from. `is_set` is true only
if the source itself sets the option, so a value inherited from the base configuration has
`source: "base"` and `is_set: false`.

Run `sq config ls --jsonschema` to preview the {{< jsonschema "config/config-ls" >}} for
both forms.

If you edit `sq.yml` by hand and enter a value of the wrong type, ordinary output
shows the value as written and may fail JSON Schema validation.

JSON represents non-finite YAML numbers as the strings `"+Inf"`, `"-Inf"` and `"NaN"`.

## Invalid and null values

If you enter `conn.max-open: nonsense` in `sq.yml`, queries use the default of `0`.
Both `sq config ls --src` and `sq config get --src` show `nonsense` so you can find
and correct the invalid setting.

A `null` on the source masks the base setting. For example, if the base sets `conn.max-open` to `5`
and the source sets it to `null`, queries use the default of `0`. Verbose output shows `NULL` in the
`VALUE` column and `source` in the `SOURCE` column. JSON and YAML preserve the `null`.

## Reference

{{< readfile file="config-ls.help.txt" code="true" lang="text" >}}
