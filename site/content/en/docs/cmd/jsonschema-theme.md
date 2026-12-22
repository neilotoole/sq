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

`sq jsonschema theme` prints the schema for a [color theme](/docs/config/themes).
Your editor can use it to suggest element names and check colors and text attributes.

## Use the schema offline

Save the schema in your [configuration directory](/docs/cmd/config-location), one level
above `themes/`. This keeps the schema out of the list of themes.

```sh
sq jsonschema theme -M > theme.schema.json
```

Put this comment on the first line of the theme file to tell the YAML language server
to read your local copy.

```yaml
# yaml-language-server: $schema=../theme.schema.json
```

After upgrading `sq`, run the command again to refresh the local copy. To follow the
latest published schema automatically, use the URL in the
[theme example](/docs/config/themes#customizing-a-theme).

For the JSON output of a command that displays a theme, use
[`sq config theme show --jsonschema`](/docs/cmd/config-theme-show#json-output).

## Reference

{{< readfile file="jsonschema-theme.help.txt" code="true" lang="text" >}}
