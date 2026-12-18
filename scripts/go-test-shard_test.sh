#!/usr/bin/env bash
set -euo pipefail
here="$(cd "$(dirname "$0")" && pwd)"

shard() { "$here/go-test-shard.sh" "$@"; }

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

# the pins hold
s1=$(shard 1 3 <<<"$pkgs")
s2=$(shard 2 3 <<<"$pkgs")
s3=$(shard 3 3 <<<"$pkgs")
grep -qx "$m/libsq" <<<"$s1" || fail "libsq not in shard 1"
grep -qx "$m/libsq/driver" <<<"$s3" || fail "libsq/driver not in shard 3"
grep -qx "$m/cli" <<<"$s2" || fail "cli not in shard 2"
grep -qx "$m/cli/diff" <<<"$s3" || fail "cli/diff not in shard 3"

# unpinned packages are dealt round-robin in input order: the five here are
# the root, cli/output, drivers/csv, libsq/ast and libsq/files
[ "$(grep -vxE "$m/(libsq|drivers/xlsx)" <<<"$s1")" = "$m
$m/libsq/ast" ] || fail "unexpected unpinned packages in shard 1: $s1"
[ "$(grep -vxE "$m/(cli|drivers/json)" <<<"$s2")" = "$m/cli/output
$m/libsq/files" ] || fail "unexpected unpinned packages in shard 2: $s2"
[ "$(grep -vxE "$m/(cli/diff|libsq/driver|drivers/sqlite3|drivers/duckdb)" <<<"$s3")" = "$m/drivers/csv" ] ||
  fail "unexpected unpinned packages in shard 3: $s3"

# Windows CRLF input is accepted and the CR is stripped
crlf=$(printf '%s\r\n' "$m/cli" "$m/libsq" | shard 2 3)
[ "$crlf" = "$m/cli" ] || fail "CRLF input not handled: $(od -c <<<"$crlf")"

# a missing trailing newline still counts the last line
[ "$(printf '%s' "$m/cli" | shard 2 3)" = "$m/cli" ] || fail "last line without newline dropped"

# one shard takes everything, pins included
[ "$(shard 1 1 <<<"$pkgs")" = "$pkgs" ] || fail "1 shard doesn't return all packages"

# two shards still partition the input, folding the pins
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
