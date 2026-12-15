---
title: "sq help"
description: "Show sq help"
group: misc
draft: false
images: []
menu:
  docs:
    identifier: "cmd_help"
    parent: "cmd"
toc: true
url: /docs/cmd/help
---

`sq help` prints the top-level help, the same as `sq --help`. Use `sq help inspect` or
`sq inspect --help` for a specific command. For a nested command, include its full path,
as in `sq help config keyring`.

## Reference

{{< readfile file="help.help.txt" code="true" lang="text" >}}
