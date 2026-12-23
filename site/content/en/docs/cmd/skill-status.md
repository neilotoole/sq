---
title: "sq skill status"
description: "Check installed copies of the sq agent skill"
group: misc
draft: false
images: []
menu:
  docs:
    parent: "cmd"
toc: true
url: /docs/cmd/skill-status
---

`sq skill status` compares the copies in the current directory with the skill in your `sq`
binary. Use the same `--global` and `--agent` flags as [`sq skill install`](/docs/cmd/skill-install)
to check a specific installation.

When comparing Markdown files, `sq` treats LF and CRLF line endings as equivalent. If it
can't check a directory, it reports the error, checks the other selected directories and
exits with a nonzero status.

A copy marked `different build` can be refreshed by repeating the install command. If the
status is `modified`, save your edits and move the directory aside before reinstalling.
If it says `not managed by sq`, check which [installer](/docs/agent-skills) you used.

## Reference

{{< readfile file="skill-status.help.txt" code="true" lang="text" >}}
