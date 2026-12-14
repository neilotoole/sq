#!/usr/bin/env bash
# Hermetic test for assert-go-test-leaves.sh, using small `go test -json`
# fixtures written to a temp dir.
set -euo pipefail
here="$(cd "$(dirname "$0")" && pwd)"
tmp="$(mktemp -d)"
trap 'rm -rf "$tmp"' EXIT

M=github.com/neilotoole/sq
fx="$tmp/test.json"

ev() { # ev <action> <pkg> [<test>]
  if [ -n "${3:-}" ]; then
    printf '{"Action":"%s","Package":"%s/%s","Test":"%s"}\n' "$1" "$M" "$2" "$3"
  else
    printf '{"Action":"%s","Package":"%s/%s"}\n' "$1" "$M" "$2"
  fi
}

{
  ev run cli TestA
  ev run cli TestA/@sakila_dbx
  ev pass cli TestA/@sakila_dbx
  ev run cli TestA/@sakila_sl3
  ev skip cli TestA/@sakila_sl3
  ev pass cli TestA
  ev run cli TestB
  ev run cli TestB/@sakila_dbx
  ev skip cli TestB/@sakila_dbx
  ev pass cli TestB
  ev run libsq/driver TestC
  ev fail libsq/driver TestC
  ev pass cli
} >"$fx"
# Output lines carry arbitrary text (possibly secrets); they must never be echoed.
printf '{"Action":"output","Package":"%s/cli","Test":"TestA","Output":"SECRET-OUTPUT\\n"}\n' "$M" >>"$fx"

run() { "$here/assert-go-test-leaves.sh" "$fx" "$@"; }
rc() { set +e; "$@" >"$tmp/out" 2>&1; local r=$?; set -e; echo "$r"; }

fail() { echo "FAIL: $1" >&2; exit 1; }

# 1. A passed leaf exits 0.
[ "$(rc run cli:TestA/@sakila_dbx)" = 0 ] || fail "passed leaf"

# 2. Several passed leaves, including a parent, exit 0.
[ "$(rc run cli:TestA/@sakila_dbx cli:TestA)" = 0 ] || fail "multiple passed"

# 3. A skipped leaf exits 1.
[ "$(rc run cli:TestA/@sakila_sl3)" = 1 ] || fail "skipped leaf"

# 4. A passed parent whose child skipped: the child name exits 1.
[ "$(rc run cli:TestB/@sakila_dbx)" = 1 ] || fail "skipped child of passed parent"

# 5. A missing name exits 1.
[ "$(rc run cli:TestNope)" = 1 ] || fail "missing name"

# 6. A failed test exits 1.
[ "$(rc run libsq/driver:TestC)" = 1 ] || fail "failed test"

# 7. The package must match: the same test name in another package is not found.
[ "$(rc run libsq:TestA)" = 1 ] || fail "wrong package"

# 8. One bad name among good ones exits 1, and good ones are still checked.
[ "$(rc run cli:TestA/@sakila_dbx cli:TestNope)" = 1 ] || fail "mixed"

# 9. Bad usage exits 2.
[ "$(rc run)" = 2 ] || fail "no names"
[ "$(rc run notqualified)" = 2 ] || fail "malformed name"
[ "$(rc "$here/assert-go-test-leaves.sh" "$tmp/missing.json" cli:TestA)" = 2 ] || fail "missing file"

# 10. Output text is never echoed.
run cli:TestA >"$tmp/out" 2>&1 || true
if grep -q SECRET-OUTPUT "$tmp/out"; then fail "output leaked"; fi

echo "PASS"
