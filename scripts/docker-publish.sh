#!/usr/bin/env bash
# Owns every registry read and write for the Docker publish jobs (gh #1457).
#
# Usage: scripts/docker-publish.sh COMMAND [ARGS]
#
# Commands:
#   resolve REF   Print "found sha256:..." if REF exists, "missing" if the
#                 registry confirms it doesn't. Exit 1 on any lookup error
#                 (a single attempt, no retry).
#   publish       --image REPO --tag TAG --commit SHA --signer-workflow PATH
#                 [--source-ref REF]
#                 Ensure REPO:TAG exists and print its digest. Reuses an
#                 existing image after reuse-check, otherwise runs GoReleaser.
#   reuse-check   --image REPO --tag TAG --digest D --commit SHA
#                 --signer-workflow PATH [--source-ref REF]
#                 Verify an existing image (labels, provenance) and print "ok".
#                 Requires GH_TOKEN.
#   copy          --src-image REPO --dst-image REPO --tag TAG --digest D
#                 Ensure DST:TAG is the image SRC@D and print D. Fails if DST:TAG
#                 already resolves to another digest.
#   promote-latest --image REPO --tag TAG --digest D [--tags-file FILE]
#                 Move REPO:latest (or REPO:full for a -full tag) to REPO@D if
#                 TAG is for the highest release and the floating tag isn't newer.
#                 Prints "promoted" or "skipped: <reason>" (both exit 0).
#                 --tags-file (one tag per line) replaces git ls-remote.
#
# Lookups have three outcomes: found, confirmed missing, and error. Only
# confirmed missing permits a write, so anything that isn't positively one of
# the first two is an error.
#
# Overridable tools (envars): REGCTL, GORELEASER, GH, GIT, SLEEP. Tuning:
# DOCKER_PUBLISH_ATTEMPTS (default 5) and DOCKER_PUBLISH_DELAY (default 10
# seconds, doubled per attempt, capped at 120).
#
# This file can be sourced (the test does) without running a command.
set -euo pipefail

REGCTL="${REGCTL:-regctl}"
GORELEASER="${GORELEASER:-goreleaser}"
GH="${GH:-gh}"
GIT="${GIT:-git}"
SLEEP="${SLEEP:-sleep}"
DOCKER_PUBLISH_ATTEMPTS="${DOCKER_PUBLISH_ATTEMPTS:-5}"
DOCKER_PUBLISH_DELAY="${DOCKER_PUBLISH_DELAY:-10}"
GITHUB_REPOSITORY="${GITHUB_REPOSITORY:-neilotoole/sq}"

usage() {
  cat >&2 <<'USAGE'
usage: docker-publish.sh COMMAND [ARGS]

commands:
  resolve REF   print "found sha256:..." or "missing"
  publish       --image REPO --tag TAG --commit SHA --signer-workflow PATH [--source-ref REF]
  reuse-check   --image REPO --tag TAG --digest D --commit SHA --signer-workflow PATH [--source-ref REF]
  copy          --src-image REPO --dst-image REPO --tag TAG --digest D
  promote-latest --image REPO --tag TAG --digest D [--tags-file FILE]
USAGE
  exit 2
}

log() {
  echo "docker-publish: $*" >&2
}

# backoff N: sleeps min(DOCKER_PUBLISH_DELAY * 2^(N-1), 120) seconds. Callers
# invoke it only when another attempt follows, so there's no sleep after the
# final attempt.
backoff() {
  local n="$1" delay="${DOCKER_PUBLISH_DELAY:-10}" i
  for ((i = 1; i < n; i++)); do
    delay=$((delay * 2))
    if [ "$delay" -ge 120 ]; then
      delay=120
      break
    fi
  done
  [ "$delay" -le 120 ] || delay=120
  log "sleeping ${delay}s before attempt $((n + 1))"
  "$SLEEP" "$delay" >/dev/null
}

