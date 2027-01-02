#!/usr/bin/env bash
#
# Run shell script tests in parallel, for `make lint`.
#
# Usage: run-script-tests.sh TEST...
#
# Each test must be hermetic: it keeps its files in its own temp directory. Output
# is printed one test at a time, in argument order. Every test runs even if another
# fails, and the exit status is 1 if any failed.
set -euo pipefail

if [ $# -eq 0 ]; then
  echo "usage: ${0##*/} TEST..." >&2
  exit 2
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
