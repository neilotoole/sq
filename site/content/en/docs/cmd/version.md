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

`sq version` prints the installed version of `sq`. It can also look up the latest release, and tell
you if there's an [upgrade](/docs/install#upgrade).

## Version check {#update-check}

`sq` doesn't look up its latest release unless you ask it to. To look it up now, use `--check`:

```shell
$ sq version --check
sq v0.57.0    Update available: v0.58.2
```

If you already have the latest release, it says so:

```shell
$ sq version --check
sq v0.58.2    Latest version
```

With `--json`, the release is in `latest_version`, which is `null` without `--check`. If the lookup
fails, the command fails:

```shell
$ sq version --check --json | jq -r .latest_version
v0.58.2
```

In a script, check that `sq` succeeded before you use the result. The exit status of a pipeline is
usually that of its last command, here `jq`:

```shell
if info=$(sq version --check --json); then
  echo "Latest: $(echo "$info" | jq -r .latest_version)"
else
  echo "Version check failed" >&2
fi
```

With `-v`, `sq` also shows how to upgrade for the way you installed it, and whether
[notices](#notices) are on:

```shell
$ sq version --check -v
sq v0.57.0
[...]
Latest version:        v0.58.2 available
Upgrade:               brew upgrade sq
Version notices:       off
[...]
```

The lookup is a single request for the
[`sq` formula in homebrew-core](https://github.com/Homebrew/homebrew-core/blob/main/Formula/s/sq.rb)
on `raw.githubusercontent.com`. The request carries no identifiers, but GitHub sees your IP
address. Homebrew users don't hear about a release before `brew upgrade` can install it. Other
packages, such as those for Nix and the Linux distributions, can take longer to get a new release.
If you upgrade before the formula does, `sq` reports the version you're running as the latest.

### Notices

To have `sq` tell you when there's a new release, turn on the
[`version.notify`](/docs/config#versionnotify) option. It's off by default.

```shell
$ sq config set version.notify true
```

`sq` then looks up the latest release at most once a day, and uses the result from that lookup until
the next one. A failed lookup counts towards the limit, and an upgrade allows one more. `sq` keeps
track of this in its cache directory, so a container that starts with an empty cache checks each
time.

`sq version` and `sq --version` show a new release next to the version:

```shell
$ sq version
sq v0.57.0    Update available: v0.58.2
```

Other commands make the lookup in the background while they run. If there's a new release, `sq`
tells you on `stderr` after the command succeeds:

```text
sq v0.58.2 is available (you have v0.57.0). To upgrade: brew upgrade sq
Check the CHANGELOG first: https://sq.io/changelog. To turn off these notices: sq config set version.notify false
```

You see the notice at most once a day, or sooner when another release comes out. It never changes
the exit code, and never shows after an error. When the lookup is still running as the command
ends, `sq` waits up to 250ms for it.

Even with notices on, `sq` doesn't check:

- in CI;
- in a development build;
- when the output is piped or redirected, as in `sq version | awk '{print $2}'`. For commands other
  than `sq version`, that includes `stderr` and `--output`;
- for `sq version` with `--json` or `--yaml`;
- during shell completion;
- for the `help`, `man`, `skill`, `explore`, `cache` and `config` commands.

On macOS and Linux, commands in a shell script normally don't check either, apart from
`sq version`. Nor, usually, does a command that another program starts, such as `xargs`, or that you
pipe data into. `sq` can't always tell that it's in a script: for example, it checks if the script
runs it with `exec`, or if you `source` the script. On Windows, a command in a script checks if its
output goes to a terminal.

If notices are on but `sq version` can't check, `sq version -v` shows the reason, such as
`off (CI)`.

## JSON Schema revision

Use `sq version -v` to find the **JSON Schema revision** and **JSON Schema catalog**
for your installation. The revision identifies the whole collection of JSON Schemas.
The catalog lists the ones in that revision and their URLs.

For example, `sq` v0.57.0 introduced `rev1`. Published revisions are immutable, and
several releases of `sq` can share a revision. Use the revision reported by your
installed copy of `sq` when choosing JSON Schemas for a script.

```shell
$ sq version --json | jq '.jsonschema'
```

The `revision` and `catalog` fields identify the collection. The `global` object
contains URLs for [`sq.yml`](/docs/cmd/jsonschema-config),
[JSON errors](/docs/cmd/jsonschema-error) and [YAML theme files](/docs/cmd/jsonschema-theme).
Use [`sq help --json`](/docs/cmd/help#finding-an-output-schema) to find a particular
command's JSON Schema, or `sq version --jsonschema` to print the
{{< jsonschema "version/version" >}} for `sq version --json` itself.

## Reference

{{< readfile file="version.help.txt" code="true" lang="text" >}}
