# Developing `sq`

This guide covers building, testing and developing `sq` locally. You can install the tools
on your machine or use the [dev container](#dev-container).

See the [pull request guidelines](./PULL_REQUESTS.md) before starting work on a PR.
[`CI.md`](./CI.md) describes the checks that run on GitHub.

## Build prerequisites

To build or install `sq` with `make build` or `make install`, you'll need the following tools.

- [Go](https://go.dev/dl/) at the version named in [`go.mod`](../go.mod) or later.
- Git, GNU Make, and standard shell tools such as `grep` and `sed`.
- A C toolchain with CGo enabled (`go env CGO_ENABLED` should print `1`).
  - On macOS, install the Xcode Command Line Tools (`xcode-select --install`).
  - On Linux, install `gcc` and the `libstdc++` development files (`build-essential` on Debian
    and Ubuntu). Use glibc compatible with the bundled DuckDB library on both the build and
    runtime systems.
  - On Windows x64, install `mingw-w64-ucrt-x86_64-gcc` and build in the
    [MSYS2 UCRT64 shell](https://www.msys2.org/docs/environments/).

On macOS, you can install Go and GNU Make with `brew install go make`.

The Go DuckDB driver bundles libraries for macOS and Linux on amd64 and arm64, and for Windows
on amd64. Other targets, including Windows ARM64, need
[explicit DuckDB linking](https://github.com/duckdb/duckdb-go/blob/v2.20001.0/README.md#linking-duckdb).

Clone the repository with its release tags. The Makefile stamps the binary at link time using
the nearest reachable `vX.Y.Z` release tag. If no release tag is reachable, as in a `--no-tags`
clone or a shallow clone that stops before the last release tag, `sq version` reports `v0.0.0-dev`.

## Development tools

For local development, install [Bun](https://bun.sh) before running `make init`.
On macOS, run `brew install oven-sh/bun/bun`. The `make init` target uses Bun to install
`dprint` and `biome` for formatting and linting.

Other tools depend on the task.

- **Linting.** `make lint` and CI use
  [ShellCheck 0.12.0](https://github.com/koalaman/shellcheck/releases/tag/v0.12.0).
  On macOS and Linux, run `make lint-shell` to check just the shell scripts. On the first run,
  [the ShellCheck launcher](../.devcontainer/shellcheck.sh) downloads the release with `curl`,
  verifies its SHA-256, and caches the binary under `cache/shellcheck/`. The dev container
  preinstalls the same release. `make lint` runs the shell script tests only if your branch changes
  something they read, such as a file in `scripts/`. CI always runs them, as does
  `make lint-script-tests`.
- **Code generation.** `make gen` uses Java to run [ANTLR](https://www.antlr.org) and
  regenerate the [SLQ parser](./GRAMMAR.md). On macOS, run `brew install --cask temurin`, or
  `brew install java` and then the `sudo ln -sfn` command from its caveats (`brew info java`).
  The `java` formula is keg-only, so the system `java` command can't find it until you link it.
  On the first run, [`tools/antlr4.sh`](../tools/antlr4.sh) downloads the pinned ANTLR JAR
  with `curl` and caches it under `cache/antlr/`. Every run verifies the JAR's SHA-256 with
  `sha256sum` or `shasum` and downloads it again if it doesn't match.
- **Database integration tests.** To run the `sakiladb/*` containers locally, install
  Docker (for example, [Docker Desktop](https://www.docker.com/products/docker-desktop/))
  and follow the [Sakila setup guide](./SAKILA.md#running-external-engines-locally).
  You can run `make test-short` without Docker.
- **Website.** On Windows, use WSL or the [dev container](#dev-container). Run `make deps`
  in [`site/`](../site/README.md) to install the pinned Hugo and lychee binaries.
  You don't need a Rust toolchain.

## Local development

Use the [`Makefile`](../Makefile) to build and test `sq`. It handles generated code,
CGo build settings and the tools used for formatting and linting. Run `make help`
to list the targets and their descriptions.

```
make init        # one-time clone setup: install deps + activate git hooks
make deps        # install dev deps (bun packages: dprint, biome + Go modules)
make all         # the full local pipeline: gen + fmt + lint + test + build + install
make test        # run all tests (SQL-driver tests need the sakiladb/* Docker images)
make test-short  # run tests with -short (skips long-running / container-backed tests)
make test-race   # run tests with -short under the race detector (slower; needs cgo)
make fuzz        # run each libsq fuzz target for FUZZTIME (default 1m); see CI.md#fuzzing
make gen         # code generation (go generate + betteralign on generated code)
make fmt         # format the repo: Go imports (goimports-reviser) + dprint for the rest
make fmt-check   # dprint check, read-only (does not modify files)
make lint        # golangci-lint + shellcheck + dprint check + biome (site JS)
make lint-shell  # shell scripts only, using the same version and file list as CI
make lint-script-tests # all the shell script tests, changed or not
make build       # build the sq binary to dist/sq
make install     # build + install sq into the Go bin dir
```

### The inner loop

1. `make init` once after cloning: installs dependencies and activates the
   repo git hooks (`.githooks`).
2. Edit code. If you touch generated inputs (the [SLQ grammar](./GRAMMAR.md),
   anything under `go generate`), run `make gen`.
3. `make fmt` before committing. A **`pre-commit` hook** (activated by
   `make init`) runs `dprint check` on staged files, so a formatting slip is
   caught locally instead of failing the **Format** CI job. Bypass for one
   commit with `git commit --no-verify`.
4. `make test-short` for the fast pass; `make test` for the full suite
   (needs Docker for the `sakiladb/*` images used by SQL-driver integration
   tests). If you touched code that runs concurrently, also run `make test-race`.
   CI runs it on master merges and nightly, not on PRs (see [`CI.md`](./CI.md#main-pipeline)).
5. To run the full local pipeline, use `make all`. It generates code, formats, lints,
   tests, builds and installs `sq`. Before opening a PR, follow the
   [testing guidelines](./PULL_REQUESTS.md#tests) and report what you ran.

Mark long-running tests with [`tu.SkipShort`](../testh/tu/skip.go) so they stay out of the dev loop
(`-short`) but still run in the nightly and release suites (see [`CI.md`](./CI.md)).

### Debugging

`make build` leaves out DWARF debug info, so that `dist/sq` links faster. Stack traces still work,
but a debugger can't set breakpoints in that binary. Run `dlv debug`, use your IDE's debug
configuration, or build with plain `go build`, all of which include it.

### Working in many worktrees

Unless a build uses `-trimpath`, Go's build cache key includes each package's directory. So each
git worktree compiles and caches its own copy of `sq`'s packages, and with many worktrees (one per
coding agent, say) the cache at `$(go env GOCACHE)` can grow to hundreds of GB. Go only evicts
entries after 5 days without use.

To share cache entries across worktrees, check `go env GOFLAGS`. If it's empty, run
`go env -w GOFLAGS=-trimpath`. If `GOFLAGS` is already set, add `-trimpath` where you set it and
keep the existing flags. A nonempty shell export takes precedence over the value saved by
`go env -w`.

Stack traces, log source locations and testify error traces then show module paths such as
`github.com/neilotoole/sq/cli/run.go` instead of absolute paths. Debuggers can't match breakpoints,
which IDEs set by absolute path, to a `-trimpath` binary, so turn it off for debug builds. An empty
`GOFLAGS` doesn't override `go env -w`; pass `-trimpath=false` instead:

- **Delve:** `dlv debug --build-flags=-trimpath=false` (the same for `dlv test`).
- **VS Code:** add `-trimpath=false` to `buildFlags` in `launch.json`. For **Debug Test** and Test
  Explorer, add it to `go.testFlags` in `settings.json`, before any `-args` entry. If you're setting
  `go.testFlags` for the first time, include any flags you already set in `go.buildFlags`.
- **GoLand:** add `-trimpath=false` to **Go tool arguments** in the run configuration, or in the Go
  Build and Go Test configuration templates so that new configurations get it.

### Agent skill

Edit the end-user skill in [`plugins/sq/skills/sq/`](../plugins/sq/skills/sq/).
[`plugins/embed.go`](../plugins/embed.go) embeds that directory directly, keeping the Go source
outside the plugin that Claude Code and Codex install. The release archives and Linux packages
also ship the files for manual installation.

Run `make build` and `dist/sq skill ls -v` to check the topics and embedded files. Run
`go test -short ./cli -run '^TestCmdSkill'` to exercise installation in temporary directories.
For manual installer tests, use a scratch working directory and home. Set `HOME`,
`CLAUDE_CONFIG_DIR` and `CODEX_HOME` to paths there, plus `USERPROFILE` on Windows. Other
installers can write lock files under your home even with an explicit destination.

### JSON Schemas

After `make build`, run `dist/sq help inspect -jM` to see the available modes, then
`dist/sq inspect .actor --jsonschema` to preview the table schema. The preview uses the
types and comments compiled into the binary. You can also print the global schemas offline.

| Command                     | What it describes                                 |
| --------------------------- | ------------------------------------------------- |
| `dist/sq jsonschema config` | `sq.yml` and the files opened by `sq config edit` |
| `dist/sq jsonschema error`  | Structured errors on stderr                       |
| `dist/sq jsonschema theme`  | YAML color themes                                 |

Run `make jsonschemer` to build the standalone tool at `dist/jsonschemer`.
Run `make jsonschema` after changes to command output, structured errors, the `sq.yml` layout,
the option registry, driver option tags, theme elements or Go comments used in schemas.
This also runs as part of `make gen`. Check the result with `make jsonschema-check`.
Use `make jsonschema-lint` for schema lint and `make jsonschema-test` for both validators.
Use `make jsonschemer-test` and `make jsonschemer-lint` for the separate tool module.
See [JSON Schemas](JSONSCHEMA.md) for the acceptance tests and revision lifecycle.

### Checking `sq` on other platforms

[`scripts/compat/`](../scripts/compat/README.md) has manual scripts for checking a built `sq`
somewhere CI can't: an older macOS (in a VM), or a package manager's build of `sq`. They run CLI
feature checks against a binary, and can bundle the cgo-heavy Go test binaries to run on a machine
with no Go toolchain.

### Website (sq.io) local dev

The website under [`site/`](../site) builds [sq.io](https://sq.io). It has its own Bun/Hugo tooling
and `Makefile`. `make site-local` (from the repo root) delegates to it; for the
full set of site commands (dev server, link checking, Netlify validation) see
[`site/README.md`](../site/README.md) and [`site/AGENTS.md`](../site/AGENTS.md).

### Models

The tools under [`tools/ml`](../tools/ml) train and evaluate the models that are part of `sq`. They have
their own Go module, Python packages and `Makefile`, and building or testing `sq` needs none of them.
Run their commands from that directory: `make check` shows whether you have what they need, and
`make help` lists the rest. `make ml` (from the repo root) prints the same list. See
[`tools/ml/README.md`](../tools/ml/README.md), or start with the
[tutorial](../tools/ml/TUTORIAL.md).

## Dev container

The [dev container](https://containers.dev) in [`.devcontainer/`](../.devcontainer)
includes the [build prerequisites](#build-prerequisites) and
[development tools](#development-tools) except Docker.
It is a Debian image with Go, gcc (for
cgo), Java (for ANTLR), bun, and various libraries and utilities such as shellcheck and jq. The
container runs `make init` when it's created, so the inner loop above works as is. Start it from
any of these:

- **Command line.** Install the [Dev Container CLI](https://github.com/devcontainers/cli)
  (`brew install devcontainer`, or `npm install -g @devcontainers/cli`), then use the `make`
  targets from the repo root:

  | Target                      | Runs                                                                          |
  | --------------------------- | ----------------------------------------------------------------------------- |
  | `make devcontainer-up`      | `devcontainer up --mount-git-worktree-common-dir`                             |
  | `make devcontainer-shell`   | `devcontainer exec bash`                                                      |
  | `make devcontainer-rebuild` | `devcontainer up --mount-git-worktree-common-dir --remove-existing-container` |
  | `make devcontainer-down`    | `docker rm -f $(docker ps -aq --filter label=devcontainer.local_folder=$PWD)` |

  `devcontainer-up` reuses the existing container. `devcontainer-rebuild` replaces it, which you
  need after changing `.devcontainer/` (the cache volumes survive both rebuild and down). The CLI
  has no `down` command, so `devcontainer-down` removes the container by the label the CLI puts on
  it. To run a single command in the container:

  ```bash
  devcontainer exec make test-short
  ```

- **GoLand** (or IntelliJ IDEA with the Go plugin). Open `.devcontainer/devcontainer.json`,
  click the container icon in the gutter, and choose **Create Dev Container and Mount Sources**.
  The IDE backend runs inside the container.
- **VS Code.** With the
  [Dev Containers](https://marketplace.visualstudio.com/items?itemName=ms-vscode-remote.remote-containers)
  extension installed, run **Dev Containers: Reopen in Container** from the Command Palette.
- **GitHub Codespaces.** On the repo page choose **Code → Codespaces → Create codespace**, or
  run `gh codespace create -R neilotoole/sq`. Nothing to install locally, and no Docker needed.

The first three need Docker on your machine and bind-mount your clone into the container.

> [!TIP]
> After an interactive `docker exec` (such as `devcontainer exec bash`) or a failed command, the
> Docker CLI prints "What's next" hints suggesting Docker Debug or Gordon, Docker's AI agent. The
> `make devcontainer-*` targets turn them off. To turn them off for every Docker command, set
> `DOCKER_CLI_HINTS=false` in your shell profile, or in Docker Desktop clear **Settings → General
> → Show CLI Hints**.

Things to know:

- **Go version.** The image sets `GOTOOLCHAIN=auto`, so the `go` command downloads the version
  that [`go.mod`](../go.mod) names if the image's Go is older.
- **Caches.** The Go build and module caches, golangci-lint's cache and DuckDB's extension
  downloads live on named Docker volumes, so rebuilding the container doesn't start from cold.
- **`node_modules`.** Both `node_modules` directories (repo root and `site/`) are volumes too.
  They hold platform-specific binaries (dprint, biome, hugo), and the volumes keep the
  container's Linux binaries from replacing your host's when the repo is bind-mounted from macOS
  or Windows.
- **Sakila databases.** The container has no Docker access, so it can't start the `sakiladb/*`
  images. `make test` still runs, but the external-engine tests skip themselves because their
  envars are unset. To run those tests, use
  [`sakila-start-local.sh`](../sakila-start-local.sh) on a host with Docker (see
  [`SAKILA.md`](./SAKILA.md#running-external-engines-locally)).
- **Linux only.** The container can't reproduce macOS- or Windows-specific behavior. CI covers
  those (see [`CI.md`](./CI.md)).
- **Git worktrees.** A worktree's `.git` is a file pointing into the main clone, so the container
  needs the main clone's `.git` mounted too, and the link must be a relative path (git 2.48 or
  later) to resolve inside the container. Convert your worktrees once, from the main clone:

  ```bash
  git config worktree.useRelativePaths true   # new worktrees get relative paths
  git worktree repair --relative-paths        # convert the existing ones
  ```

  The `make` targets above pass `--mount-git-worktree-common-dir` to `devcontainer up`, which
  mounts the main clone's `.git` into the container. In VS Code, turn on the
  `dev.containers.experimentalMountGitWorktreeCommonDir` setting instead. GoLand has no equivalent, so
  use a regular clone there. Relative worktrees mark the repository with
  `extensions.relativeWorktrees`, which tools built on libgit2 older than 1.9.4 refuse to open.

The [**Dev Container**](./CI.md#workflow-inventory) workflow builds the image and runs
`make gen`, `make lint` and `make test-short` inside it, on changes to `.devcontainer/` or the
`Makefile` and weekly.
