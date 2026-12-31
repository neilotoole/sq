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
close the file unchanged to stop. If you stop, `sq` keeps your text in the temporary file, and prints
the file's path. When you edit a source, that file includes any password that's in its location, so
delete it when you no longer need it. In a script, where `stdin` isn't a terminal, `sq` doesn't open
the editor again.

When you edit a source, `sq` rejects an option that doesn't apply to it, such as a base-only option
or another driver's, and leaves the config unchanged. The source may already have such an option,
for example from an earlier `sq` version. The editor shows it under a comment, and `sq` keeps it
unless you delete its line.

See [Config](/docs/config#edit) for examples.

## Reference

{{< readfile file="config-edit.help.txt" code="true" lang="text" >}}
