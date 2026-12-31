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

## Update check

In a terminal, `sq version` looks up the latest release at most once a day, and reports the
result from that lookup until the next one. A failed lookup counts towards the limit, and an
upgrade allows one more. The lookup is a single request for the
[`sq` formula in homebrew-core](https://github.com/Homebrew/homebrew-core/blob/main/Formula/s/sq.rb)
on `raw.githubusercontent.com`. The request carries no identifiers, but GitHub sees your IP
address. Homebrew users don't hear about a release before `brew upgrade` can install it.

`sq version` doesn't make a request when:

- its output is piped or redirected, as in `sq version | awk '{print $2}'`;
- it runs in CI;
- you use `--json` or `--yaml`, in which case `latest_version` is `null`;
- the update check is off.

The update check is always off in development builds, Nix installs, Linux containers run by Docker
or Podman, and builds from source that don't turn it on, such as Void Linux's package. It's on by
default in Homebrew installs and the `sq` release builds, which include the project's apt and yum
repositories. See [packaging `sq`](/docs/install/other#packaging).

`sq --version` works the same way. Other commands check too, and show a [notice](#notices) when
there's a new release.

To look up the latest release now, use `--check`. It works even when the update check is off.
If the lookup fails, the command fails:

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
  echo "Update check failed" >&2
fi
```

To turn off the update check, set the `SQ_NO_UPDATE_CHECK` envar to any non-empty value, or set the
[`update.check`](/docs/config#updatecheck) option:

```shell
$ sq config set update.check false
```

`sq version -v` shows whether the update check is on, and why not if it's off. When a new release
is available, it also shows how to upgrade for the way you installed `sq`:

```shell
$ sq version -v
sq v0.57.0
[...]
Latest version:        v0.58.2 available
Upgrade:               brew upgrade sq
Update check:          on
[...]
```

If you upgrade before the formula does, `sq` reports the version you're running as the latest.

### Notices

When the update check is on and you run other commands in a terminal, `sq` makes the same lookup
in the background while the command runs, within the same daily limit. If there's a new release,
`sq` tells you on stderr after the command succeeds:

```text
sq v0.58.2 is available (you have v0.57.0). To upgrade: brew upgrade sq
Check the CHANGELOG first: https://sq.io/changelog. To turn off these notices: SQ_NO_UPDATE_CHECK=1
```

You see the notice at most once a day, or sooner when another release comes out. It never changes
the exit code, and never shows after an error. When the lookup is still running as the command
ends, `sq` waits up to 250ms for it.

These commands only check when both stdout and stderr go to a terminal. They don't check when either
is piped or redirected, with `--output`, in CI, or during shell completion. The `help`, `man`,
`skill`, `explore`, `cache` and `config` commands never check, and `sq version` shows a new release
in its own output instead.

A shell script that you run in a terminal can check too, and the notice then appears in the script's
output. To prevent that, turn off the check in the script:

```shell
export SQ_NO_UPDATE_CHECK=1
```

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
