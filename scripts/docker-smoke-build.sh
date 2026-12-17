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
# that config: the Dockerfile it names, the binary at $TARGETPLATFORM/sq, and
# each of its extra_files at its repo path. So a file that the Dockerfile
# needs but the config does not list fails here as it would on a release tag.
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

repo="$(cd "$(dirname "$0")/.." && pwd)"
config="$repo/.goreleaser-docker.yml"
if [ "$(yq '.dockers_v2 | length' "$config")" != 1 ]; then
  echo "Expected exactly one dockers_v2 entry in $config" >&2
  exit 1
fi
dockerfile="$(yq -e '.dockers_v2[0].dockerfile' "$config")"
extra_files="$(yq -e '.dockers_v2[0].extra_files[]' "$config")"

context="$(mktemp -d)"
trap 'rm -rf -- "$context"' EXIT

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
  --file "$repo/$dockerfile" \
  --tag "$tag" \
  --load \
  "$context"
