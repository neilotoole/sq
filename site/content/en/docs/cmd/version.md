---
title: "sq version"
description: "Print sq version"
group: misc
draft: false
images: []
menu:
  docs:
    parent: "cmd"
toc: false
url: /docs/cmd/version
---

Several releases of `sq` can share a JSON Schema revision. Use `sq version -v`
to see the revision and catalog URL for your installation. In scripts, use
`sq version -jM | jq '.jsonschema'` to get both values and the URLs for schemas
shared across commands.

Use [`sq help --json`](/docs/cmd/help) to find the schema for a specific command.

{{< readfile file="version.help.txt" code="true" lang="text" >}}
