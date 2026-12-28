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

`sq jsonschema error` prints the [JSON Schema](/docs/jsonschema) for
[JSON errors](/docs/errors#json-errors). Every command uses the same one. You can read it offline,
even when you have no sources configured.

<span id="handling-errors-in-a-script"></span>

It includes examples, such as a query syntax error with a `parse_error` object that says where the
problem is. To see that example, use [jq](https://jqlang.github.io/jq/):

```shell
$ sq jsonschema error -M | jq '.examples[] | select(.parse_error)'
```

To handle errors in a script, see [Errors](/docs/errors#use-in-a-script). For the JSON Schema of a
successful result, add `--jsonschema` to the command itself. See
[`sq help`](/docs/cmd/help#finding-an-output-schema) to find supported commands.

## Reference

{{< readfile file="jsonschema-error.help.txt" code="true" lang="text" >}}
