---
title: "sq rm"
description: "Remove data source"
group: sources
draft: false
images: []
menu:
  docs:
    parent: "cmd"
toc: false
url: /docs/cmd/rm
---

Use `sq rm @pg --jsonschema` to inspect the output schema without removing anything.

With `--json` or `--yaml`, a successful removal returns a list of the removed sources,
including sources in subgroups. This applies even without `--verbose`. Scripts that
previously expected empty output can check the list length. Text output remains
silent unless you request `--verbose`.

{{< readfile file="rm.help.txt" code="true" lang="text" >}}
