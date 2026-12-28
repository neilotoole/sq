---
title: "sq skill"
description: "Read the agent skill embedded in sq"
group: misc
draft: false
images: []
menu:
  docs:
    parent: "cmd"
toc: true
url: /docs/cmd/skill
---

`sq skill`, `sq skill overview` and `sq skill SKILL.md` all print the embedded `SKILL.md`.
You can read driver references by topic without [installing the skill](/docs/cmd/skill-install).

```shell
$ sq skill clickhouse
$ sq skill postgres
```

## List topics

[`sq skill ls`](/docs/cmd/skill-ls) prints one topic per line, starting with `overview`.
Use `sq skill ls -v` to see each topic alongside its file path. You can use either column
to read a reference. For example, `sq skill clickhouse` and
`sq skill references/clickhouse.md` print the same file. Both forms support tab completion.

## Reference

{{< readfile file="skill.help.txt" code="true" lang="text" >}}
