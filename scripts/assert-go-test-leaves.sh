#!/usr/bin/env bash
# Asserts that named tests passed (not skipped) in `go test -json` output.
#
# Usage: assert-go-test-leaves.sh <test.json> <pkg>:<Test[/sub...]> ...
#
# A parent test reports "pass" when all of its children skip, so a green run
# does not show that a leaf really executed. This script checks the leaf's own
# event. <pkg> is the package path relative to the module (cli, libsq/driver),
# or a full import path; the module defaults to github.com/neilotoole/sq
# (override with ASSERT_MODULE).
#
# Exit status: 0 if every named test passed, 1 if any did not, 2 on bad usage.
# Only test names and actions are printed, never test output, which can
# contain secrets.
set -euo pipefail

if [ "$#" -lt 2 ]; then
  echo "usage: $0 <test.json> <pkg>:<Test[/sub]> ..." >&2
  exit 2
fi

file="$1"
shift
module="${ASSERT_MODULE:-github.com/neilotoole/sq}"

if [ ! -f "$file" ]; then
  echo "assert-go-test-leaves: no such file: $file" >&2
  exit 2
fi

for spec in "$@"; do
  case "$spec" in
    ?*:?*) ;;
    *)
      echo "assert-go-test-leaves: malformed name (want pkg:Test): $spec" >&2
      exit 2
      ;;
  esac
done

status=0
for spec in "$@"; do
  pkg="${spec%%:*}"
  name="${spec#*:}"
  case "$pkg" in
    github.com/*) full="$pkg" ;;
    *) full="$module/$pkg" ;;
  esac
  # The last terminal action for the test, if any. -R with fromjson? skips
  # non-JSON lines (build output).
  result="$(jq -R -r --arg pkg "$full" --arg test "$name" '
      fromjson? // empty
      | select(.Package == $pkg and .Test == $test
               and (.Action == "pass" or .Action == "fail" or .Action == "skip"))
      | .Action' "$file" | tail -n 1)"
  if [ "$result" = pass ]; then
    echo "ok   $spec"
  else
    echo "FAIL $spec (${result:-not found})"
    status=1
  fi
done
exit "$status"
