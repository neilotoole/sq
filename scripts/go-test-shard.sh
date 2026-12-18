#!/usr/bin/env bash
#
# go-test-shard.sh SHARD COUNT
#
# Reads Go import paths (one per line, as from `go list ./...`) on stdin and
# prints the ones that belong to shard SHARD of COUNT (1-based). Every input
# package lands in exactly one shard.
#
# test-windows-full in main.yml uses this to split the Windows suite across
# parallel runners. Building the test binaries is about half of that job, so a
# shard needs a share of the packages, not just of the test time. The three
# slowest packages get a shard each, and the next few are pinned to balance
# them. The rest are dealt round-robin in input order, which keeps the build
# work even and puts a new package in some shard without anyone listing it.
#
# The pins, with each package's test time in an unsplit Windows run (run
# 50283267950, 2026-12-18): libsq 160s, cli 154s, cli/diff 142s, libsq/driver
# 52s, drivers/sqlite3 42s, drivers/xlsx 42s, drivers/duckdb 41s and
# drivers/json 35s. cli gets the lightest company: it starts within seconds and
# runs longest, so anything beside it stretches the shard.
set -euo pipefail

if [ "$#" -ne 2 ]; then
  echo "usage: $0 SHARD COUNT < packages" >&2
  exit 2
fi
shard=$1
count=$2
for arg in "$shard" "$count"; do
  # Reject a leading zero, which bash arithmetic reads as octal (08 is an
  # error), and more than three digits, which could overflow its integers.
  case "$arg" in
    '' | *[!0-9]* | 0* | ????*)
      echo "$0: SHARD and COUNT must be integers from 1 to 999, got '$arg'" >&2
      exit 2
      ;;
  esac
done
if [ "$shard" -gt "$count" ]; then
  echo "$0: SHARD must be between 1 and COUNT" >&2
  exit 2
fi

mod=github.com/neilotoole/sq

# pin PKG prints the shard (1..3) a slow package is pinned to, or nothing.
pin() {
  case "$1" in
    "$mod/libsq" | "$mod/drivers/xlsx") echo 1 ;;
    "$mod/cli" | "$mod/drivers/json") echo 2 ;;
    "$mod/cli/diff" | "$mod/libsq/driver" | "$mod/drivers/sqlite3" | "$mod/drivers/duckdb") echo 3 ;;
  esac
}

i=0
while IFS= read -r pkg || [ -n "$pkg" ]; do
  pkg=${pkg%$'\r'}
  [ -n "$pkg" ] || continue
  p=$(pin "$pkg")
  if [ -n "$p" ]; then
    # Fold the pins onto fewer shards when COUNT is below 3.
    s=$(((p - 1) % count + 1))
  else
    s=$((i % count + 1))
    i=$((i + 1))
  fi
  if [ "$s" -eq "$shard" ]; then
    echo "$pkg"
  fi
done
