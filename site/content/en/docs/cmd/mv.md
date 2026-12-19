---
title: "sq mv"
description: "Move/rename sources and groups"
group: sources
draft: false
images: []
menu:
  docs:
    parent: "cmd"
toc: false
url: /docs/cmd/mv
---

With `--json`, moving a source returns the source with its new handle. Renaming a
group returns the group with its sources and subgroups.

Use `--jsonschema` to preview either result without moving anything.

```sh
sq mv @pg prod --jsonschema
sq mv staging prod --jsonschema
```

{{< readfile file="mv.help.txt" code="true" lang="text" >}}
