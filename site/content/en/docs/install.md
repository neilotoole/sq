---
title: "Install"
description: "Install sq on macOS, Windows, Linux"
lead: ""
draft: false
images: []
weight: 1020
toc: true
url: /docs/install
---

`sq` can be installed via an install script, via package managers for various platforms, or from source.

## Quick install

Use `install.sh` in most cases other than [Windows](#windows).

```shell
/bin/sh -c "$(curl -fsSL https://sq.io/install.sh)"
```

`install.sh` determines what OS is in use, and installs `sq` with that system's package manager.
Where the `sq` project publishes a package repository for it, `install.sh` adds that repository,
so the package manager keeps `sq` up to date. Otherwise it installs the platform's own `sq`
package, which can lag behind the latest release. On Alpine, it currently installs the release
`.apk`. The following have been tested:

| Package Manager | OS / Distribution                    | Architecture    | Installs                                          |
| --------------- | ------------------------------------ | --------------- | ------------------------------------------------- |
| `apt`           | Debian-based (Ubuntu etc.)           | `arm64` `amd64` | `sq` from the project's apt repository            |
| `yum`           | RPM-based (Rocky Linux, Fedora etc.) | `arm64` `amd64` | `sq` from the project's yum repository            |
| `apk`           | Alpine Linux                         | `arm64` `amd64` | the release `.apk` (rerun `install.sh` to update) |
| `pacman`        | Arch Linux                           | `amd64`         | the AUR `sq-bin` package                          |
| `yay`           | Arch Linux                           | `amd64`         | the AUR `sq-bin` package                          |
| `xbps`          | Void Linux                           | `arm64` `amd64` | Void's `sq` package                               |
| `brew`          | macOS                                | `arm64` `amd64` | Homebrew's `sq` formula                           |
| `brew`          | Linux                                | `arm64` `amd64` | Homebrew's `sq` formula                           |
| `nix`           | Linux with Nix installed             | `arm64` `amd64` | the nixpkgs `sq` package                          |

`sq.io/install.sh` serves the copy of `install.sh` attached to the
[latest release](https://github.com/neilotoole/sq/releases/latest). You can view its source on
[GitHub](https://github.com/neilotoole/sq/blob/master/install.sh).

## Shell completion

The install packages will generally install shell completion. Note that `sq` provides
extensive completion functionality. If installing from
source, it is highly recommended to manually install shell completion. For instructions:

```shell
sq completion --help
```

## Binaries

Pre-built binaries are available from [GitHub releases](https://github.com/neilotoole/sq/releases).

## macOS

```shell
brew install sq
```

{{< alert icon="👉" >}}
`sq` is a [core brew formula](https://formulae.brew.sh/formula/sq#default). The old
`neilotoole/sq` tap is retired. If you installed `sq` from it (`brew install neilotoole/sq/sq`),
the next `brew update` switches that install to the core formula.

Homebrew doesn't build bottles (prebuilt binaries) for Intel Macs, or for macOS 14 Sonoma and
older, so there `brew install sq` builds `sq` from source, along with Homebrew's Go. That takes a
few minutes. To skip the build, download the `macos-arm64` or `macos-amd64` binary from
[GitHub releases](https://github.com/neilotoole/sq/releases).
{{< /alert >}}

## Windows

Requires [scoop](http://scoop.sh).

```shell
scoop install sq
```

{{< alert icon="👉" >}}
`sq` is in Scoop's default
[main bucket](https://github.com/ScoopInstaller/Main/blob/master/bucket/sq.json). The old
`neilotoole/sq` bucket is deprecated and will stop receiving updates. If `scoop list sq` shows
`sq` in the Source column, you installed from the old bucket. Switch to `main`:

```shell
scoop uninstall sq
scoop bucket rm sq
scoop install sq
```

{{< /alert >}}

Scoop doesn't install shell completion. See [`sq completion powershell`](/docs/cmd/completion-powershell)
to set it up. That page also explains why, in PowerShell, you write a handle as `` `@sakila ``
or quote it.

## Linux

Generally you can use `install.sh`.

```shell
/bin/sh -c "$(curl -fsSL https://sq.io/install.sh)"
```

If you need more control over the install,
consult the [install.sh source code](https://raw.githubusercontent.com/neilotoole/sq/master/install.sh).

{{< alert icon="👉" >}}
Debian, Ubuntu and Fedora have their own `sq` package, which is a different program: the
[Sequoia](https://sequoia-pgp.org/) OpenPGP tool. Without the `sq` package repository that
`install.sh` sets up, `apt install sq` or `dnf install sq` installs Sequoia. If Sequoia's `sq` is
already installed, `install.sh` stops with an error rather than replace it.
{{< /alert >}}

## Nix

`sq` is in [nixpkgs](https://search.nixos.org/packages?query=sq). Install it with the command
that manages your Nix profile. If `nix-env -q` says your profile is incompatible with `nix-env`,
it's managed by `nix profile`:

```shell
nix --extra-experimental-features "nix-command flakes" profile install nixpkgs#sq
```

Otherwise, use `nix-env`, which needs a `nixpkgs` channel:

```shell
nix-env -f '<nixpkgs>' -iA sq
```

On a new Nix install with no `nixpkgs` channel, where you haven't installed anything yet, use the
`nix profile` command.

Don't run `nix profile install` on a profile that `nix-env` manages: it converts the profile, and
`nix-env` can't use it after that.

`install.sh` follows the same rule. For a new profile, it uses `nix-env` if a `nixpkgs` channel is
set up, and `nix profile` if not. It only uses Nix if it doesn't find `xbps`, `apt`, `yum`, `apk`,
`pacman` or `brew` first.

nixpkgs packages a new `sq` release some time after it ships, and stable channels such as
`nixos-26.05` stay on older versions, so the version you get depends on your channel.

## Other packages

These packages are maintained by others, not by the `sq` project. They can lag behind the latest
release, and some are built with different features. [Repology](https://repology.org/project/sq/versions)
shows the version each one has.

| Platform      | Package                                                                        | Install                                   |
| ------------- | ------------------------------------------------------------------------------ | ----------------------------------------- |
| macOS         | [MacPorts](https://ports.macports.org/port/sq/)                                | `sudo port install sq`                    |
| FreeBSD       | [`databases/sq`](https://www.freshports.org/databases/sq/)                     | `pkg install sq`                          |
| Alpine Linux  | [community](https://pkgs.alpinelinux.org/packages?name=sq)                     | `apk add sq`                              |
| Void Linux    | [`sq`](https://github.com/void-linux/void-packages/tree/master/srcpkgs/sq)     | `xbps-install sq`                         |
| Chimera Linux | [user repository](https://github.com/chimera-linux/cports/tree/master/user/sq) | `apk add chimera-repo-user && apk add sq` |

## Docker

The [`ghcr.io/neilotoole/sq`](https://github.com/neilotoole/sq/pkgs/container/sq)
image is preloaded with `sq` and a handful of related tools like `jq`. The same
image is published to Docker Hub as
[`neilotoole/sq`](https://hub.docker.com/r/neilotoole/sq). Both are cosign-signed
and carry SLSA build provenance and an SPDX SBOM.

### Local

```shell
# Shell into a one-time container.
$ docker run -it ghcr.io/neilotoole/sq zsh

# Start detached (background) container named "sq-shell".
$ docker run -d --name sq-shell ghcr.io/neilotoole/sq
# Shell into that container.
$ docker exec -it sq-shell zsh
```

### Kubernetes

Running `sq` in a Kubernetes environment is useful for DB migrations,
as well as general data wrangling.

```shell
# Start pod named "sq-shell".
$ kubectl run sq-shell --image ghcr.io/neilotoole/sq
# Shell into the pod.
$ kubectl exec -it sq-shell -- zsh
```

<a id="source"></a>

## Build from source

To build `sq` from a clone, use `make install`. It passes the SQLite build tags and stamps
the binary's version at link time. For a ready-to-run build, use a package manager or a
[release binary](#binaries).

The Go DuckDB driver bundles libraries for macOS and Linux on amd64 and arm64, and for Windows
on amd64. Other targets, including Windows ARM64, need
[explicit DuckDB linking](https://github.com/duckdb/duckdb-go/blob/v2.20001.0/README.md#linking-duckdb).

Requirements:

- [Go](https://go.dev/dl/), at the version named in
  [`go.mod`](https://github.com/neilotoole/sq/blob/master/go.mod) or later.
- CGo enabled (`go env CGO_ENABLED` should print `1`) and a C toolchain.
  - On macOS, install the Xcode Command Line Tools (`xcode-select --install`).
  - On Linux, install `gcc` and the `libstdc++` development files (`build-essential` on Debian
    and Ubuntu). Use glibc compatible with the bundled DuckDB library on both the build and
    runtime systems.
  - On Windows x64, install `mingw-w64-ucrt-x86_64-gcc` and build in the
    [MSYS2 UCRT64 shell](https://www.msys2.org/docs/environments/).
- Git, GNU Make, and standard shell tools such as `grep` and `sed`.
- A full clone, with tags. The build takes its version from the nearest release tag. If no release
  tag is reachable from the checked-out commit, as in a clone made with `--no-tags` or a shallow
  clone that stops before the last release tag, the build reports `v0.0.0-dev`.

```shell
git clone https://github.com/neilotoole/sq && cd sq && make install
```

`make install` installs `sq` into the Go bin dir (`GOBIN`, or `GOPATH/bin`). To build without
installing, use `make build`, which writes the binary to `dist/sq`.

A build from source doesn't install [shell completion](#shell-completion); set it up yourself.

### Why not `go install ...@latest`?

`go install github.com/neilotoole/sq@latest` uses Go's default build settings.

- It skips `sq`'s SQLite build tags. Reading FTS5 tables or running [`sq inspect`](/docs/inspect)
  on a database containing them can fail with `no such module: fts5`. SQLite math functions such as
  `sqrt` are also unavailable.
- `sq version` reports `v0.0.0-dev` and shows an update notice whenever it finds a published version.
- With `CGO_ENABLED=0`, or with no C compiler, it doesn't build at all, because the DuckDB and
  SQLite drivers need CGo.

## Agent Skills

`sq` ships an optional [Agent Skill](https://agentskills.io/) that teaches AI
coding assistants (Claude Code, Cursor, and others that support the format)
how to use an installed `sq` CLI: querying with SLQ or native SQL, `@` handles,
output formats, and more. Once `sq` is on your `PATH`, see
[Agent Skills](/docs/agent-skills) to add the skill to your assistant.

## Upgrade

The `sq version` command reports on whether a new version is available.

```shell
$ sq version
sq v0.32.0    Update available: v0.33.0
```

Note that `sq` is still pre-`v1.0.0`. Occasionally a release introduces a breaking change.

Before upgrading, check the [CHANGELOG](https://github.com/neilotoole/sq/blob/master/CHANGELOG.md)
or the notes for the latest [release](https://github.com/neilotoole/sq/releases).

{{< alert icon="👉" >}}
When a new version changes the config schema, `sq` migrates `sq.yml` automatically
on first run, and first writes a verbatim backup (e.g. `sq.v0.53.0.bak.yml`) to the
[config dir](/docs/config#location). The backup preserves the old config exactly,
including any inline credentials: see [config upgrades](/docs/config#upgrades).
`sq` never removes these backup files; it's up to you to delete them when no
longer needed.
{{< /alert >}}

To upgrade, use the mechanism specific to the package manager for
your system, e.g.:

```shell
brew upgrade sq
```
