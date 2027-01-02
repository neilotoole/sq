---
title: "Other ways to install"
description: "Install sq from a binary, Nix, other packages or source, and details of the install script and Docker images"
lead: ""
draft: false
images: []
weight: 1025
toc: true
url: /docs/install/other
# Install links to this page. It isn't in the sidebar, or in the previous and next links.
docs_navigation: false
---

On macOS, Windows and the most common Linux distributions, use the commands on the
[install page](/docs/install). This page covers everything else.

## Download a binary {#binaries}

Each [release](https://github.com/neilotoole/sq/releases/latest) has binaries for macOS, Linux and
Windows. Download the one for your system, and put `sq` in a directory on your `PATH`.

Starting with v0.61.0, the macOS binaries are signed with an Apple Developer ID and notarized by
Apple. If you download an older one with a browser, macOS may block it, with a warning that Apple
can't check it. To allow it, run this in the directory that contains `sq`:

```shell
$ xattr -d com.apple.quarantine sq
```

This doesn't affect `sq` installed with Homebrew.

## Nix

`sq` is in [nixpkgs](https://search.nixos.org/packages?query=sq). Use whichever command you use for
your other Nix packages. With `nix profile`:

```shell
$ nix profile install nixpkgs#sq
```

With `nix-env`:

```shell
$ nix-env -f '<nixpkgs>' -iA sq
```

If you're not sure, run the [install script](#install-script) instead. The nixpkgs version can lag
behind the latest release.

## Other packages

These packages are maintained by others, not by the `sq` project. Some are many releases behind, or
are built with different features. Before you install one, check its version on
[Repology](https://repology.org/project/sq/versions).

| Platform      | Package                                                                        | Install                                   |
| ------------- | ------------------------------------------------------------------------------ | ----------------------------------------- |
| macOS         | [MacPorts](https://ports.macports.org/port/sq/)                                | `sudo port install sq`                    |
| FreeBSD       | [`databases/sq`](https://www.freshports.org/databases/sq/)                     | `pkg install sq`                          |
| Alpine Linux  | [community](https://pkgs.alpinelinux.org/packages?name=sq)                     | `apk add sq`                              |
| Void Linux    | [`sq`](https://github.com/void-linux/void-packages/tree/master/srcpkgs/sq)     | `xbps-install sq`                         |
| Chimera Linux | [user repository](https://github.com/chimera-linux/cports/tree/master/user/sq) | `apk add chimera-repo-user && apk add sq` |

## Docker and Kubernetes {#docker}

The `sq` image is published to
[`ghcr.io/neilotoole/sq`](https://github.com/neilotoole/sq/pkgs/container/sq), and to Docker Hub as
[`neilotoole/sq`](https://hub.docker.com/r/neilotoole/sq). It comes in two variants:

| Tag                | Includes                                                             |
| ------------------ | -------------------------------------------------------------------- |
| `latest` (default) | `sq`, and tools such as `jq`, `yq` and `sqlite3`                     |
| `full`             | Everything in `latest`, plus Vim and database clients such as `psql` |

Before `v0.58.1`, the default image included the tools that are now only in `full`.

For a particular release, use its version as the tag, such as `v0.59.0`. For the full variant,
append `-full`, as in `v0.59.0-full`.

To keep a container running in the background, and open a shell in it when you need one:

```shell
$ docker run -d --name sq-shell ghcr.io/neilotoole/sq
$ docker exec -it sq-shell zsh
```

To do the same in Kubernetes, for example to work with a database inside the cluster:

```shell
$ kubectl run sq-shell --image ghcr.io/neilotoole/sq
$ kubectl exec -it sq-shell -- zsh
```

Both variants are signed with cosign, and have SLSA build provenance and an SPDX SBOM for each
architecture.

## Build from source {#source}

Install Go, Git, GNU Make, and a C toolchain with CGo enabled. See the
[build prerequisites](https://github.com/neilotoole/sq/blob/master/docs/DEVELOPER.md#build-prerequisites)
for platform setup.

```shell
$ git clone https://github.com/neilotoole/sq && cd sq && make install
```

`make install` puts `sq` in the Go bin directory (`GOBIN` or `GOPATH/bin`). To build without
installing, use `make build`, which writes `dist/sq`.

Don't use `go install github.com/neilotoole/sq@latest`. It leaves out the SQLite build tags that
enable FTS5 and math functions such as `sqrt`, and the resulting binary reports its version as
`v0.0.0-dev`.

## Install script

`install.sh` detects your OS and installs `sq` with its package manager:

- If the `sq` project has a package repository for your system, `install.sh` adds it, so that the
  package manager keeps `sq` up to date.
- Otherwise, it installs the platform's own `sq` package, which can lag behind the latest release.
- On Alpine, it currently installs the release `.apk`.

It supports these package managers:

| Package Manager | OS / Distribution                    | Architecture    | Installs                                          |
| --------------- | ------------------------------------ | --------------- | ------------------------------------------------- |
| `apt`           | Debian-based (Ubuntu etc.)           | `arm64` `amd64` | `sqio` from the project's apt repository          |
| `yum`           | RPM-based (Rocky Linux, Fedora etc.) | `arm64` `amd64` | `sq` from the project's yum repository            |
| `apk`           | Alpine Linux                         | `arm64` `amd64` | the release `.apk` (rerun `install.sh` to update) |
| `pacman`        | Arch Linux                           | `arm64` `amd64` | the AUR `sq-bin` package                          |
| `yay`           | Arch Linux                           | `arm64` `amd64` | the AUR `sq-bin` package                          |
| `paru`          | Arch Linux                           | `arm64` `amd64` | the AUR `sq-bin` package                          |
| `xbps`          | Void Linux                           | `arm64` `amd64` | Void's `sq` package                               |
| `brew`          | macOS                                | `arm64` `amd64` | Homebrew's `sq` formula                           |
| `brew`          | Linux                                | `arm64` `amd64` | Homebrew's `sq` formula                           |
| `nix`           | Linux with Nix installed             | `arm64` `amd64` | the nixpkgs `sq` package                          |

### Package repositories {#repos}

For `apt` and `yum`, `install.sh` uses the `sq` project's own repositories:

| Package Manager | Repository               | Config files                                                                                                                   |
| --------------- | ------------------------ | ------------------------------------------------------------------------------------------------------------------------------ |
| `apt`           | `https://pkg.sq.io/apt/` | `/etc/apt/sources.list.d/sq.list`, `/etc/apt/preferences.d/sq`, `/etc/apt/preferences.d/sqio` and `/usr/share/keyrings/sq.gpg` |
| `yum`           | `https://pkg.sq.io/yum/` | `/etc/yum.repos.d/sq.repo`                                                                                                     |

Before v0.62.0, `install.sh` used `apt.fury.io` and `yum.fury.io`. Those addresses still work, so
you don't need to do anything. To switch to the new one, run the [install command](/docs/install)
again.

If your network only allows approved hosts, allow `pkg.sq.io`. For `apt`, also allow
`gemfury.s3-accelerate.dualstack.amazonaws.com`, which the `.deb` files come from. Keep the
`fury.io` address for machines that still use it.

### Uninstall

Removing the package leaves the repository's config files. On Ubuntu and Debian, this removes both:

```shell
$ sudo apt remove sqio
$ sudo rm -f /etc/apt/sources.list.d/sq.list /etc/apt/preferences.d/sq /etc/apt/preferences.d/sqio
$ sudo rm -f /etc/apt/sources.list.d/sq.sources /etc/apt/sources.list.d/sq.list.bak
$ sudo rm -f /usr/share/keyrings/sq.gpg
```

You only have `sq.sources` and `sq.list.bak` if you ran `apt modernize-sources`. If you added other
repositories to `sq.sources`, don't remove the file, only the entry for `pkg.sq.io` or
`apt.fury.io`.

If you last ran the install command before v0.63.0, the package may still be called `sq`.

On Fedora, Rocky Linux and similar:

```shell
$ sudo dnf remove sq
$ sudo rm -f /etc/yum.repos.d/sq.repo
```

### Source

`sq.io/install.sh` serves the copy of `install.sh` attached to the
[latest release](https://github.com/neilotoole/sq/releases/latest). You can view its source on
[GitHub](https://github.com/neilotoole/sq/blob/master/install.sh).

## Other programs named `sq` {#sequoia}

Two other programs install a command called `sq`: [Sequoia](https://sequoia-pgp.org/), an OpenPGP
tool, and [Squirrel](http://www.squirrel-lang.org/), a programming language. To check which one you
have, run `sq version`. This project's `sq` prints its version, such as `sq v0.59.0`. Sequoia also
mentions `sequoia-openpgp`, and Squirrel prints an error. So do older versions of Sequoia, but
`sq --version` works there.

If one of them is already installed, neither `install.sh` nor Homebrew replaces it. They stop with
an error instead. To switch to this project's `sq`, remove the other program, then run the
[install command](/docs/install) again:

| Platform       | Remove the other `sq`                                          |
| -------------- | -------------------------------------------------------------- |
| Homebrew       | `brew unlink sequoia-sq`, or `brew unlink squirrel-lang`       |
| Debian, Ubuntu | `sudo apt remove sq`                                           |
| Fedora         | `sudo dnf remove sequoia-sq`, or `sudo dnf remove squirrel`    |
| Alpine         | `apk del sequoia-sq`, or `apk del sq sequoia-sq` if that fails |

To keep both, [download a binary](#binaries) of this project's `sq`, and give it a different name.

## The `sqio` package on Debian and Ubuntu {#sqio}

Starting with v0.63.0, this project's `.deb` package is called `sqio` instead of `sq`. Only the name
of the package is different. The command is still `sq`, your config and data sources don't change,
and the packages for other systems are still called `sq`.

We renamed it because Debian and Ubuntu have their own package called `sq`: an encryption tool that
has nothing to do with this project. It's part of [Sequoia PGP](https://sequoia-pgp.org/), which is
also unrelated to the macOS version called Sequoia. `apt` couldn't tell the two `sq` packages apart,
and an upgrade could replace ours with theirs.

If you installed `sq` with the [install script](#install-script), switch to `sqio` in two steps.
Your config and data sources stay as they are:

1. Remove the old package:

   ```shell
   $ sudo apt remove sq
   ```

2. Run the install command again:

   ```shell
   $ sudo /bin/sh -c "$(curl -fsSL https://sq.io/install.sh)"
   ```

If you skip the first step, the install script leaves your `sq` as it is, prints these steps, and
exits with an error.

After you switch, use the name `sqio` with `apt`. Because both packages have a command called `sq`,
you can't have both: `apt install sq` removes `sqio`, and installs the encryption tool, if your
system's repositories have it. To use both programs, see [other programs named `sq`](#sequoia).

Switch before you upgrade Debian or Ubuntu to a new release. That usually turns off other
repositories, including ours. If you last ran the install command before v0.58.0, the upgrade can
then replace our package with the encryption tool, even if `apt upgrade` already installed `sqio`.

`sudo apt update && sudo apt upgrade` also installs `sqio`, but `apt-get upgrade` doesn't. You then
have an empty package called `sq` as well, so upgrading `sq` no longer updates the command. Upgrade
`sqio` instead. To get rid of the empty package, follow both steps above. After only the first, `sq`
still works, but `apt autoremove` would remove it. If `apt upgrade` was interrupted and `sq` is
gone, run `sudo apt --fix-broken install`.

If you downloaded the `.deb`, install the new one, which replaces the old one:

```shell
$ sudo apt install ./sqio_0.63.0_linux_amd64.deb
```

If you have the encryption tool, `apt` asks before it removes it. Don't use `dpkg -i`, which can
replace that tool without asking, or refuse to replace the old `sq`.

### Older versions

Before v0.63.0, the `.deb` was called `sq`, so on Debian 13, Ubuntu 26.04 and later, `apt upgrade`
can replace it with Sequoia. If you need an older version, put the package on hold after you install
it:

```shell
$ sudo apt install ./sq_0.62.0_linux_amd64.deb
$ sudo apt-mark hold sq
```

If you install another version with `dpkg -i`, put it on hold again, because that removes the hold.

The same goes for an older version from our `apt` repository, where it still has the old name:

```shell
$ sudo apt install sq=0.62.0
$ sudo apt-mark hold sq
```

To switch to `sqio` later, remove the hold first:

```shell
$ sudo apt-mark unhold sq
```

## Homebrew and Scoop notes

### Homebrew builds from source on some Macs

Homebrew doesn't have prebuilt `sq` binaries for Intel Macs, or for macOS 14 Sonoma and older. There,
`brew install sq` builds `sq` from source, which takes a few minutes. To skip the build,
[download a binary](#binaries).

### Switch from the old Homebrew tap

The old `neilotoole/sq` tap is retired. If you installed `sq` from it, the next `brew update`
switches you to Homebrew's own `sq` formula.

### Switch from the old Scoop bucket

The old `neilotoole/sq` bucket is deprecated and will stop receiving updates. If `scoop list sq`
shows `sq` in the Source column, switch to Scoop's main bucket:

```shell
$ scoop uninstall sq
$ scoop bucket rm sq
$ scoop install sq
```

## Packaging `sq` {#packaging}

`sq` doesn't [look up its latest release](/docs/cmd/version#update-check) unless the user asks it to,
so a distribution package doesn't need a patch or a build flag to stop it.

The build must set `buildinfo.Version` to the release version, such as `v0.59.0`. Otherwise `sq`
treats it as a development build, which never shows [notices](/docs/cmd/version#notices) about new
releases. Use this ldflag:

```shell
-X github.com/neilotoole/sq/cli/buildinfo.Version=v0.59.0
```
