#!/usr/bin/env bash
# Builds one platform of one sq Docker image variant and loads it into the
# local Docker engine, without pushing it anywhere.
#
#   scripts/docker-smoke-build.sh DIST PLATFORM slim|full TAG
#
# DIST holds the Linux release binaries in GoReleaser's layout, as the
# release's binaries-linux-* jobs produce them:
# DIST/sq_linux_amd64_v1/sq and DIST/sq_linux_arm64_v8.0/sq.
#
# The release builds the images with GoReleaser's dockers_v2 from
# .goreleaser-docker.yml. This script assembles the same build context from
# that config: the Dockerfile it names, staged as Dockerfile at the root, the
# binary at $TARGETPLATFORM/sq, and each of its extra_files at its repo path.
# So a file that the Dockerfile needs but the config does not list fails here
# as it would on a release tag. The rest of the config is reproduced by hand
# rather than by rendering GoReleaser's templates, or is read by the release
# as is, so the script fails if it changes until it is updated to match.
#
# extra_files are copied from the working tree, including untracked files in
# a listed directory. CI builds from a clean checkout, as the release does.
#
# Requires Docker Buildx and mikefarah yq 4.18.1 or later. Building for a
# foreign platform needs QEMU.
set -euo pipefail

if [ "$#" -ne 4 ]; then
  echo "Usage: $0 DIST PLATFORM slim|full TAG" >&2
  exit 2
fi
dist=$1
platform=$2
variant=$3
tag=$4

case "$platform" in
  linux/amd64) bin="$dist/sq_linux_amd64_v1/sq" ;;
  linux/arm64) bin="$dist/sq_linux_arm64_v8.0/sq" ;;
  *)
    echo "Unsupported platform: $platform" >&2
    exit 2
    ;;
esac
case "$variant" in
  slim | full) ;;
  *)
    echo "Unknown variant: $variant" >&2
    exit 2
    ;;
esac
if [ ! -f "$bin" ]; then
  echo "Missing sq binary for $platform: $bin" >&2
  exit 1
fi

if [[ "$(yq --version 2>/dev/null || true)" != *mikefarah* ]]; then
  echo "Requires mikefarah yq: https://github.com/mikefarah/yq" >&2
  exit 1
fi

repo="$(CDPATH='' cd -- "$(dirname -- "$0")/.." && pwd)"
config="$repo/.goreleaser-docker.yml"

# The script reproduces the rest of the release's image build by hand: the
# single prebuilt sq build that the image selects, staged as
# $TARGETPLATFORM/sq from the binary paths matched by the case above, the
# docker flags (the --target template selects the variant), the platforms,
# settings such as sbom and build_args, and the io.sq.variant label. The
# version and revision label templates aren't reproduced, but the release's
# reuse check reads those labels (scripts/docker-publish.sh). Top-level
# settings such as env and before hooks can change any of this. So compare
# the whole config, except the fields read below and the image names and
# tags, and fail on any change, including a new setting or image, until the
# script is updated to match.
modeled="$(
  cat <<'JSON'
{
  "builds": [
    {
      "binary": "sq",
      "builder": "prebuilt",
      "goamd64": [
        "v1"
      ],
      "goarch": [
        "amd64",
        "arm64"
      ],
      "goos": [
        "linux"
      ],
      "id": "sq",
      "prebuilt": {
        "path": "dist-linux/sq_linux_{{ .Arch }}{{ with .Amd64 }}_{{ . }}{{ end }}{{ with .Arm64 }}_{{ . }}{{ end }}/sq"
      }
    }
  ],
  "dockers_v2": [
    {
      "flags": [
        "--provenance=false",
        "--target={{ envOrDefault \"SQ_DOCKER_VARIANT\" \"slim\" }}"
      ],
      "id": "sq",
      "ids": [
        "sq"
      ],
      "labels": {
        "io.sq.variant": "{{ envOrDefault \"SQ_DOCKER_VARIANT\" \"slim\" }}",
        "org.opencontainers.image.created": "{{ .Date }}",
        "org.opencontainers.image.revision": "{{ .FullCommit }}",
        "org.opencontainers.image.title": "sq",
        "org.opencontainers.image.version": "{{ .Version }}"
      },
      "platforms": [
        "linux/amd64",
        "linux/arm64"
      ],
      "sbom": false
    }
  ],
  "project_name": "sq",
  "release": {
    "disable": true
  },
  "retry": {
    "attempts": 1
  },
  "version": 2
}
JSON
)"
actual="$(yq -o=json 'del(.dockers_v2[0].dockerfile, .dockers_v2[0].extra_files, .dockers_v2[0].images, .dockers_v2[0].tags) | sort_keys(..)' "$config")"
if [ "$actual" != "$modeled" ]; then
  echo "$config differs from the config that $0 expects; update the script to match." >&2
  diff <(printf '%s\n' "$modeled") <(printf '%s\n' "$actual") >&2 || true
  exit 1
fi

dockerfile="$(yq -e '.dockers_v2[0].dockerfile' "$config")"
# A missing or empty extra_files list means a self-contained Dockerfile. An
# empty entry passes goreleaser check but fails the release's staging.
empty_entries="$(yq '[.dockers_v2[0].extra_files // [] | .[] | select(. == "")] | length' "$config")"
if [ "$empty_entries" != 0 ]; then
  echo "$config has an empty extra_files entry." >&2
  exit 1
fi
extra_files="$(yq '.dockers_v2[0].extra_files // [] | .[]' "$config")"

context="$(mktemp -d)"
trap 'rm -rf -- "$context"' EXIT

cp "$repo/$dockerfile" "$context/Dockerfile"
mkdir -p "$context/$platform"
cp "$bin" "$context/$platform/sq"
while IFS= read -r file; do
  # The here-string gives one blank line when the list is empty.
  [ -n "$file" ] || continue
  mkdir -p "$context/$(dirname "$file")"
  cp -R "$repo/$file" "$context/$file"
done <<< "$extra_files"

docker buildx build \
  --platform "$platform" \
  --target "$variant" \
  --provenance=false \
  --label "io.sq.variant=$variant" \
  --file "$context/Dockerfile" \
  --tag "$tag" \
  --load \
  "$context"
