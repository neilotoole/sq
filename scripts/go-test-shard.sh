#!/usr/bin/env bash
#
# go-test-shard.sh SHARD COUNT
#
# Reads Go import paths (one per line, as from `go list ./...`) on stdin and
# prints the ones that belong to shard SHARD of COUNT (1-based). Every input
# package lands in exactly one shard.
#
# main.yml uses this to split a platform's Go suite across parallel runners.
# Building the test binaries is about half of each job, so a shard needs a
# share of the packages, not just of the test time.
#
# The rule is the same for every platform and shard count: deal the slow
# packages below out first, in order, then keep dealing the rest round-robin
# in input order. That keeps the slowest packages apart, evens out the build
# work, and puts a new package in some shard without anyone listing it. Each
# shard lists its slow package first, and go test starts building packages
# roughly in the order given, so the slow ones also start first. Unsplit and
# in alphabetical order, libsq didn't start until 427s into the Windows test
# step (run 50322809596); listed first in a shard, it starts at about 30s (run
# 50348020637).
#
# Tuning beyond this doesn't show up through the noise. With a hand-tuned
# table of eight pinned packages, the slowest Windows shard took 6.3 and 6.4
# minutes; with this rule, 5.1 and 7.4. The runners vary about that much from
# run to run.
#
# Slowest first, by test time in an unsplit Windows run (run 50283267950,
# 2026-12-18): libsq 160s, cli 154s, cli/diff 142s, libsq/driver 52s. Add a
# package here only if it is about as slow as these.
set -euo pipefail

if [ "$#" -ne 2 ]; then
  echo "usage: $0 SHARD COUNT < packages" >&2
  exit 2
fi
shard=$1
count=$2
for arg in "$shard" "$count"; do
  # Reject a leading zero, which bash arithmetic reads as octal (08 is an
  # error), and cap the value at three digits so a huge one can't overflow.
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
slow="$mod/libsq $mod/cli $mod/cli/diff $mod/libsq/driver"

# Read the input, dropping blank lines and the CR that go.exe adds on Windows.
pkgs=()
while IFS= read -r pkg || [ -n "$pkg" ]; do
  pkg=${pkg%$'\r'}
  [ -n "$pkg" ] || continue
  pkgs+=("$pkg")
done

# The deal order: the slow packages that are present, in the listed order,
# then every other package in input order.
order=()
for s in $slow; do
  for pkg in ${pkgs[@]+"${pkgs[@]}"}; do
    if [ "$pkg" = "$s" ]; then
      order+=("$pkg")
      break
    fi
  done
done
for pkg in ${pkgs[@]+"${pkgs[@]}"}; do
  case " $slow " in
    *" $pkg "*) ;;
    *) order+=("$pkg") ;;
  esac
done

i=0
for pkg in ${order[@]+"${order[@]}"}; do
  if [ $((i % count + 1)) -eq "$shard" ]; then
    echo "$pkg"
  fi
  i=$((i + 1))
done
