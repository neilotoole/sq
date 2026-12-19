# Developing sq

The local development loop: the `Makefile` targets, the inner loop, the git hooks, site local
dev, and the dev container. What happens once a pull request is open is in [`CI.md`](./CI.md).
[`CONTRIBUTING.md`](../CONTRIBUTING.md) covers the surrounding contributor process (opening
issues and PRs).

## Local development

The [`Makefile`](../Makefile) is the canonical developer entry point. `make help`
(the default target) lists every target with a one-line description.

```
make init        # one-time clone setup: install deps + activate git hooks
make deps        # install dev tooling (Bun packages and Go modules)
make all         # the full local pipeline: gen + fmt + lint + test + build + install
make test        # run all tests (SQL-driver tests need the sakiladb/* Docker images)
make test-short  # run tests with -short (skips long-running / container-backed tests)
make gen         # code generation (go generate + betteralign on generated code)
make fmt         # format the repo: Go imports (goimports-reviser) + dprint for the rest
make fmt-check   # dprint check, read-only (does not modify files)
make lint        # schema lint + golangci-lint + shellcheck + dprint check + biome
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
   tests).
5. `make all` before opening a PR: it runs what the PR's fast loop runs (gen, fmt, lint,
   test, build). See [what gates what](./CI.md#what-gates-what) for how CI results are used.

Mark long-running tests with [`tu.SkipShort`](../testh/tu/skip.go) so they stay out of the dev loop
(`-short`) but still run in the nightly and release suites (see [`CI.md`](./CI.md)).

### JSON Schemas

After `make build`, run `dist/sq help inspect -jM` to see the available modes, then
`dist/sq inspect .actor --jsonschema` to preview the table schema. The preview uses the
types and comments compiled into the binary. Run `dist/sq jsonschema error` to see the
schema for structured errors. Both work offline.

Run `make jsonschemer` to build the standalone tool at `dist/jsonschemer`.
Run `make jsonschema` after changes to command output, structured errors or their Go comments.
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

## Dev container

If you'd rather not install the [tools](../CONTRIBUTING.md#tooling) on your machine, or just
prefer working in a container, [`.devcontainer/`](../.devcontainer) defines a
[dev container](https://containers.dev) with all of them. It is a Debian image with Go, gcc (for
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
