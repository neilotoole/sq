# Dockerfiles (docker)

One `docker` entry covers two Dockerfiles. Branches
`dependabot/docker/dot-devcontainer/...` and
`dependabot/docker/packages/docker/...`.

## `.devcontainer/Dockerfile`

The contributor dev container. Two `FROM` lines move:

- `oven/bun:<version>`, the Bun stage. The Dockerfile says to keep it in step
  with `bun-version` in the site and format workflows. A bump here is a Bun
  upgrade for the repo: either move every pin together in its own PR
  (`BUN_VERSION` in `site/netlify.toml`, and `bun-version` in `format.yml`,
  `site-ci.yml`, `site-links-nightly.yml`, `site-data-nightly.yml` and
  `site-publish-netlify.yml`), or hold it. Do not roll it up alone; that leaves
  the dev container on a different Bun from CI. Check the current pins first
  (`grep -rn 'bun-version\|BUN_VERSION\|oven/bun' .github site/netlify.toml .devcontainer`);
  if they already disagree, say so in the verdict.
- `mcr.microsoft.com/devcontainers/go:<tag>`, the Go base. Its Go version
  should match the `go` line in `go.mod`.

The [Dev Container](../../../../.github/workflows/devcontainer.yml) workflow
runs on any PR that touches `.devcontainer/**`: it builds the image and runs
the fast local loop inside it. Green there is the proof.

## `packages/docker/alpine.Dockerfile`

The published slim and full variants of `neilotoole/sq`. The Alpine base
uses a minor-version tag, so Dependabot proposes the next branch.

The [Docker Smoke](../../../../.github/workflows/docker-smoke.yml) workflow
runs on any PR that touches `packages/docker/**`. It builds both variants for
amd64 and arm64 from `sq` built at the PR merge commit, then checks the vendored
`yq` APK, `sqlite3`, the full image's clients (including the Microsoft SQL
Server tools) and the DuckDB version check. Docker Smoke green on all its jobs
is the proof. A failure means hold.
