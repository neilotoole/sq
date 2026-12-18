# Dockerfiles (docker)

Two `docker` entries cover three Dockerfiles. Branches
`dependabot/docker/dot-devcontainer/...`, `dependabot/docker/site/...` and
`dependabot/docker/packages/docker/...`.

Every base image is pinned by tag and the digest of its multi-platform index,
e.g. `alpine:3.25@sha256:deacde...`. Docker pulls by the digest and ignores the
tag, so a tag edited by hand with the old digest left in place still builds the
old image, without an error. Copy the whole `tag@sha256:...` ref from the
Dependabot diff, or for a hand edit, look it up. Check that the `Digest:` line
matches, the `MediaType` is an image index, and both `linux/amd64` and
`linux/arm64` are listed:

```bash
docker buildx imagetools inspect alpine:3.25
```

Dependabot checks weekly and opens one of two kinds of PR:

- **Tag bump** (`alpine` from `3.25` to `3.26`): a new version, with its digest.
  Handle it as described below for each Dockerfile.
- **Digest-only bump** (the title names two short digests, e.g. "Bump alpine
  from `deacde4` to `1a2b3c4`"): the image behind the same tag was rebuilt,
  usually for an OS patch release. Check the digest as above, run the check
  below for that Dockerfile, and roll it up. A new digest for the same Bun tag
  is not a Bun upgrade, so the rule about moving every Bun pin together doesn't
  apply.

Digest-only PRs depend on Dependabot's update checker, and dependabot-core has
an experiment (`docker_digest_only_update_suppression`) that would stop them if
GitHub turned it on. If none has arrived for `alpine` in a couple of months,
compare the pinned digest with the tag's current one before a release.

## `.devcontainer/Dockerfile`

The contributor dev container. Two `FROM` lines move:

- `oven/bun:<version>`, the Bun stage. The Dockerfile says to keep it in step
  with `bun-version` in the site and format workflows. A new tag here is a Bun
  upgrade for the repo: either move every pin together in its own PR
  (`BUN_VERSION` in `site/netlify.toml`, `bun-version` in `format.yml`,
  `site-ci.yml`, `site-links-nightly.yml`, `site-data-nightly.yml` and
  `site-publish-netlify.yml`, and the `oven/bun` tag and digest in
  `site/Dockerfile`), or hold it. Do not roll it up alone; that leaves the dev
  container on a different Bun from CI. Check the current pins first, and if
  they already disagree, say so in the verdict:

  ```bash
  grep -rEn 'bun-version|BUN_VERSION|oven/bun' .github site/netlify.toml \
    site/Dockerfile .devcontainer
  ```

- `mcr.microsoft.com/devcontainers/go:<tag>`, the Go base. Its Go version
  should match the `go` line in `go.mod`.

The [Dev Container](../../../../.github/workflows/devcontainer.yml) workflow
runs on any PR that touches `.devcontainer/**`: it builds the image and runs
the fast local loop inside it. Green there is the proof.

## `site/Dockerfile`

A local-only Hugo test server for sq.io; Netlify doesn't use it, and no workflow
builds it. Its one `FROM` line is `oven/bun:<version>-debian`, so a new tag is a
Bun upgrade, under the same rule as the dev container's Bun stage. To check a
bump, build it from the repo root:

```bash
docker build -t sq-site-check site
```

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
