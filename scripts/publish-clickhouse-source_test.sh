#!/usr/bin/env bash
# Hermetic test for publish-clickhouse-source.sh (gh #2521). No network, no real
# registry and no ClickHouse checkout.
#
# The cases run at the same time, each in its own directory ($tmp). A case runs the
# script in a scratch git repo ($repo), with these stubs first on PATH:
#
#   regctl  a fake registry. $registry/TAG holds the raw manifest for TAG. Writes
#           are logged to $tmp/writes. A file $tmp/fail.VERB.TAG (VERB is head, get
#           or put) makes that call fail as if the registry were unreachable.
#   git     the real git, except that "git clone" is logged to $tmp/clones and
#           copies a small fake ClickHouse checkout. "git tag" fails if there's a
#           file $tmp/fail.git-tag.
#   tar     prints fixed content, since the script needs GNU tar.
set -euo pipefail
# Keep the scratch repos separate from any repo that the caller's envars name.
# shellcheck disable=SC2046  # One name per word.
unset RUNNER_TEMP $(git rev-parse --local-env-vars)
export GIT_CONFIG_GLOBAL=/dev/null GIT_CONFIG_NOSYSTEM=1
export GIT_AUTHOR_NAME=test GIT_AUTHOR_EMAIL=test@example.com
export GIT_COMMITTER_NAME=test GIT_COMMITTER_EMAIL=test@example.com
here="$(cd "$(dirname "$0")" && pwd)"
export testdata="$here/testdata/docker-publish"

shared="$(mktemp -d)"
trap 'rm -rf "$shared"' EXIT
export image=ghcr.io/neilotoole/sq
layer_a="sha256:$(printf 'a%.0s' {1..64})"
layer_b="sha256:$(printf 'b%.0s' {1..64})"
mkdir -p "$shared/bin"

fail() {
  echo "publish-clickhouse-source_test: FAIL: $*" >&2
  if [ -s "$tmp/err" ]; then
    sed 's/^/  stderr: /' "$tmp/err" >&2
  fi
  exit 1
}

assert_eq() {
  [ "$1" = "$2" ] || fail "$3: want [$1], got [$2]"
}

# The stubs read tmp, registry, image and testdata from the environment.
cat >"$shared/bin/regctl" <<'STUB'
#!/usr/bin/env bash
set -euo pipefail
digest_of() { echo "sha256:$(shasum -a 256 <"$1" | cut -d' ' -f1)"; }
replay() { tail -n +2 "$testdata/$1" >&2; exit 1; }
# find_manifest REF: sets file and tag for an "image:tag" or "image@digest" REF.
find_manifest() {
  case "$1" in
    "$image@"*)
      for file in "$registry"/*; do
        tag="${file##*/}"
        if [ -f "$file" ] && [ "$(digest_of "$file")" = "${1#*@}" ]; then return; fi
      done
      ;;
    "$image:"*)
      tag="${1#"$image:"}" file="$registry/$tag"
      return
      ;;
  esac
  echo "stub regctl: unexpected ref $1" >&2
  exit 99
}
verb="$1 $2"
shift 2
case "$verb" in
  "manifest head" | "manifest get")
    find_manifest "$1"
    if [ -e "$tmp/fail.${verb#* }.$tag" ]; then replay regctl-head-error.txt; fi
    if [ ! -f "$file" ]; then replay regctl-head-missing-ghcr.txt; fi
    if [ "$verb" = "manifest head" ]; then
      digest_of "$file"
    else
      [ "${2-} ${3-}" = "--format raw-body" ] || { echo "stub regctl: want the raw body" >&2; exit 99; }
      cat "$file"
    fi
    ;;
  "manifest put")
    [ "$1 $2" = "--content-type application/vnd.oci.image.manifest.v1+json" ]
    find_manifest "$3"
    if [ -e "$tmp/fail.put.$tag" ]; then replay regctl-head-error.txt; fi
    cat >"$file"
    echo "manifest $tag" >>"$tmp/writes"
    ;;
  "artifact put")
    annotations='{}'
    while [ $# -gt 1 ]; do
      case "$1" in
        --annotation) annotations=$(jq -c --arg kv "$2" '. + ($kv | split("=") | {(.[0]): .[1]})' <<<"$annotations") ;;
        --artifact-type) type="$2" ;;
        --file-media-type) media_type="$2" ;;
        --file) layer="$2" ;;
        *) echo "stub regctl: unexpected flag $1" >&2; exit 99 ;;
      esac
      shift 2
    done
    find_manifest "$1"
    jq -nc --arg type "$type" --arg media "$media_type" --arg layer "$(digest_of "$layer")" \
      --argjson annotations "$annotations" '{
        schemaVersion: 2, mediaType: "application/vnd.oci.image.manifest.v1+json", artifactType: $type,
        layers: [{mediaType: $media, digest: $layer}], annotations: $annotations}' >"$file"
    echo "artifact $tag" >>"$tmp/writes"
    ;;
  *)
    echo "stub regctl: unexpected command $verb" >&2
    exit 99
    ;;
