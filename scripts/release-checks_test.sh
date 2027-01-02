#!/usr/bin/env bash
set -euo pipefail

cd "$(dirname "$0")"
fixtures=$(mktemp -d)
trap 'rm -rf -- "$fixtures"' EXIT
export FIXTURES=$fixtures
export PATH="$fixtures:$PATH"
export TAG_HASH=aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa
export COMMIT_HASH=bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb

cat > "$fixtures/git" <<'STUB'
#!/usr/bin/env bash
set -eu
case "$*" in
  'rev-parse --verify refs/tags/v0.57.10') printf '%s\n' "$TAG_HASH" ;;
  'rev-parse --verify refs/tags/v0.57.10^{commit}') printf '%s\n' "$COMMIT_HASH" ;;
  'rev-parse --verify HEAD') printf '%s\n' "${HEAD_HASH:-$COMMIT_HASH}" ;;
  'ls-remote --exit-code --refs --tags https://github.com/neilotoole/sq.git refs/tags/v*')
    cat "$FIXTURES/tags"
    exit "${LS_REMOTE_STATUS:-0}"
    ;;
  'show refs/tags/v0.57.10:jsonschema/REVISION') printf 'rev1\n' ;;
  'show refs/tags/v0.57.10:jsonschema/revisions.json') cat "$FIXTURES/manifest.json" ;;
  *) exit 2 ;;
