---
title: "sq ping"
description: "Ping data sources"
group: sources
draft: false
images: []
menu:
  docs:
    parent: "cmd"
toc: true
url: /docs/cmd/ping
---

Use `sq ping` to check that `sq` can connect to your data sources. You can name sources and
[groups](/docs/source#groups). By default, it pings the [active source](/docs/source#active-source).

If any of the sources fail, `sq ping` prints the reason, and exits with code `1`:

```shell
$ sq ping sakila
@sakila/my       2ms  fail  ping @sakila/my: dial tcp [::1]:3399: connect: connection refused
@sakila/pg     186ms  pong
```

## Reference

{{< readfile file="ping.help.txt" code="true" lang="text" >}}
