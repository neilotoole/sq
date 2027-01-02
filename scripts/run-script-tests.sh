#!/usr/bin/env bash
#
# Run shell script tests in parallel, for `make lint` and CI.
#
# Usage: run-script-tests.sh [--if-changed PATHS] TEST...
#
#   --if-changed PATHS  skip the tests if none of PATHS (space-separated files or
#                       directories, relative to the repo root) differ from the
#                       merge base with master, counting uncommitted and untracked
#                       files. If there's no merge base to compare with, as in a
#                       shallow clone, the tests run.
#
# Each test must be hermetic: it keeps its files in its own temp directory. Output
# is printed one test at a time, in argument order. Every test runs even if another
# fails, and the exit status is 1 if any failed.
set -euo pipefail

usage() {
  echo "usage: ${0##*/} [--if-changed PATHS] TEST..." >&2
  exit 2
}

# unchanged PATH...: succeeds only if git confirms that no PATH has changed.
unchanged() {
  local base untracked
  base="$(git merge-base HEAD origin/master 2>/dev/null \
    || git merge-base HEAD master 2>/dev/null)" || return 1
  git diff --quiet "$base" -- "$@" 2>/dev/null || return 1
  untracked="$(git ls-files --others --exclude-standard -- "$@")" || return 1
  [ -z "$untracked" ]
}

paths=()
if [ "${1:-}" = --if-changed ]; then
  [ $# -ge 2 ] || usage
  read -r -a paths <<<"$2"
  [ "${#paths[@]}" -gt 0 ] || usage
  shift 2
fi
[ $# -gt 0 ] || usage

if [ "${#paths[@]}" -gt 0 ] && unchanged "${paths[@]}"; then
  echo "Skipping $# script tests: no changes in ${paths[*]}"
  exit 0
fi

logs="$(mktemp -d)"
pids=()
trap 'rm -rf "$logs"' EXIT
# Background jobs ignore Ctrl-C in a non-interactive shell, so stop them here.
trap 'kill "${pids[@]}" 2>/dev/null || true; exit 130' INT TERM

for t in "$@"; do
  bash "$t" >"$logs/${#pids[@]}" 2>&1 &
  pids+=("$!")
done

failed=()
i=0
for t in "$@"; do
  rc=0
  wait "${pids[i]}" || rc=$?
  cat "$logs/$i"
  if [ "$rc" -ne 0 ]; then
    echo "FAIL: $t (exit $rc)" >&2
    failed+=("$t")
  fi
  i=$((i + 1))
done

if [ "${#failed[@]}" -gt 0 ]; then
  echo "${#failed[@]} of $# script tests failed: ${failed[*]}" >&2
  exit 1
fi
