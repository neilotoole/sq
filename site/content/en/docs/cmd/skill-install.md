---
title: "sq skill install"
description: "Install or refresh the embedded sq agent skill"
group: misc
draft: false
images: []
menu:
  docs:
    parent: "cmd"
toc: true
url: /docs/cmd/skill-install
---

`sq skill install` copies the [agent skill](/docs/agent-skills) and its references into
`.agents/skills/sq/` and `.claude/skills/sq/` in the current directory. To install for all
projects, add `--global`.

```shell
# Install only in .agents/skills/sq/ for this project
$ sq skill install --agent codex

# Install only for Claude Code in your home directory
$ sq skill install --global --agent claude-code
```

Repeat the command with the same flags after upgrading `sq`. The installer refuses to overwrite
a modified skill or one installed by another tool. Check [`sq skill status`](/docs/cmd/skill-status)
before moving a copy aside.

To uninstall the skill, delete the `sq/` directories that `sq skill status` lists.

## Reference

{{< readfile file="skill-install.help.txt" code="true" lang="text" >}}
