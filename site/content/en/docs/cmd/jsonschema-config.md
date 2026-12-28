---
title: "sq jsonschema config"
description: "Print the JSON Schema for sq.yml and sq config edit"
group: misc
draft: false
images: []
menu:
  docs:
    parent: "cmd"
toc: true
url: /docs/cmd/jsonschema-config
---

`sq jsonschema config` prints the [JSON Schema](/docs/jsonschema) for [`sq.yml`](/docs/config).
A YAML editor can use it to suggest option names, show help as you type and flag mistakes before
you save. The command works offline, even if `sq` can't load your configuration.

## Editor support

`sq` adds a `# $schema:` comment to `sq.yml` when it saves the file. It also adds the comment
to both kinds of temporary file opened by [`sq config edit`](/docs/cmd/config-edit), including
with `-v`. The comment selects the part of the schema that matches the file.

Editors such as VS Code with the YAML extension use the YAML language server. It recognizes
`# $schema:` comments from [version 1.22.0][yaml-ls] onward.

[yaml-ls]: https://github.com/redhat-developer/yaml-language-server/blob/main/CHANGELOG.md#1220

| What you open           | What you edit           | Schema target                       |
| ----------------------- | ----------------------- | ----------------------------------- |
| `sq.yml`                | The whole configuration | `config.schema.json`                |
| `sq config edit`        | Base options            | `config.schema.json#/$defs/Options` |
| `sq config edit @sales` | One source              | `config.schema.json#/$defs/Source`  |

For example, in `sq config edit @sales`, a CSV source could look like this.

```yaml
# $schema: https://sq.io/jsonschema/latest/config.schema.json#/$defs/Source
handle: "@sales"
driver: csv
location: /data/sales.csv
options:
  driver.csv.empty-as-null: true
```

If you change `driver` to `mysql`, your editor can flag `driver.csv.empty-as-null`.
CSV and TSV share the CSV settings. User-defined drivers can use the common source options.
The base options can include defaults for several drivers.

The schema checks option names, types and some allowed values. It can't check that a path
exists, resolve a secret placeholder or connect to a source. `sq` can load older files or keep a
misplaced setting for you to correct even when your editor reports it. A normal save drops
unregistered options.

Leave `config.version` to `sq`. It tracks [configuration upgrades](/docs/config#upgrades)
independently of the JSON Schema revision.

## Choosing a revision

The example uses `latest`. The comment that `sq` writes pins the revision shipped with your
installation. After an upgrade, `sq` refreshes the comment the next time it saves `sq.yml`.
It leaves the file alone if there's nothing else to save. To see your installation's URL, run
the following command.

```shell
$ sq version --json | jq -r '.jsonschema.global.config'
```

## Use the JSON Schema offline {#use-the-schema-offline}

Save a copy beside `sq.yml` in your [configuration directory](/docs/cmd/config-location).

```shell
$ sq jsonschema config -M > config.schema.json
```

To use the local copy while editing `sq.yml`, replace the first line's schema comment.

```yaml
# $schema: ./config.schema.json
```

For a temporary editor file, use an absolute file URL such as
`file:///home/alex/.config/sq/config.schema.json#/$defs/Options`. Keep the fragment for the
document you're editing. `sq` restores its own URL on the next save of `sq.yml` and each time
it opens an editor. Refresh your local copy after upgrading.

## Reference

{{< readfile file="jsonschema-config.help.txt" code="true" lang="text" >}}
