---
title: "sq ls"
description: "List data sources"
group: sources
draft: false
images: []
menu:
  docs:
    parent: "cmd"
toc: true
url: /docs/cmd/ls
---

`sq ls` lists sources, or, with `--group`, groups. See [list sources](/docs/source#list-sources)
and [list groups](/docs/source#list-groups).

By default, `sq ls` lists sources in the active group and all its descendants.
Use `sq ls --group` to see the group tree starting at the root. To start either
listing at a particular group, supply its path.

The two listings have different JSON structures. You can compare them without
reading your configuration.

```sh
sq ls --jsonschema -M | jq '.examples[0]'
sq ls --group --jsonschema -M | jq '.examples[0]'
```

## Reference

{{< readfile file="ls.help.txt" code="true" lang="text" >}}
