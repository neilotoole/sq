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

`sq version` prints the installed version of `sq` and reports whether an
[upgrade](/docs/install#upgrade) is available.

## JSON Schema revision

Use `sq version -v` to find the **JSON Schema revision** and **JSON Schema catalog**
for your installation. The revision identifies the whole collection of JSON Schemas.
The [catalog](/docs/jsonschema#schema-catalog) lists the ones in that revision and their URLs.

For example, `sq` v0.57.0 introduced `rev1`. Published revisions are immutable, and
several releases of `sq` can share a revision. Use the revision reported by your
installed copy of `sq` when choosing JSON Schemas for a script.

```sh
sq version --json | jq '.jsonschema'
```

The `revision` and `catalog` fields identify the collection. The `global` object
contains URLs for [JSON errors](/docs/cmd/jsonschema-error) and
[YAML theme files](/docs/cmd/jsonschema-theme).
Use [`sq help --json`](/docs/cmd/help#finding-an-output-schema) to find a particular
command's JSON Schema, or `sq version --jsonschema` to print the
{{< jsonschema "version/version" >}} for `sq version --json` itself.

## Reference

{{< readfile file="version.help.txt" code="true" lang="text" >}}
