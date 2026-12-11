---
title: Inspect database properties output
linkTitle: Database properties output
description: The fields of sq inspect --dbprops output
lead: ""
draft: false
images: []
weight: 1040
toc: true
url: /docs/inspect/dbprops
---

[`sq inspect @source --dbprops`](/docs/inspect#database-properties) prints the properties of a
source's database, such as its settings. This page describes that output.

The examples use the `--yaml` format. The `--json` format has the same keys and values.

## Example

Here are the first few properties of the Postgres
[Sakila](https://github.com/neilotoole/sq/blob/master/docs/SAKILA.md) database:

```shell
$ sq inspect @sakila_pg --dbprops --yaml
```

<!-- dprint-ignore -->
```yaml
DateStyle: ISO, MDY
IntervalStyle: postgres
TimeZone: UTC
allow_alter_system: true
allow_in_place_tablespaces: false
allow_system_table_mods: false
# ...
```

## Properties

The output is a single map of property names to values, not a list. There are no fixed fields:
which properties appear, and what they're called, depends on the driver. Values are strings,
numbers, booleans, lists or null.

The same map appears as the [`db_properties`](/docs/inspect/source#source-db_properties) field of
`sq inspect @source --verbose`.
