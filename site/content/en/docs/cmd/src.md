---
title: "sq src"
description: "Get or set active data source"
group: sources
draft: false
images: []
menu:
  docs:
    parent: "cmd"
toc: true
url: /docs/cmd/src
---

`sq src` shows the [active source](/docs/source#active-source). Supply a handle,
as in `sq src @pg`, to make that source active.

## JSON output

`sq src --json` returns a source object when a source is active. With no active
source, JSON and YAML return `null` and text output is empty. If your script checks
for empty `stdout`, switch to testing the parsed value.

```shell
$ sq src --json | jq -r '.handle // "No active source"'
```

The {{< jsonschema "src/src" >}} covers both results. You can try the same filter
on its two built-in examples without reading or changing your configuration.

```shell
$ sq src --jsonschema -M | jq -r '.examples[] | .handle // "No active source"'
```

The JSON Schema assumes valid source options. If you edit `sq.yml` by hand, `sq src` can
show a null or invalid option value so you can correct it. In that case, the output
can fail validation even when the command succeeds.

## Reference

{{< readfile file="src.help.txt" code="true" lang="text" >}}
