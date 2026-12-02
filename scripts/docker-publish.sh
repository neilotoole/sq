#!/usr/bin/env bash
# Owns every registry read and write for the Docker publish jobs (gh #1457).
#
# Usage: scripts/docker-publish.sh COMMAND [ARGS]
#
# Commands:
#   resolve REF   Print "found sha256:..." if REF exists, "missing" if the
#                 registry confirms it doesn't. Exit 1 on any lookup error
#                 (a single attempt, no retry).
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
  "$SLEEP" "$delay"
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
  local ref="$1" out rc=0 revision version err
  err="$(mktemp)"
  out="$("$REGCTL" image config --platform linux/amd64 "$ref" \
    --format '{{index .Config.Labels "org.opencontainers.image.revision"}} {{index .Config.Labels "org.opencontainers.image.version"}}' 2>"$err")" || rc=$?
  if [ "$rc" -ne 0 ]; then
    log "reading labels of $ref failed (exit $rc): $out$(cat "$err")"
    rm -f "$err"
    return 1
  fi
  rm -f "$err"
  read -r revision version <<<"$out" || true
  if [ -z "$revision" ] || [ -z "$version" ]; then
    log "labels of $ref are missing or empty: [$out]"
    return 1
  fi
  echo "revision=$revision"
  echo "version=$version"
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
    -h | --help) usage ;;
    *) usage ;;
  esac
}

if [ "${BASH_SOURCE[0]}" = "$0" ]; then
  main "$@"
fi
