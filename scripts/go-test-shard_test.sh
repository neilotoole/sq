#!/usr/bin/env bash
set -euo pipefail
here="$(cd "$(dirname "$0")" && pwd)"

# SHARD_BASH picks the bash that runs the script, so the script itself can be
# tested under macOS's bash 3.2: SHARD_BASH=/bin/bash bash go-test-shard_test.sh.
shard() { "${SHARD_BASH:-bash}" "$here/go-test-shard.sh" "$@"; }

m=github.com/neilotoole/sq
pkgs="$m
$m/cli
$m/cli/diff
$m/cli/output
$m/drivers/csv
$m/drivers/duckdb
$m/drivers/json
$m/drivers/sqlite3
$m/drivers/xlsx
$m/libsq
$m/libsq/ast
$m/libsq/driver
$m/libsq/files"

fail() {
  echo "FAIL: $*" >&2
  exit 1
}

# every package lands in exactly one of three shards
all=$(for s in 1 2 3; do shard "$s" 3 <<<"$pkgs"; done | sort)
[ "$all" = "$(sort <<<"$pkgs")" ] || fail "3 shards don't partition the input"

# The slow packages are dealt first, in their listed order (libsq, cli,
# cli/diff, libsq/driver), then the rest in input order. With three shards:
#   1: libsq, libsq/driver, drivers/csv, drivers/sqlite3, libsq/files
#   2: cli, the root, drivers/duckdb, drivers/xlsx
#   3: cli/diff, cli/output, drivers/json, libsq/ast
[ "$(shard 1 3 <<<"$pkgs")" = "$m/libsq
$m/libsq/driver
$m/drivers/csv
$m/drivers/sqlite3
$m/libsq/files" ] || fail "unexpected shard 1 of 3: $(shard 1 3 <<<"$pkgs")"
[ "$(shard 2 3 <<<"$pkgs")" = "$m/cli
$m
$m/drivers/duckdb
$m/drivers/xlsx" ] || fail "unexpected shard 2 of 3: $(shard 2 3 <<<"$pkgs")"
[ "$(shard 3 3 <<<"$pkgs")" = "$m/cli/diff
$m/cli/output
$m/drivers/json
$m/libsq/ast" ] || fail "unexpected shard 3 of 3: $(shard 3 3 <<<"$pkgs")"

# with two shards, the same rule splits each pair of slow packages
s1=$(shard 1 2 <<<"$pkgs")
s2=$(shard 2 2 <<<"$pkgs")
grep -qx "$m/libsq" <<<"$s1" || fail "libsq not in shard 1 of 2"
grep -qx "$m/cli" <<<"$s2" || fail "cli not in shard 2 of 2"
grep -qx "$m/cli/diff" <<<"$s1" || fail "cli/diff not in shard 1 of 2"
grep -qx "$m/libsq/driver" <<<"$s2" || fail "libsq/driver not in shard 2 of 2"

# a slow package that isn't in the input leaves no gap in the deal
[ "$(printf '%s\n' "$m/cli" "$m/drivers/csv" | shard 1 2)" = "$m/cli" ] ||
  fail "a missing slow package shifted the deal"

# Windows CRLF input is accepted and the CR is stripped
crlf=$(printf '%s\r\n' "$m/cli" "$m/libsq" | shard 2 3)
[ "$crlf" = "$m/cli" ] || fail "CRLF input not handled: $(od -c <<<"$crlf")"

# a missing trailing newline still counts the last line
[ "$(printf '%s' "$m/cli" | shard 1 3)" = "$m/cli" ] || fail "last line without newline dropped"

# one shard takes everything
[ "$(shard 1 1 <<<"$pkgs" | sort)" = "$(sort <<<"$pkgs")" ] || fail "1 shard doesn't return all packages"

# two shards still partition the input
all=$(for s in 1 2; do shard "$s" 2 <<<"$pkgs"; done | sort)
[ "$all" = "$(sort <<<"$pkgs")" ] || fail "2 shards don't partition the input"

# bad arguments are rejected
for args in "" "1" "0 3" "4 3" "x 3" "1 0" "1 3 extra" "01 3" "1 08" "1000 3" "9223372036854775808 3"; do
  # shellcheck disable=SC2086 # split the case into separate arguments
  if shard $args </dev/null 2>/dev/null; then
    fail "accepted bad arguments: '$args'"
  fi
done
# empty arguments, which the word-split cases above can't express
if shard "" 3 </dev/null 2>/dev/null; then fail "accepted an empty SHARD"; fi
if shard 1 "" </dev/null 2>/dev/null; then fail "accepted an empty COUNT"; fi

echo "go-test-shard.sh: all tests passed"
