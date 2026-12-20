---
title: "sq version"
description: "Print sq version"
group: misc
draft: false
images: []
menu:
  docs:
    parent: "cmd"
toc: true
url: /docs/cmd/version
---

`sq version` prints the `sq` version, and reports whether a newer version is available. See
[upgrade](/docs/install#upgrade).

`sq` v0.57.0 introduces the first JSON Schema revision, `rev1`. Several releases can
share a revision. Use `sq version -v` to see the revision and catalog URL for your
installation. In scripts, use
`sq version -jM | jq '.jsonschema'` to get both values and the URLs for schemas
shared across commands.

Use [`sq help --json`](/docs/cmd/help) to find the schema for a specific command.

## Reference

{{< readfile file="version.help.txt" code="true" lang="text" >}}
