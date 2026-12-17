#!/usr/bin/env bash
set -euo pipefail

# Produce the same companion source bundle for both Linux architectures.
pins=packages/docker/cli-tools.json
version=$(jq -er '.clickhouse.version' "$pins")
revision=$(jq -er '.clickhouse.revision' "$pins")
mariadb_revision=$(jq -er '.clickhouse.mariadb_revision' "$pins")
packaging_revision=$(git rev-parse HEAD)

bundle() (
  local checkout=$1 archive=$2
  local parent submodules metadata temp_archive=""
  parent=$(cd "$(dirname "$checkout")" && pwd -P)
  if [[ "${checkout##*/}" != ClickHouse || ! -d "$checkout" || -L "$checkout" ]]; then
    echo "Expected a ClickHouse checkout directory, without a symlink" >&2
    return 1
  fi
  checkout="$parent/ClickHouse"
  test "$(git -C "$checkout" rev-parse HEAD)" = "$revision"
  submodules=$(git -C "$checkout" submodule status --recursive)
  if grep -q '^[+U-]' <<<"$submodules"; then
    echo "ClickHouse checkout has missing or mismatched submodules" >&2
    return 1
  fi
  test "$(git -C "$checkout/contrib/mariadb-connector-c" rev-parse HEAD)" = "$mariadb_revision"
  cmp "$checkout/contrib/mariadb-connector-c/COPYING.LIB" packages/docker/licenses/clickhouse-mariadb-LGPL-2.1.txt

  metadata=$(mktemp -d "${RUNNER_TEMP:-${TMPDIR:-/tmp}}/sq-clickhouse-metadata.XXXXXXXX")
  trap 'rm -rf -- "$metadata"; if [ -n "$temp_archive" ]; then rm -f -- "$temp_archive"; fi' EXIT
  temp_archive=$(mktemp "$archive.tmp.XXXXXXXX")
  cp packages/docker/clickhouse-relink.md "$metadata/README.md"
  cp packages/docker/build-clickhouse-from-source.sh "$metadata/"
  {
    printf 'ClickHouse %s %s\n' "$version" "$revision"
    awk '{ print $1, $2 }' <<<"$submodules"
  } > "$metadata/revisions.txt"
  # Keep the same registry layer when an sq release reuses these build inputs.
  LC_ALL=C tar --exclude=.git --sort=name --format=gnu \
    --mtime=@0 --owner=0 --group=0 --numeric-owner --mode='u+rwX,go+rX,go-w' -cf - \
    -C "$metadata" README.md build-clickhouse-from-source.sh revisions.txt \
    -C "$parent" ClickHouse | gzip -n > "$temp_archive"
  mv -f -- "$temp_archive" "$archive"
)

# A local bundle check with GNU tar can use an already populated checkout.
if [ "${1:-}" = --bundle ]; then
  bundle "$2" "$3"
  exit
fi

image=$1
tag=$2
[[ "$tag" =~ ^v[0-9]+\.[0-9]+\.[0-9]+-full-source$ ]]
ref="$image:$tag"
lookup=$(scripts/docker-publish.sh resolve "$ref")
if [ "$lookup" = missing ]; then
  workdir=$(mktemp -d "${RUNNER_TEMP:-${TMPDIR:-/tmp}}/sq-clickhouse.XXXXXXXX")
  trap 'rm -rf -- "$workdir"' EXIT
  git clone --single-branch --branch "v${version}-stable" --depth 1 \
    --filter=blob:none --also-filter-submodules \
    --recurse-submodules --shallow-submodules --jobs 8 \
    https://github.com/ClickHouse/ClickHouse.git "$workdir/ClickHouse" >&2
  archive="$workdir/clickhouse-source.tar.gz"
  bundle "$workdir/ClickHouse" "$archive"
  regctl artifact put --artifact-type application/vnd.sq.clickhouse.source.v1 \
    --annotation "org.opencontainers.image.revision=$revision" \
    --annotation "io.sq.packaging-revision=$packaging_revision" \
    --file-media-type application/gzip --file "$archive" "$ref" >&2
  lookup=$(scripts/docker-publish.sh resolve "$ref")
fi
[[ "$lookup" =~ ^found\ (sha256:[0-9a-f]{64})$ ]]
digest=${BASH_REMATCH[1]}
regctl manifest get "$image@$digest" --format raw-body |
  jq -e --arg revision "$revision" --arg packaging "$packaging_revision" '
    .artifactType == "application/vnd.sq.clickhouse.source.v1" and
    .annotations["org.opencontainers.image.revision"] == $revision and
    .annotations["io.sq.packaging-revision"] == $packaging and
    (.layers | length) == 1 and .layers[0].mediaType == "application/gzip"
  ' > /dev/null
printf '%s\n' "$digest"