# resolve_once REF: a single lookup of REF's manifest digest. Prints
# "found sha256:..." or "missing" and returns 0; on any other outcome prints a
# diagnostic to stderr, nothing to stdout, and returns 1.
#
# found:           exit 0 and the output is exactly a sha256 digest.
# confirmed missing: nonzero exit and the output contains
#                  "request failed: not found [http 404]". Not anchored at the
#                  end of the line: the real output has trailing spaces.
# error:           everything else (unauthorized, network failures, ...).
#
# Lookups rely on being logged in to the registry. Anonymous ghcr reports a
# missing tag as "unauthorized", which fails closed as an error. Logged in,
# ghcr can't tell a missing tag from a missing repository (both are the same
# 404), so the repository must already exist. Docker Hub reports a missing
# repository as "unauthorized" (an error) and a missing tag as 404.
resolve_once() {
  local ref="$1" out rc=0
  out="$("$REGCTL" manifest head "$ref" 2>&1)" || rc=$?
  if [ "$rc" -eq 0 ]; then
    if [[ "$out" =~ ^sha256:[0-9a-f]{64}$ ]]; then
      echo "found $out"
      return 0
    fi
    log "lookup of $ref: exit 0 but output is not a digest: $out"
    return 1
  fi
  if [[ "$out" == *"request failed: not found [http 404]"* ]]; then
    echo "missing"
    return 0
  fi
  log "lookup of $ref failed (exit $rc): $out"
  return 1
}

# read_labels REF: prints "revision=<v>" and "version=<v>", the OCI revision
# and version labels of REF's linux/amd64 image config. Returns 1 on error or
# if either label is empty.
read_labels() {
  local ref="$1" out rc=0 revision version variant err
  err="$(mktemp)"
  out="$("$REGCTL" image config --platform linux/amd64 "$ref" \
    --format '{{index .Config.Labels "org.opencontainers.image.revision"}} {{index .Config.Labels "org.opencontainers.image.version"}} {{with index .Config.Labels "io.sq.variant"}}{{.}}{{end}}' 2>"$err")" || rc=$?
  if [ "$rc" -ne 0 ]; then
    log "reading labels of $ref failed (exit $rc): $out$(cat "$err")"
    rm -f "$err"
    return 1
  fi
  rm -f "$err"
  read -r revision version variant <<<"$out" || true
  if [ -z "$revision" ] || [ -z "$version" ]; then
    log "labels of $ref are missing or empty: [$out]"
    return 1
  fi
  echo "revision=$revision"
  echo "version=$version"
  if [ -n "$variant" ]; then
    echo "variant=$variant"
  fi
}

# parse_flags FLAG...: sets F_IMAGE, F_TAG, F_COMMIT, F_SIGNER, F_SOURCE_REF,
# F_DIGEST, F_SRC, F_DST and F_TAGS_FILE from the --image, --tag, --commit,
# --signer-workflow, --source-ref, --digest, --src-image, --dst-image and
# --tags-file flags. Unknown flags and missing values are usage errors.
# F_SOURCE_REF defaults to refs/tags/<tag>.
parse_flags() {
  F_IMAGE="" F_TAG="" F_COMMIT="" F_SIGNER="" F_SOURCE_REF="" F_DIGEST="" F_SRC="" F_DST="" F_TAGS_FILE=""
  while [ $# -gt 0 ]; do
    [ $# -ge 2 ] || usage
    case "$1" in
      --image) F_IMAGE="$2" ;;
      --tag) F_TAG="$2" ;;
      --commit) F_COMMIT="$2" ;;
      --signer-workflow) F_SIGNER="$2" ;;
      --source-ref) F_SOURCE_REF="$2" ;;
      --digest) F_DIGEST="$2" ;;
      --src-image) F_SRC="$2" ;;
      --dst-image) F_DST="$2" ;;
      --tags-file) F_TAGS_FILE="$2" ;;
      *) usage ;;
    esac
    shift 2
  done
  [ -z "$F_SOURCE_REF" ] && F_SOURCE_REF="refs/tags/${F_TAG%-full}"
  return 0
}

