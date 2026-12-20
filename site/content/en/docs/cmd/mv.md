---
title: "sq mv"
description: "Move/rename sources and groups"
group: sources
draft: false
images: []
menu:
  docs:
    parent: "cmd"
toc: true
url: /docs/cmd/mv
---

`sq mv` moves or renames sources and groups. See [move](/docs/source#move) in the sources guide.

With `--json`, moving a source returns the source with its new handle. Renaming a
group returns the group with its sources and subgroups.

Use `--jsonschema` to preview either result without moving anything.

```sh
sq mv @pg prod --jsonschema
sq mv staging prod --jsonschema
```

## Reference

{{< readfile file="mv.help.txt" code="true" lang="text" >}}
