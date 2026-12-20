---
title: "sq jsonschema error"
description: "Print the JSON Schema for structured errors"
group: misc
draft: false
images: []
menu:
  docs:
    parent: "cmd"
toc: false
url: /docs/cmd/jsonschema-error
---

Use `sq jsonschema error` to get the schema for JSON errors from the installed build.
For example, you can inspect a syntax error without running a query.

```sh
sq jsonschema error -M | jq '.examples[] | select(.parse_error)'
```

Use `--error.format=json` to request JSON diagnostics on stderr. Check the exit
status first. Some failures, including invalid flags, can produce plain text before
`sq` selects the error format.

To see the schema for a command's successful output, use the command's own
`--jsonschema` flag. See [`sq help`](/docs/cmd/help) for discovery.

## Reference

{{< readfile file="jsonschema-error.help.txt" code="true" lang="text" >}}
