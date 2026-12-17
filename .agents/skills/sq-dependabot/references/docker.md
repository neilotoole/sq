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

Release jobs build the images from the Linux release binary. Before rolling up
an Alpine bump, build both targets locally with the new base and test the
vendored `yq` APK and the Microsoft SQL Server tools. Set `arch` to `amd64` or
`arm64` and `sq_binary` to a matching Linux release binary.

```bash
context="$(mktemp -d)"
mkdir -p "$context/linux/$arch" "$context/packages"
cp "$sq_binary" "$context/linux/$arch/sq"
cp -R packages/docker "$context/packages/"
for variant in slim full; do
  docker build --platform "linux/$arch" --target "$variant" \
    -t "sq-alpine-check:$variant" -f packages/docker/alpine.Dockerfile "$context"
  docker run --rm --platform "linux/$arch" "sq-alpine-check:$variant" yq --version
done
docker run --rm --platform "linux/$arch" sq-alpine-check:full sqlcmd '-?'
```

Check both architectures. Record the result in the PR body. A failure means hold.
