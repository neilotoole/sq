#!/usr/bin/env bash
set -euo pipefail
export LC_ALL=C

fail() {
  printf 'Schema release asset: %s\n' "$*" >&2
  exit 1
}

version=${1:?set VERSION}
[[ $version =~ ^v(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)$ ]] ||
  fail "expected a stable vMAJOR.MINOR.PATCH tag"

name=sq-jsonschema.tar
ref=refs/tags/$version
revision=$(git show "$ref:jsonschema/REVISION")
[[ $revision =~ ^rev[1-9][0-9]*$ ]] || fail "invalid schema revision on $version"
record=$(git show "$ref:jsonschema/revisions.json" | jq -ser --arg revision "$revision" --arg name "$name" '
  select(length == 1) | .[0].revisions[$revision].archive
  | select(.name == $name)
  | select(.size | type == "number" and . > 0 and floor == .)
  | select(.sha256 | type == "string" and test("^[0-9a-f]{64}$"))
  | [.size, .sha256] | @tsv
') || fail "invalid manifest archive entry for $revision on $version"
IFS=$'\t' read -r size sha256 <<< "$record"

dir=$(mktemp -d)
trap 'rm -rf -- "$dir"' EXIT
gh release download "$version" --repo neilotoole/sq --pattern "$name" --pattern checksums.txt --dir "$dir"
[[ -f $dir/$name && -f $dir/checksums.txt ]] || fail "missing $name or checksums.txt on $version"

actual_size=$(wc -c < "$dir/$name")
[[ ${actual_size//[[:space:]]/} == "$size" ]] || fail "size mismatch for $name on $version"
actual_digest=$(shasum -a 256 < "$dir/$name")
[[ ${actual_digest%% *} == "$sha256" ]] || fail "SHA-256 mismatch for $name on $version"

awk -v name="$name" -v sha256="$sha256" '
  {
    filename = $2
    sub(/^\*/, "", filename)
    sub(/^\.\//, "", filename)
    if (filename == name) {
      count++
      if (NF == 2 && $1 ~ ("^" sha256 "$") && ($2 == name || $2 == "*" name)) correct++
    }
  }
  END { exit !(count == 1 && correct == 1) }
' "$dir/checksums.txt" || fail "expected one matching $name entry in checksums.txt on $version"

printf 'Verified %s and checksums.txt for %s (%s)\n' "$name" "$version" "$revision"
