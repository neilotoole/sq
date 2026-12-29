#!/usr/bin/env bash
set -euo pipefail

# Publish the source for the full image's ClickHouse binaries as TAG in IMAGE, and
# print its digest. One archive covers both Linux architectures.
#
# Usage: scripts/publish-clickhouse-source.sh IMAGE TAG
#        scripts/publish-clickhouse-source.sh --bundle CHECKOUT ARCHIVE
#
# If TAG exists, it's checked and kept. Otherwise, the newest earlier release's
# archive is published again under TAG if nothing that goes into it has changed.
# Failing that, ClickHouse is cloned and packed. A registry error stops the script.
pins=packages/docker/cli-tools.json
version=$(jq -er '.clickhouse.version' "$pins")
revision=$(jq -er '.clickhouse.revision' "$pins")
linked_libraries=$(jq -er '
  .clickhouse.lgpl_libraries | to_entries[] | [.key, .value.revision, .value.license_file] | @tsv
' "$pins")
packaging_revision=$(git rev-parse HEAD)

bundle() (
  local checkout=$1 archive=$2
  local parent submodules metadata library library_revision license_file temp_archive=""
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
  while IFS=$'\t' read -r library library_revision license_file; do
    if [[ "$(git -C "$checkout/contrib/$library" rev-parse HEAD)" != "$library_revision" ]]; then
      echo "ClickHouse $library submodule does not match pinned revision $library_revision" >&2
      return 1
    fi
    cmp "$checkout/contrib/$library/$license_file" "packages/docker/licenses/clickhouse/$library/$license_file"
  done <<< "$linked_libraries"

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

log() {
  echo "publish-clickhouse-source: $*" >&2
}

# pack_inputs COMMIT: print everything at COMMIT that determines the archive. The
# pins file also covers other tools, so only its ClickHouse entry counts.
pack_inputs() {
  git ls-tree "$1" -- \
    packages/docker/clickhouse-relink.md \
    packages/docker/build-clickhouse-from-source.sh \
    packages/docker/licenses/clickhouse \
    scripts/publish-clickhouse-source.sh &&
    git show "$1:$pins" | jq -eS .clickhouse
}

# check_manifest COMMIT: check that the manifest on stdin is a source archive for
# the pinned ClickHouse revision, published for the sq commit COMMIT.
check_manifest() {
  jq -e --arg revision "$revision" --arg packaging "$1" '
    .artifactType == "application/vnd.sq.clickhouse.source.v1" and
    .annotations["org.opencontainers.image.revision"] == $revision and
    .annotations["io.sq.packaging-revision"] == $packaging and
    (.layers | length) == 1 and .layers[0].mediaType == "application/gzip"
  ' > /dev/null
}

# reusable_manifest: print a manifest for this release that points at the newest
# earlier release's archive, or nothing if that archive can't be reused. Call it as
# a plain command, so that set -e stops the script on a Git or registry error.
reusable_manifest() {
  local release=${tag%-full-source} tags releases candidate found=missing manifest commit inputs earlier_inputs
  # Use Git's tags because a registry can truncate its tag list. Some releases have
  # no archive, so look for the newest one that does.
  tags=$(git tag --list 'v*')
  releases=$(printf '%s\n' "$tags" "$release" | grep -E '^v[0-9]+\.[0-9]+\.[0-9]+$' |
    sort -Vru | awk -v release="$release" 'earlier { print } $0 == release { earlier = 1 }')
  for candidate in $releases; do
    found=$(scripts/docker-publish.sh resolve "$image:$candidate-full-source")
    if [ "$found" != missing ]; then
      break
    fi
  done
  if [ "$found" = missing ]; then
    log "no earlier release has an archive"
    return
  fi

  manifest=$(regctl manifest get "$image@${found#found }" --format raw-body)
  commit=$(jq -r '.annotations["io.sq.packaging-revision"] // ""' <<<"$manifest")
  inputs=$(pack_inputs HEAD)
  if ! [[ "$commit" =~ ^[0-9a-f]{40}$ ]] || ! earlier_inputs=$(pack_inputs "$commit"); then
    log "can't tell what the $candidate archive was made from (commit [$commit])"
  elif [ "$inputs" != "$earlier_inputs" ]; then
    log "the archive's inputs have changed since $candidate"
  elif ! check_manifest "$commit" <<<"$manifest"; then
    log "the $candidate archive has an unexpected manifest"
  else
    log "reusing the $candidate archive"
    jq -c --arg packaging "$packaging_revision" \
      '.annotations["io.sq.packaging-revision"] = $packaging' <<<"$manifest"
  fi
}

image=$1
tag=$2
[[ "$tag" =~ ^v[0-9]+\.[0-9]+\.[0-9]+-full-source$ ]]
ref="$image:$tag"
lookup=$(scripts/docker-publish.sh resolve "$ref")
if [ "$lookup" = missing ]; then
  workdir=$(mktemp -d "${RUNNER_TEMP:-${TMPDIR:-/tmp}}/sq-clickhouse.XXXXXXXX")
  trap 'rm -rf -- "$workdir"' EXIT
  reusable_manifest > "$workdir/manifest.json"
  if [ -s "$workdir/manifest.json" ]; then
    # The archive is already in this repository, so only the manifest is uploaded.
    regctl manifest put --content-type application/vnd.oci.image.manifest.v1+json \
      "$ref" < "$workdir/manifest.json" >&2
  else
    log "cloning and packing ClickHouse $version"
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
  fi
  lookup=$(scripts/docker-publish.sh resolve "$ref")
fi
[[ "$lookup" =~ ^found\ (sha256:[0-9a-f]{64})$ ]]
digest=${BASH_REMATCH[1]}
regctl manifest get "$image@$digest" --format raw-body | check_manifest "$packaging_revision"
printf '%s\n' "$digest"