# confirm_digest REF EXPECTED ATTEMPTS_LEFT: the post-write confirmation. Reads
# REF up to ATTEMPTS_LEFT times (minimum 3), retrying lookup errors with
# backoff between reads (never after the last). Returns 0 if REF resolves to
# EXPECTED. Returns 1 at once, naming both digests, if REF resolves to another
# digest or is confirmed missing (EXPECTED is the trusted value from the
# write, so a different one is a conflict, not something to retry). Returns 1
# if every read errors.
confirm_digest() {
  local ref="$1" expected="$2" left="$3" n res
  [ "$left" -ge 3 ] || left=3
  for ((n = 1; n <= left; n++)); do
    if res="$(resolve_once "$ref")"; then
      case "$res" in
        "found $expected")
          return 0
          ;;
        found\ *)
          log "$ref resolves to ${res#found } but the push reported $expected"
          return 1
          ;;
        *)
          log "$ref is missing after a push that reported $expected"
          return 1
          ;;
      esac
    fi
    [ "$n" -lt "$left" ] && backoff "$n"
  done
  log "could not confirm $ref is $expected after $left read(s)"
  return 1
}

# run_reuse_check IMAGE TAG DIGEST COMMIT SIGNER SOURCE_REF: verifies an
# existing image is the one this release would have built. Returns 0 if so.
#
# Labels must match (revision is COMMIT, version is TAG without the leading
# "v"). Then "gh attestation verify" runs with the production policy. Exit 0
# is a pass. An HTTP 404 on the attestations URL means no provenance exists
# (the image predates it), which is accepted on the strength of the labels.
# Anything else (a policy failure, HTTP 401, unrecognized output) is a failure:
# policy failure and error aren't distinguished since both stop.
run_reuse_check() {
  local image="$1" tag="$2" digest="$3" commit="$4" signer="$5" source_ref="$6"
  local labels revision version variant expected_version out rc=0
  if [ -z "${GH_TOKEN:-}" ]; then
    log "reuse-check requires GH_TOKEN"
    return 1
  fi
  labels="$(read_labels "$image@$digest")" || return 1
  revision="$(sed -n 's/^revision=//p' <<<"$labels")"
  version="$(sed -n 's/^version=//p' <<<"$labels")"
  if [ "$revision" != "$commit" ]; then
    log "$image@$digest has revision label $revision, want $commit"
    return 1
  fi
  expected_version="${tag#v}"
  expected_version="${expected_version%-full}"
  if [ "$version" != "$expected_version" ]; then
    log "$image@$digest has version label $version, want $expected_version"
    return 1
  fi
  variant="$(sed -n 's/^variant=//p' <<<"$labels")"
  if [[ "$tag" == *-full ]]; then
    [ "$variant" = full ] || { log "$image@$digest lacks the full variant label"; return 1; }
  elif [ -n "$variant" ] && [ "$variant" != slim ]; then
    log "$image@$digest is labeled $variant, want slim"
    return 1
  fi
  out="$("$GH" attestation verify "oci://$image@$digest" \
    --repo "$GITHUB_REPOSITORY" \
    --predicate-type https://slsa.dev/provenance/v1 \
    --signer-workflow "$signer" \
    --source-ref "$source_ref" \
    --source-digest "$commit" 2>&1)" || rc=$?
  if [ "$rc" -eq 0 ]; then
    log "provenance verified for $image@$digest; reusing"
    return 0
  fi
  if [[ "$out" == *"HTTP 404: Not Found (https://api.github.com/repos/"* &&
    "$out" == *"/attestations/sha256:"* ]]; then
    log "no provenance attestation for $image@$digest; accepting on labels"
    return 0
  fi
  log "provenance check of $image@$digest failed (exit $rc): $out"
  return 1
}

# check_digest_flag: returns 1 unless F_DIGEST is a full sha256 digest.
check_digest_flag() {
  if [[ ! "$F_DIGEST" =~ ^sha256:[0-9a-f]{64}$ ]]; then
    log "invalid --digest: $F_DIGEST"
    return 1
  fi
}

cmd_reuse_check() {
  parse_flags "$@"
  if [ -z "$F_IMAGE" ] || [ -z "$F_TAG" ] || [ -z "$F_DIGEST" ] || [ -z "$F_COMMIT" ] ||
    [ -z "$F_SIGNER" ]; then
    usage
  fi
  check_digest_flag || return 1
  run_reuse_check "$F_IMAGE" "$F_TAG" "$F_DIGEST" "$F_COMMIT" "$F_SIGNER" "$F_SOURCE_REF" || return 1
  echo ok
}

