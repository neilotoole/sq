---
title: "sq inspect"
description: "Inspect data source schema and stats"
group: query
draft: false
images: []
menu:
  docs:
    parent: "cmd"
toc: false
url: /docs/cmd/inspect
---

`sq inspect` inspects metadata (schema/structure, tables, columns) for a source,
or for an individual table. When used with `--json`, the output of `sq inspect` can
be fed into other tools such as [jq](https://jqlang.github.io/jq/) to enable complex data pipelines.

To see which JSON fields to expect, add `--jsonschema` to the command you plan to
run. For example, these commands print different schemas for an overview and a table.

```sh
sq inspect @sales --overview --jsonschema
sq inspect @sales.orders --jsonschema
```

You can use these examples without configuring `@sales`. The lookup works offline
and skips reading stdin, resolving credentials and connecting to the source.
Use shell redirection to save the schema, for example
`sq inspect .orders --jsonschema -M > table.schema.json`.
To see all six modes and what selects each one, run
`sq help inspect -jM | jq '.commands.inspect.modes'`.

See the [inspect guide](/docs/inspect) for an overview of `sq inspect`.

![sq_inspect_source_text_verbose.png](/images/sq_inspect_source_text_verbose.png)

## Reference

{{< readfile file="inspect.help.txt" code="true" lang="text" >}}
