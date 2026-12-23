#!/usr/bin/env bash
set -euo pipefail
export LC_ALL=C

fail() {
  printf 'Release tag check: %s\n' "$*" >&2
  exit 1
}

number='(0|[1-9][0-9]*)'
core="v$number\.$number\.$number"
prerelease_id="($number|[0-9]*[a-zA-Z-][0-9a-zA-Z-]*)"
prerelease="(-$prerelease_id(\.$prerelease_id)*)"
build='(\+[0-9a-zA-Z-]+(\.[0-9a-zA-Z-]+)*)'
version=${1:?set VERSION}
[[ $version =~ ^$core$ ]] || fail "expected a stable vMAJOR.MINOR.PATCH tag"
IFS=. read -r -a candidate <<< "${version#v}"

local_hash=$(git rev-parse --verify "refs/tags/$version") || fail "missing local tag $version"
tag_commit=$(git rev-parse --verify "refs/tags/$version^{commit}") || fail "$version does not name a commit"
head=$(git rev-parse --verify HEAD) || fail "cannot resolve HEAD"
[[ $tag_commit == "$head" ]] || fail "HEAD does not match $version"

tags=$(git ls-remote --exit-code --refs --tags https://github.com/neilotoole/sq.git 'refs/tags/v*') ||
  fail "cannot read upstream tags"
ref_line=$'^([0-9a-f]{40}|[0-9a-f]{64})\trefs/tags/(v[^[:space:]]*)$'
found=false
while IFS= read -r line; do
  [[ $line =~ $ref_line ]] || fail "invalid upstream tag listing"
  hash=${BASH_REMATCH[1]}
  tag=${BASH_REMATCH[2]}
  if [[ $tag == "$version" ]]; then
    [[ $hash == "$local_hash" && $found == false ]] || fail "mismatched or duplicate upstream tag $version"
    found=true
    continue
  fi

  [[ $tag =~ ^($core)$prerelease?$build?$ ]] || continue
  tag_core=${BASH_REMATCH[1]}
  if [[ $tag_core == "$version" ]]; then
    [[ $tag == "$version"-* ]] && continue
    fail "$tag has the same SemVer precedence as $version"
  fi

  # Compare the numeric core without integer overflow. Any prerelease with a
  # higher core still sorts above the stable candidate.
  IFS=. read -r -a upstream <<< "${tag_core#v}"
  for i in 0 1 2; do
    left=${upstream[i]}
    right=${candidate[i]}
    [[ $left != "$right" ]] || continue
    if (( ${#left} > ${#right} )) || { (( ${#left} == ${#right} )) && [[ $left > $right ]]; }; then
      fail "upstream tag $tag is higher than $version"
    fi
    break
  done
done <<< "$tags"

[[ $found == true ]] || fail "upstream tag $version is missing"
printf '%s is the highest upstream application tag\n' "$version"