# artifact_digest: prints the digest of the "sq" Docker Image entry in
# dist/artifacts.json. Returns 1 if it's missing or empty.
artifact_digest() {
  local d
  d="$(jq -r '[.[] | select(.type == "Docker Image" and .extra.ID == "sq") | .extra.Digest][0] // empty' \
    dist/artifacts.json 2>/dev/null)" || d=""
  if [ -z "$d" ]; then
    log "no Docker Image digest for ID sq in dist/artifacts.json"
    return 1
  fi
  echo "$d"
}

cmd_publish() {
  parse_flags "$@"
  if [ -z "$F_IMAGE" ] || [ -z "$F_TAG" ] || [ -z "$F_COMMIT" ] || [ -z "$F_SIGNER" ]; then
    usage
  fi
  [ -z "$F_DIGEST" ] || usage
  local ref="$F_IMAGE:$F_TAG" attempts="$DOCKER_PUBLISH_ATTEMPTS" n res digest variant=slim
  [[ "$F_TAG" == *-full ]] && variant=full
  for ((n = 1; n <= attempts; n++)); do
    if ! res="$(resolve_once "$ref")"; then
      [ "$n" -lt "$attempts" ] && backoff "$n"
      continue
    fi
    if [ "$res" != missing ]; then
      digest="${res#found }"
      run_reuse_check "$F_IMAGE" "$F_TAG" "$digest" "$F_COMMIT" "$F_SIGNER" "$F_SOURCE_REF" || return 1
      echo "$digest"
      return 0
    fi
    # Confirmed missing: build and push.
    if SQ_DOCKER_IMAGE="$F_IMAGE" SQ_DOCKER_TAG="$F_TAG" SQ_DOCKER_VARIANT="$variant" \
      GORELEASER_CURRENT_TAG="${F_TAG%-full}" \
      "$GORELEASER" release --clean -f .goreleaser-docker.yml >&2; then
      digest="$(artifact_digest)" || return 1
      confirm_digest "$ref" "$digest" $((attempts - n)) || return 1
      echo "$digest"
      return 0
    fi
    log "goreleaser failed (attempt $n of $attempts)"
    [ "$n" -lt "$attempts" ] && backoff "$n"
  done
  log "giving up on $ref after $attempts attempt(s)"
  return 1
}

cmd_copy() {
  parse_flags "$@"
  if [ -z "$F_SRC" ] || [ -z "$F_DST" ] || [ -z "$F_TAG" ] || [ -z "$F_DIGEST" ]; then
    usage
  fi
  check_digest_flag || return 1
  local ref="$F_DST:$F_TAG" attempts="$DOCKER_PUBLISH_ATTEMPTS" n res
  for ((n = 1; n <= attempts; n++)); do
    if ! res="$(resolve_once "$ref")"; then
      [ "$n" -lt "$attempts" ] && backoff "$n"
      continue
    fi
    if [ "$res" != missing ]; then
      # Already there: done if it's the expected digest. A copy that failed
      # client-side but committed server-side lands here on the next attempt.
      if [ "${res#found }" = "$F_DIGEST" ]; then
        echo "$F_DIGEST"
        return 0
      fi
      log "$ref resolves to ${res#found } but $F_SRC@$F_DIGEST was to be copied"
      return 1
    fi
    # Confirmed missing: copy by digest.
    if "$REGCTL" image copy "$F_SRC@$F_DIGEST" "$ref" >&2; then
      confirm_digest "$ref" "$F_DIGEST" $((attempts - n)) || return 1
      echo "$F_DIGEST"
      return 0
    fi
    log "copy to $ref failed (attempt $n of $attempts)"
    [ "$n" -lt "$attempts" ] && backoff "$n"
  done
  log "giving up on $ref after $attempts attempt(s)"
  return 1
}

# release_tags TAGS_FILE: prints the release tags (vX.Y.Z), one per line. With
# a TAGS_FILE it reads that, otherwise "git ls-remote --tags origin", whose
# lines are "<sha><TAB>refs/tags/<name>" plus "refs/tags/<name>^{}" peeled
# duplicates for annotated tags. Returns 1 if the lookup fails.
release_tags() {
  local file="$1" raw
  if [ -n "$file" ]; then
    raw="$(cat "$file")" || return 1
  else
    raw="$("$GIT" ls-remote --tags origin)" || return 1
    raw="$(awk -F'\t' '{print $2}' <<<"$raw" | sed 's|^refs/tags/||')"
  fi
  { tr -d '\r' <<<"$raw" | grep -E '^v[0-9]+\.[0-9]+\.[0-9]+$' || true; } | sort -u
}

