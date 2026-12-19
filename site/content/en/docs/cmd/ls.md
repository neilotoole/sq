---
title: "sq ls"
description: "List data sources"
group: sources
draft: false
images: []
menu:
  docs:
    parent: "cmd"
toc: false
url: /docs/cmd/ls
---

By default, `sq ls` lists sources in the active group and all its descendants.
Use `sq ls --group` to see the group tree starting at the root. To start either
listing at a particular group, supply its path.

The two listings have different JSON structures. You can compare them without
reading your configuration.

```sh
sq ls --jsonschema -M | jq '.examples[0]'
sq ls --group --jsonschema -M | jq '.examples[0]'
```

{{< readfile file="ls.help.txt" code="true" lang="text" >}}
