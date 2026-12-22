---
title: "sq skill ls"
description: "List embedded skill topics"
group: misc
draft: false
images: []
menu:
  docs:
    parent: "cmd"
toc: true
url: /docs/cmd/skill-ls
---

`sq skill ls` lists the topics embedded in this build of `sq`.
The first topic, `overview`, maps to `SKILL.md`. Add `-v` to see the file path for each topic.

The default output has one topic per line. Pass each line to [`sq skill`](/docs/cmd/skill)
to read the overview and all the driver references.

```shell
sq skill ls | while read -r topic; do
  sq skill "$topic"
done
```

## Reference

{{< readfile file="skill-ls.help.txt" code="true" lang="text" >}}
