---
title: "sq completion powershell"
description: "Generate powershell shell completion script"
group: misc
draft: false
images: []
menu:
  docs:
    parent: "cmd"
toc: true
url: /docs/cmd/completion-powershell
---

To load completions in every PowerShell session, add this line to your profile (`$PROFILE`):

```powershell
sq completion powershell | Out-String | Invoke-Expression
```

## Escape `@` in handles

In PowerShell, a word that starts with `@` is a
[splatting](https://learn.microsoft.com/powershell/module/microsoft.powershell.core/about/about_splatting)
expression, not text. PowerShell doesn't pass it to `sq`: `sq @sales` runs `sq` with no
arguments, and `sq @sales.orders` is a parse error. Escape the `@` with a backtick, or quote the
argument:

```powershell
sq `@sales.orders
sq '@sales.orders | .[0:5]'
```

Completion works the same way. PowerShell doesn't ask `sq` to complete a word that starts with a
bare `@`. Type `` `@ `` instead: `` `@sa `` then Tab completes to `` `@sales ``.

## Reference

{{< readfile file="completion-powershell.help.txt" code="true" lang="text" >}}
