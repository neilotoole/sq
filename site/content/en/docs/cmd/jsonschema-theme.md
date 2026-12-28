---
title: "sq jsonschema theme"
description: "Print the JSON Schema for YAML color theme files"
group: misc
draft: false
images: []
menu:
  docs:
    parent: "cmd"
toc: true
url: /docs/cmd/jsonschema-theme
---

`sq jsonschema theme` prints the [JSON Schema](/docs/jsonschema) for a
[color theme](/docs/config/themes). Your editor can use it to suggest element names and check
colors and text attributes.

## Use the JSON Schema offline {#use-the-schema-offline}

Save the JSON Schema in your [configuration directory](/docs/cmd/config-location), one level
above `themes/`. This keeps it out of the list of themes.

```shell
$ sq jsonschema theme -M > theme.schema.json
```

Put this comment on the first line of the theme file to use your local copy. The YAML
language server recognizes this syntax from version 1.22.0 onward. With an older version,
use the [longer form](/docs/config/themes#suggestions-in-your-editor) with the same path.

```yaml
# $schema: ../theme.schema.json
```

After upgrading `sq`, run the command again to refresh the local copy. To follow the
latest published version automatically, use the URL in the
[theme example](/docs/config/themes#customizing-a-theme).

For the JSON output of a command that displays a theme, use
[`sq config theme show --jsonschema`](/docs/cmd/config-theme-show#json-output).

## Reference

{{< readfile file="jsonschema-theme.help.txt" code="true" lang="text" >}}