esac
STUB
cat > "$fixtures/gh" <<'STUB'
#!/usr/bin/env bash
set -eu
[[ $# == 11 && ${*:1:10} == 'release download v0.57.10 --repo neilotoole/sq --pattern sq-jsonschema.tar --pattern checksums.txt --dir' ]]
for asset in sq-jsonschema.tar checksums.txt; do
  if [[ -e $FIXTURES/$asset ]]; then
    cp "$FIXTURES/$asset" "${11}/$asset"
  fi
done
STUB
chmod +x "$fixtures/git" "$fixtures/gh"

expect_failure() {
  local expected=$1 output
  shift
  if output=$("$@" 2>&1); then
    printf 'Expected failure from %s (%s)\n' "$*" "$expected" >&2
    exit 1
  fi
  if [[ $output != *"$expected"* ]]; then
    printf 'Expected %s, got %s\n' "$expected" "$output" >&2
    exit 1
  fi
}

tag_lines() {
  printf '%s\trefs/tags/%s\n' "$TAG_HASH" v0.57.10
  for tag in "$@"; do
    printf '%s\trefs/tags/%s\n' "$COMMIT_HASH" "$tag"
  done
}

version=v0.57.10
tag_lines v0.57.9 v0.57.10-rc.1 vnext > "$fixtures/tags"
bash check-release-tag.sh "$version"

# A rerun of an older release and a new, unpublished higher tag both fail.
tag_lines v0.57.11 > "$fixtures/tags"
expect_failure 'v0.57.11 is higher' bash check-release-tag.sh "$version"
tag_lines v0.58.0 > "$fixtures/tags"
expect_failure 'v0.58.0 is higher' bash check-release-tag.sh "$version"
tag_lines v0.58.0-rc.1 > "$fixtures/tags"
expect_failure 'v0.58.0-rc.1 is higher' bash check-release-tag.sh "$version"
tag_lines v0.57.10+other > "$fixtures/tags"
expect_failure 'same SemVer precedence' bash check-release-tag.sh "$version"
tag_lines > "$fixtures/tags"
LS_REMOTE_STATUS=1 expect_failure 'cannot read upstream tags' bash check-release-tag.sh "$version"
HEAD_HASH=$TAG_HASH expect_failure 'HEAD does not match' bash check-release-tag.sh "$version"
printf 'truncated tag data\n' >> "$fixtures/tags"
expect_failure 'invalid upstream tag listing' bash check-release-tag.sh "$version"
printf '%s\trefs/tags/%s\n' "$COMMIT_HASH" "$version" > "$fixtures/tags"
expect_failure 'mismatched or duplicate' bash check-release-tag.sh "$version"
printf '%s\trefs/tags/%s\n' "$COMMIT_HASH" v0.57.9 > "$fixtures/tags"
expect_failure 'upstream tag v0.57.10 is missing' bash check-release-tag.sh "$version"

# The release reuses rev1, so its manifest names an earlier release as the origin.
asset=sq-jsonschema.tar
printf 'test archive\n' > "$fixtures/$asset"
size=$(wc -c < "$fixtures/$asset")
sha256=$(shasum -a 256 < "$fixtures/$asset")
sha256=${sha256%% *}
jq -n --arg name "$asset" --arg sha256 "$sha256" --argjson size "$size" \
  '{revisions: {rev1: {introduced: "v0.57.0", archive: {$name, $sha256, $size}}}}' > "$fixtures/manifest.json"
printf '%s  sq-linux.tar.gz\n%s  %s\n' "$TAG_HASH" "$sha256" "$asset" > "$fixtures/checksums.txt"
bash verify-schema-asset.sh "$version"

printf '%s *%s\n' "$sha256" "$asset" > "$fixtures/checksums.txt"
bash verify-schema-asset.sh "$version"

printf '%s  %s\n' "$sha256" "$asset" >> "$fixtures/checksums.txt"
expect_failure 'expected one matching' bash verify-schema-asset.sh "$version"
printf '%064d  %s\n' 0 "$asset" > "$fixtures/checksums.txt"
expect_failure 'expected one matching' bash verify-schema-asset.sh "$version"
printf '%s  another.tar\n' "$sha256" > "$fixtures/checksums.txt"
expect_failure 'expected one matching' bash verify-schema-asset.sh "$version"
rm -- "$fixtures/checksums.txt"
expect_failure 'missing sq-jsonschema.tar or checksums.txt' bash verify-schema-asset.sh "$version"
printf '%s  %s\n' "$sha256" "$asset" > "$fixtures/checksums.txt"

printf 'bad! archive\n' > "$fixtures/$asset"
expect_failure 'SHA-256 mismatch' bash verify-schema-asset.sh "$version"
printf 'truncated' > "$fixtures/$asset"
expect_failure 'size mismatch' bash verify-schema-asset.sh "$version"
rm -- "$fixtures/$asset"
expect_failure 'missing sq-jsonschema.tar or checksums.txt' bash verify-schema-asset.sh "$version"
printf '{"revisions":{}}\n' > "$fixtures/manifest.json"
expect_failure 'invalid manifest archive entry' bash verify-schema-asset.sh "$version"

# Local verification and the tag job must forward the same version and build tags.
cat > "$fixtures/go" <<'STUB'
#!/usr/bin/env bash
set -eu
[[ $PWD == */tools/jsonschemer && $1 == run && $2 == -tags && $3 == "$BUILD_TAGS" ]]
shift 3
printf '%s\n' "$*"
STUB
chmod +x "$fixtures/go"
export BUILD_TAGS="sqlite_vtable sqlite_stat4"
expect_failure 'set VERSION' bash release-verify.sh

# Our apt repo must have a public sqio package on both architectures.
cat > "$fixtures/curl" <<'STUB'
#!/usr/bin/env bash
set -eu
[[ $# == 5 && ${*:1:4} == '-fsSL -g --retry 3' ]]
arch=${5#'https://pkg.sq.io/apt/dists/*/*/binary-'}
cat "$FIXTURES/packages-${arch%/Packages}"
STUB
chmod +x "$fixtures/curl"
expect_failure "can't read our apt repo: https://pkg.sq.io/apt/dists/*/*/binary-all/Packages" bash check-apt-repo.sh
printf 'Package: sqio\nVersion: 0.0.1\n' > "$fixtures/packages-all"
expect_failure "can't read our apt repo: https://pkg.sq.io/apt/dists/*/*/binary-amd64/Packages" bash check-apt-repo.sh
touch "$fixtures/packages-amd64" "$fixtures/packages-arm64"
bash check-apt-repo.sh
: > "$fixtures/packages-all"
expect_failure 'no public sqio package for amd64' bash check-apt-repo.sh
printf 'Package: sqio\nVersion: 0.63.0\n' | tee "$fixtures/packages-amd64" > "$fixtures/packages-arm64"
bash check-apt-repo.sh
printf 'Package: sq\nVersion: 0.63.0\nDepends: sqio (>= 0.63.0)\n' > "$fixtures/packages-arm64"
expect_failure 'no public sqio package for arm64' bash check-apt-repo.sh
expect_failure 'no public sqio package for arm64' bash release-verify.sh "$version"
cp "$fixtures/packages-amd64" "$fixtures/packages-arm64"
[[ $(bash release-verify.sh "$version") == ". release verify $version" ]]
[[ $(bash release-verify.sh "$version" --markdown) == ". release verify $version --markdown" ]]

printf 'Release script tests passed\n'
