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

The published `neilotoole/sq` image. Its base is a minor-version tag
(`alpine:3.24`), so Dependabot proposes the next Alpine branch.

No PR job builds this image: GoReleaser builds it in `docker-publish` on a
release tag, so a broken base fails the release, not the PR. The part most
likely to break is
[`alpine-mssql-tools-install.sh`](../../../../packages/docker/alpine-mssql-tools-install.sh)
and the `apk add` list. Check both on the new base before rolling it up:

```bash
docker run --rm -v "$PWD/packages/docker:/s:ro" alpine:<new-tag> sh -c \
  'apk add --no-cache -q curl gnupg wget bash bash-completion zsh tzdata git jq coreutils \
     utmps vim nano sqlite postgresql-client mysql-client mariadb-connector-c \
   && cd /tmp && bash /s/alpine-mssql-tools-install.sh >/dev/null 2>&1 \
   && /opt/mssql-tools18/bin/sqlcmd "-?" >/dev/null && echo OK'
```

The package list is the Dockerfile's `apk add` line; copy it again if the
Dockerfile has changed. Record the
result in the PR body. A failure means hold.