# promote_once IMAGE TAG DIGEST TAGS_FILE ATTEMPTS_LEFT: one full evaluation of
# the latest guard. Prints "promoted" or "skipped: <reason>" and returns 0;
# returns 1 on a fatal condition (no retry helps); returns 2 on a transient
# failure (lookup or write error) that a fresh evaluation may get past.
promote_once() {
  local image="$1" tag="$2" digest="$3" tags_file="$4" left="$5"
  local tags top res cur labels version ref="$1:latest"
  if [[ "$tag" == *-full ]]; then
    ref="$image:full"
    tag="${tag%-full}"
  fi
  if [[ ! "$tag" =~ ^v[0-9]+\.[0-9]+\.[0-9]+$ ]]; then
    echo "skipped: not a release tag"
    return 0
  fi
  tags="$(release_tags "$tags_file")" || {
    log "listing release tags failed"
    return 2
  }
  # The tag push triggered this run, so a fresh listing without it is a bad read.
  if ! grep -qxF "$tag" <<<"$tags"; then
    log "release tag listing lacks $tag"
    return 2
  fi
  top="$(sort -V <<<"$tags" | tail -n 1)"
  if [ "$top" != "$tag" ]; then
    echo "skipped: not newest"
    return 0
  fi
  res="$(resolve_once "$ref")" || return 2
  if [ "$res" = "found $digest" ]; then
    echo promoted
    return 0
  fi
  if [ "$res" != missing ]; then
    cur="${res#found }"
    labels="$(read_labels "$image@$cur")" || return 2
    version="$(sed -n 's/^version=//p' <<<"$labels")"
    if [[ ! "$version" =~ ^[0-9]+\.[0-9]+\.[0-9]+$ ]]; then
      log "$image@$cur has version label [$version], not X.Y.Z"
      return 1
    fi
    if [ "$(printf '%s\n%s\n' "$version" "${tag#v}" | sort -V | tail -n 1)" != "${tag#v}" ]; then
      echo "skipped: registry ${ref##*:} is newer"
      return 0
    fi
  fi
  if ! "$REGCTL" image copy "$image@$digest" "$ref" >&2; then
    log "write of $ref failed"
    return 2
  fi
  confirm_digest "$ref" "$digest" "$left" || return 1
  echo promoted
}

cmd_promote_latest() {
  parse_flags "$@"
  if [ -z "$F_IMAGE" ] || [ -z "$F_TAG" ] || [ -z "$F_DIGEST" ]; then
    usage
  fi
  check_digest_flag || return 1
  local attempts="$DOCKER_PUBLISH_ATTEMPTS" n rc out
  for ((n = 1; n <= attempts; n++)); do
    rc=0
    out="$(promote_once "$F_IMAGE" "$F_TAG" "$F_DIGEST" "$F_TAGS_FILE" $((attempts - n)))" || rc=$?
    case "$rc" in
      0)
        echo "$out"
        return 0
        ;;
      1) return 1 ;;
    esac
    [ "$n" -lt "$attempts" ] && backoff "$n"
  done
  log "giving up promoting $F_IMAGE:$F_TAG after $attempts attempt(s)"
  return 1
}

cmd_resolve() {
  [ $# -eq 1 ] || usage
  resolve_once "$1"
}

main() {
  [ $# -ge 1 ] || usage
  local cmd="$1"
  shift
  case "$cmd" in
    resolve) cmd_resolve "$@" ;;
    publish) cmd_publish "$@" ;;
    reuse-check) cmd_reuse_check "$@" ;;
    copy) cmd_copy "$@" ;;
    promote-latest) cmd_promote_latest "$@" ;;
    -h | --help) usage ;;
    *) usage ;;
  esac
}

if [ "${BASH_SOURCE[0]}" = "$0" ]; then
  main "$@"
fi
