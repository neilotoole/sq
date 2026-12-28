---
title: "sq config edit"
description: "Edit config in $EDITOR"
group: config
draft: false
images: []
menu:
  docs:
    parent: "cmd"
toc: true
url: /docs/cmd/config-edit
---

Use `sq config edit` to edit base options or `sq config edit @sales` to edit one source.
Add `-v` to see each option's help in the editor.

The first line selects the [JSON Schema](/docs/cmd/jsonschema-config#editor-support)
for the file you're editing. A YAML editor can suggest option names and check values,
including which options apply to the source's driver.

When you edit a source, `sq` rejects an option that doesn't apply to it, such as a base-only option
or another driver's, and leaves the config unchanged. The source may already have such an option,
for example from an earlier `sq` version. The editor shows it under a comment, and `sq` keeps it
unless you delete its line.

See [Config](/docs/config#edit) for examples.

## Reference

{{< readfile file="config-edit.help.txt" code="true" lang="text" >}}
