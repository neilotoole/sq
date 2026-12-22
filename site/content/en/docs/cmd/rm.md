---
title: "sq rm"
description: "Remove data source"
group: sources
draft: false
images: []
menu:
  docs:
    parent: "cmd"
toc: true
url: /docs/cmd/rm
---

`sq rm` removes sources and groups from your configuration. Removing a group also
removes all sources in its subgroups. See [remove](/docs/source#remove) in the sources guide.

## JSON and YAML output

Since `sq` v0.57.0, a successful removal returns a list of removed sources in JSON
and YAML, even without `--verbose`. Removing one source returns a list with one item.
Removing an empty group returns `[]`. Text output remains silent unless you use
`--verbose`.

If your script previously checked for empty stdout, check the list length instead.
You can try this on the examples in the {{< jsonschema "rm/rm" >}} **without removing
anything**. The following command prints `1` and then `0`.

```sh
sq rm @pg --jsonschema -M | jq '.examples[] | length'
```

## Reference

{{< readfile file="rm.help.txt" code="true" lang="text" >}}
