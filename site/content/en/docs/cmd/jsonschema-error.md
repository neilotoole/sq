---
title: "sq jsonschema error"
description: "Print the JSON Schema for structured errors"
group: misc
draft: false
images: []
menu:
  docs:
    parent: "cmd"
toc: true
url: /docs/cmd/jsonschema-error
---

`sq jsonschema error` prints the [JSON Schema](/docs/jsonschema#structured-errors) for
structured errors on stderr. Every command uses the same one. You can read
it offline, even when you have no sources configured.

## Handling errors in a script

Use `--json` to request JSON results on stdout and `--error.format=json` to request
JSON errors on stderr. You can set them independently.

```shell
$ sq inspect @sales.orders --json --error.format=json
```

Capture the streams separately and check the exit status. On failure, look for the
`error` field in the JSON on stderr. Be prepared for plain text if `sq` fails before
it can select an error format, for example when it encounters an unknown flag.

A query syntax error can also include a `parse_error` object with the query and
the location of each problem. Use [jq](https://jqlang.github.io/jq/) to see a
built-in example without running a query.

```shell
$ sq jsonschema error -M | jq '.examples[] | select(.parse_error)'
```

For the JSON Schema of a successful result, add `--jsonschema` to the command itself.
See [`sq help`](/docs/cmd/help#finding-an-output-schema) to find supported commands.

## Reference

{{< readfile file="jsonschema-error.help.txt" code="true" lang="text" >}}