esac
STUB

cat >"$shared/bin/git" <<STUB
#!/usr/bin/env bash
if [ "\$1" = clone ]; then
  echo "\$*" >>"\$tmp/clones"
  exec cp -R "$shared/ClickHouse" "\${!#}"
fi
if [ "\$1" = tag ] && [ -e "\$tmp/fail.git-tag" ]; then
  echo "fatal: can't list tags" >&2
  exit 128
fi
exec "$(command -v git)" "\$@"
STUB

cat >"$shared/bin/tar" <<'STUB'
#!/usr/bin/env bash
echo "source archive"
STUB
chmod +x "$shared/bin"/*

commit_all() {
  git -C "$1" add -A
  git -C "$1" commit -q -m "$2"
}

# The fake checkout: a repo with one library, itself a repo.
mkdir -p "$shared/ClickHouse/contrib/libfake"
git init -q "$shared/ClickHouse/contrib/libfake"
echo "LGPL" >"$shared/ClickHouse/contrib/libfake/COPYING"
commit_all "$shared/ClickHouse/contrib/libfake" "Add library"
git init -q "$shared/ClickHouse"
echo "contrib/" >"$shared/ClickHouse/.gitignore"
commit_all "$shared/ClickHouse" "Add ClickHouse"
clickhouse_revision=$(git -C "$shared/ClickHouse" rev-parse HEAD)
library_revision=$(git -C "$shared/ClickHouse/contrib/libfake" rev-parse HEAD)

# release TAG: commit the pending changes in $repo and tag the commit.
release() {
  git -C "$repo" add -A
  git -C "$repo" commit -q --allow-empty -m "Release $1"
  git -C "$repo" tag "$1"
}

# seed TAG LAYER [COMMIT]: publish an archive for TAG, packed from COMMIT.
seed() {
  jq -nc --arg layer "$2" --arg revision "$clickhouse_revision" \
    --arg packaging "${3-$(git -C "$repo" rev-parse "$1^{commit}")}" '{
      schemaVersion: 2, mediaType: "application/vnd.oci.image.manifest.v1+json",
      artifactType: "application/vnd.sq.clickhouse.source.v1",
      config: {mediaType: "application/vnd.oci.empty.v1+json", digest: "sha256:44136fa3", size: 2},
      layers: [{mediaType: "application/gzip", digest: $layer, size: 7}],
      annotations: {"io.sq.packaging-revision": $packaging, "org.opencontainers.image.revision": $revision}
    }' >"$registry/$1-full-source"
}

# setup NAME: an empty registry and a new repo with release v1.9.0 of the real
# scripts, in a directory for case NAME.
setup() {
  export tmp="$shared/$1" registry="$shared/$1/registry" TMPDIR="$shared/$1"
  repo="$tmp/repo"
  mkdir -p "$registry" "$repo/scripts" "$repo/packages/docker/licenses/clickhouse/libfake"
  touch "$tmp/clones" "$tmp/writes"
  cp "$here/publish-clickhouse-source.sh" "$here/docker-publish.sh" "$repo/scripts/"
  chmod +x "$repo/scripts/docker-publish.sh"
  echo "Relink" >"$repo/packages/docker/clickhouse-relink.md"
  echo "true" >"$repo/packages/docker/build-clickhouse-from-source.sh"
  echo "LGPL" >"$repo/packages/docker/licenses/clickhouse/libfake/COPYING"
  jq -n --arg revision "$clickhouse_revision" --arg library "$library_revision" '{
    yq: {version: "1"},
    clickhouse: {version: "1.2.3.4", revision: $revision, lgpl_libraries: {
      libfake: {version: "1", revision: $library, license_file: "COPYING"}}}
  }' >"$repo/packages/docker/cli-tools.json"
  git init -q "$repo"
  release v1.9.0
}

# edit_pins FILTER: rewrite cli-tools.json in $repo with a jq FILTER.
edit_pins() {
  local pins="$repo/packages/docker/cli-tools.json"
  jq "$1" "$pins" >"$tmp/pins"
  mv "$tmp/pins" "$pins"
}

# run TAG: publish TAG's sources. Stdout goes to $tmp/out, stderr to $tmp/err and
# the exit code to $rc.
rc=0
run() {
  rc=0
  (cd "$repo" && PATH="$shared/bin:$PATH" REGCTL="$shared/bin/regctl" \
    bash scripts/publish-clickhouse-source.sh "$image" "$1-full-source") \
    >"$tmp/out" 2>"$tmp/err" || rc=$?
}

field() {
  jq -r "$2" "$registry/$1-full-source"
}

# assert_published TAG MSG: the script succeeded, TAG names the release's own
# commit, and stdout is the digest of TAG's manifest.
assert_published() {
  assert_eq 0 "$rc" "$2: exit"
  assert_eq "$(git -C "$repo" rev-parse HEAD)" "$(field "$1" '.annotations["io.sq.packaging-revision"]')" \
    "$2: packaging revision"
  assert_eq "sha256:$(shasum -a 256 <"$registry/$1-full-source" | cut -d' ' -f1)" "$(cat "$tmp/out")" "$2: stdout"
}

assert_packed() {
  assert_published "$1" "$2"
  assert_eq 1 "$(wc -l <"$tmp/clones" | tr -d ' ')" "$2: clones"
  assert_eq "artifact $1-full-source" "$(cat "$tmp/writes")" "$2: writes"
}

# assert_reused TAG LAYER MSG: TAG was published with LAYER, without a clone.
assert_reused() {
  assert_published "$1" "$3"
  assert_eq "" "$(cat "$tmp/clones")" "$3: clones"
  assert_eq "manifest $1-full-source" "$(cat "$tmp/writes")" "$3: writes"
  assert_eq "$2" "$(field "$1" '.layers[0].digest')" "$3: layer"
}

# assert_failed MSG ERROR: the script failed without cloning or publishing, and
# reported ERROR.
assert_failed() {
  [ "$rc" -ne 0 ] || fail "$1: expected a failure"
  assert_eq "" "$(cat "$tmp/out")" "$1: stdout"
  assert_eq "" "$(cat "$tmp/clones")" "$1: clones"
  assert_eq "" "$(cat "$tmp/writes")" "$1: writes"
  grep -qF "$2" "$tmp/err" || fail "$1: want an error with [$2]"
}

test_first_archive_is_packed() {
  run v1.9.0
  assert_packed v1.9.0 "first archive"
}

test_unchanged_inputs_reuse_archive() {
  local without_commit='del(.annotations["io.sq.packaging-revision"])'
  seed v1.9.0 "$layer_a"
  # Neither another tool's pin nor another file is an input.
  edit_pins '.yq.version = "2"'
  echo "notes" >"$repo/packages/docker/README.md"
  release v1.10.0
  run v1.10.0
  assert_reused v1.10.0 "$layer_a" "unchanged"
  assert_eq "$(field v1.9.0 "$without_commit")" "$(field v1.10.0 "$without_commit")" "unchanged: rest of the manifest"

  # An archive that was itself reused can be reused again.
  : >"$tmp/writes"
  release v1.10.1
  run v1.10.1
  assert_reused v1.10.1 "$layer_a" "reused twice"
}

test_changed_input_is_packed() {
  seed v1.9.0 "$layer_a"
  case "$1" in
    pins) edit_pins '.clickhouse.version = "1.2.3.5"' ;;
    relink) echo "More" >>"$repo/packages/docker/clickhouse-relink.md" ;;
    build) echo "true" >>"$repo/packages/docker/build-clickhouse-from-source.sh" ;;
    license) echo "Extra" >"$repo/packages/docker/licenses/clickhouse/libfake/EXTRA" ;;
    script) echo "# Changed." >>"$repo/scripts/publish-clickhouse-source.sh" ;;
    *) fail "unknown input $1" ;;
  esac
  release v1.10.0
  run v1.10.0
  assert_packed v1.10.0 "changed $1"
}

test_newest_earlier_archive_is_used() {
  seed v1.9.0 "$layer_a"
  release v1.10.0
  seed v1.10.0 "$layer_b"
  # v1.10.1 never published an archive. v1.11.0 is later than the release.
  release v1.10.1
  release v1.11.0
  seed v1.11.0 "$layer_a"
  release v1.10.2
  run v1.10.2
  assert_reused v1.10.2 "$layer_b" "newest earlier"
}

test_only_newest_earlier_archive_is_compared() {
  # The archive before a change that was later undone isn't considered.
  seed v1.9.0 "$layer_a"
  edit_pins '.clickhouse.version = "1.2.3.5"'
  release v1.10.0
  seed v1.10.0 "$layer_b"
  edit_pins '.clickhouse.version = "1.2.3.4"'
  release v1.10.1
  run v1.10.1
  assert_packed v1.10.1 "undone change"
}

test_unknown_commit_is_packed() {
  seed v1.9.0 "$layer_a" "$(printf '0%.0s' {1..40})"
  release v1.10.0
  run v1.10.0
  assert_packed v1.10.0 "unknown commit"
}

# The argument is a jq filter that spoils the earlier manifest.
test_unexpected_manifest_is_packed() {
  seed v1.9.0 "$layer_a"
  jq -c "$1" "$registry/v1.9.0-full-source" >"$tmp/manifest"
  mv "$tmp/manifest" "$registry/v1.9.0-full-source"
  release v1.10.0
  run v1.10.0
  assert_packed v1.10.0 "manifest with $1"
}

# The argument is the VERB.TAG that fails.
test_registry_error_fails() {
  seed v1.9.0 "$layer_a"
  release v1.10.0
  touch "$tmp/fail.$1-full-source"
  run v1.10.0
  assert_failed "error on $1" "connection refused"
}

test_tag_list_error_fails() {
  seed v1.9.0 "$layer_a"
  release v1.10.0
  touch "$tmp/fail.git-tag"
  run v1.10.0
  assert_failed "error listing tags" "can't list tags"
}

test_rerun_reuses_own_tag() {
  seed v1.9.0 "$layer_a"
  release v1.10.0
  seed v1.10.0 "$layer_b"
  # The earlier release isn't even looked up.
  touch "$tmp/fail.head.v1.9.0-full-source"
  run v1.10.0
  assert_published v1.10.0 "rerun"
  assert_eq "" "$(cat "$tmp/clones")" "rerun: clones"
  assert_eq "" "$(cat "$tmp/writes")" "rerun: writes"
}

test_own_tag_for_another_commit_fails() {
  release v1.10.0
  seed v1.10.0 "$layer_a" "$(git -C "$repo" rev-parse 'v1.9.0^{commit}')"
  run v1.10.0
  [ "$rc" -ne 0 ] || fail "own tag for another commit: expected a failure"
  assert_eq "" "$(cat "$tmp/writes")" "own tag for another commit: writes"
}

# start TEST [ARG]: run a case in the background.
pids=()
start() {
  (
    trap - EXIT
    setup "case${#pids[@]}"
    "$@"
  ) &
  pids+=($!)
}

start test_first_archive_is_packed
start test_unchanged_inputs_reuse_archive
for input in pins relink build license script; do
  start test_changed_input_is_packed "$input"
done
start test_newest_earlier_archive_is_used
start test_only_newest_earlier_archive_is_compared
start test_unknown_commit_is_packed
for filter in 'del(.annotations)' '.artifactType = "other"' '.layers += .layers' \
  '.layers[0].mediaType = "other"' \
  '.annotations["io.sq.packaging-revision"] = "HEAD"' \
  '.annotations["org.opencontainers.image.revision"] = "other"'; do
  start test_unexpected_manifest_is_packed "$filter"
done
for call in head.v1.10.0 head.v1.9.0 get.v1.9.0 put.v1.10.0; do
  start test_registry_error_fails "$call"
done
start test_tag_list_error_fails
start test_rerun_reuses_own_tag
start test_own_tag_for_another_commit_fails

failed=0
for pid in "${pids[@]}"; do
  wait "$pid" || failed=$((failed + 1))
done
if [ "$failed" -ne 0 ]; then
  echo "publish-clickhouse-source_test: $failed of ${#pids[@]} cases failed" >&2
  exit 1
fi
echo "publish-clickhouse-source_test: PASS (${#pids[@]} cases)"
