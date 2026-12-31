---
title: "Install"
description: "Install sq on macOS, Linux, Windows or Docker"
lead: ""
draft: false
images: []
weight: 1020
toc: true
url: /docs/install
sidebar_skip: true
docs_navigation: true
card_list: false
---

Choose your platform. If it isn't listed, see [other ways to install](#other-ways-to-install).

## macOS

Use [Homebrew](https://brew.sh):

```shell
$ brew install sq
```

## Linux

On Ubuntu, Debian, Fedora, Rocky Linux and similar:

```shell
$ sudo /bin/sh -c "$(curl -fsSL https://sq.io/install.sh)"
```

On Arch Linux, run it without `sudo`:

```shell
$ /bin/sh -c "$(curl -fsSL https://sq.io/install.sh)"
```

On Alpine Linux, run these as root. The first command installs `curl`, which Alpine doesn't include:

```shell
$ apk add curl
$ /bin/sh -c "$(curl -fsSL https://sq.io/install.sh)"
```

The script installs `sq` with your system's package manager. For details, see
[install script](/docs/install/other#install-script).

{{< alert icon="👉" >}}
Use the script, not `apt install sq` or `dnf install sq` on its own. Ubuntu, Debian and Fedora have a
[different program](/docs/install/other#sequoia) with the same name. On Ubuntu and Debian, our package
is called `sqio`. The command is still `sq`.
{{< /alert >}}

## Windows

Use [Scoop](https://scoop.sh):

```shell
$ scoop install sq
```

Then see [PowerShell setup](/docs/cmd/completion-powershell) for shell completion, and for how to
type names that start with `@`.

## Docker

This opens a shell with `sq` and tools such as `jq`:

```shell
$ docker run -it --rm ghcr.io/neilotoole/sq zsh
```

There's also a larger image with database clients. See
[Docker and Kubernetes](/docs/install/other#docker).

## Check that it works

```shell
$ sq version
sq v0.59.0
```

Next, follow the [tutorial](/docs/tutorial). If you use an AI coding assistant, you can also
[teach it to use `sq`](/docs/agent-skills).

## Shell completion

Press `TAB` to complete commands, flags, handles and table names. Most packages set this up for you.
If nothing happens, follow the steps for [bash](/docs/cmd/completion-bash),
[zsh](/docs/cmd/completion-zsh), [fish](/docs/cmd/completion-fish) or
[PowerShell](/docs/cmd/completion-powershell).

## Upgrade

In a terminal, `sq version` tells you when there's a new version:

```shell
$ sq version
sq v0.58.2    Update available: v0.59.0
```

It checks at most once a day, and never when its output is piped. Other commands that you run in a
terminal tell you too, with a [notice](/docs/cmd/version#notices) after they finish. Some installs,
such as Docker and Nix, never check. Use `sq version --check` to look up the latest release now. See
[update check](/docs/cmd/version#update-check) to turn it off.

Before you upgrade, check the [CHANGELOG](https://github.com/neilotoole/sq/blob/master/CHANGELOG.md)
for breaking changes, which are marked with ☢️. Then use the command for your platform:

| Platform            | Command                                                                          |
| ------------------- | -------------------------------------------------------------------------------- |
| macOS               | `brew upgrade sq`                                                                |
| Ubuntu, Debian      | `sudo apt update && sudo apt install --only-upgrade sqio`                        |
| Fedora, Rocky Linux | `sudo dnf upgrade sq`                                                            |
| Alpine, Arch Linux  | Run the install command again                                                    |
| Windows             | `scoop update sq`, or as administrator, `scoop update sq --global`               |
| Docker              | `docker pull ghcr.io/neilotoole/sq`, or `docker pull ghcr.io/neilotoole/sq:full` |

The Linux commands are for `sq` installed with the install command. Otherwise:

- If you downloaded a binary, `.deb`, `.rpm` or `.apk` yourself, download the
  [latest release](https://github.com/neilotoole/sq/releases/latest).
- If you installed `sq` from [another package source](/docs/install/other#other-packages), such as
  Alpine's, Void's or MacPorts', upgrade it with that package manager. It can lag behind the latest
  release.

On Ubuntu and Debian, run the install command again, instead of the `apt` command, in these cases:

- You last ran the install command before `sq` v0.62.0, when the package
  [was renamed](/docs/install/other#sqio) from `sq` to `sqio`.
- The `apt` repository from the install command is missing or disabled, for example after you upgrade
  Ubuntu to a new release.

<a id="binaries"></a>
<a id="nix"></a>
<a id="other-packages"></a>
<a id="kubernetes"></a>
<a id="source"></a>
<a id="build-from-source"></a>

## Other ways to install

These are on a [separate page](/docs/install/other):

- [Download a binary](/docs/install/other#binaries)
- [Nix](/docs/install/other#nix)
- [MacPorts, FreeBSD, Alpine, Void and Chimera](/docs/install/other#other-packages)
- [Docker variants and Kubernetes](/docs/install/other#docker)
- [Build from source](/docs/install/other#source)
