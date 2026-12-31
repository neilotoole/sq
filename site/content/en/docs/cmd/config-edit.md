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

If the edited text isn't valid, for example because an option name is misspelled, `sq` doesn't save
it. It opens the editor again, with your text and the error at the top. Fix the problem and save, or
close the file unchanged to stop. `sq` also stops if `stdin` isn't a terminal, or if the editor has
opened 10 times.

When it stops, `sq` keeps your text in a temporary file, and prints the file's path. If you were
editing a source, that file includes any password that's in its location, so delete the file when you
no longer need it.

When you edit a source, `sq` rejects an option that doesn't apply to it, such as a base-only option
or another driver's, and leaves the config unchanged. The source may already have such an option,
for example from an earlier `sq` version. The editor shows it under a comment, and `sq` keeps it
unless you delete its line.

See [Config](/docs/config#edit) for examples.

## Reference

{{< readfile file="config-edit.help.txt" code="true" lang="text" >}}
