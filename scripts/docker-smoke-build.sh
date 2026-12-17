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
# as it would on a release tag. The script models the config's flags,
# platforms and binary paths rather than rendering its templates, so it fails
# if they change until it is updated to match.
#
# extra_files are copied from the working tree, including untracked files in
# a listed directory. CI builds from a clean checkout, as the release does.
#
# Requires Docker Buildx and mikefarah yq. Building for a foreign platform
# needs QEMU.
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
if [ "$(yq '.dockers_v2 | length' "$config")" != 1 ]; then
  echo "Expected exactly one dockers_v2 entry in $config" >&2
  exit 1
fi

# The settings this script reproduces by hand: the docker build flags (the
# --target template selects the variant), the platforms, the absence of
# build args, the single prebuilt sq build that the image selects (staged
# as $TARGETPLATFORM/sq), and that build's binary paths matched by the case
# above, which depend on the path template and the goamd64 and goarm64
# levels.
modeled='{"ids":["sq"],"builds":[{"id":"sq","binary":"sq"}],"flags":["--provenance=false","--target={{ envOrDefault \"SQ_DOCKER_VARIANT\" \"slim\" }}"],"platforms":["linux/amd64","linux/arm64"],"build_args":null,"path":"dist-linux/sq_linux_{{ .Arch }}{{ with .Amd64 }}_{{ . }}{{ end }}{{ with .Arm64 }}_{{ . }}{{ end }}/sq","goamd64":["v1"],"goarm64":null}'
actual="$(yq -o=json -I=0 '{"ids": .dockers_v2[0].ids, "builds": [.builds[] | {"id": .id, "binary": .binary}], "flags": .dockers_v2[0].flags, "platforms": .dockers_v2[0].platforms, "build_args": .dockers_v2[0].build_args, "path": .builds[0].prebuilt.path, "goamd64": .builds[0].goamd64, "goarm64": .builds[0].goarm64}' "$config")"
if [ "$actual" != "$modeled" ]; then
  echo "$config changed settings that $0 reproduces; update the script to match." >&2
  echo "Expected: $modeled" >&2
  echo "Actual:   $actual" >&2
  exit 1
fi

dockerfile="$(yq -e '.dockers_v2[0].dockerfile' "$config")"
extra_files="$(yq -e '.dockers_v2[0].extra_files[]' "$config")"

context="$(mktemp -d)"
trap 'rm -rf -- "$context"' EXIT

cp "$repo/$dockerfile" "$context/Dockerfile"
mkdir -p "$context/$platform"
cp "$bin" "$context/$platform/sq"
while IFS= read -r file; do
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
