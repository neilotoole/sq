#!/usr/bin/env bash
#
# Run the test binaries in a bundle made by build-bundle.sh, each from its own
# package dir, with -test.short. Runs on the target machine; needs no Go
# toolchain.
#
# Usage: tree/scripts/compat/run-gotests.sh [pkg...]
#        (default: every package in pkgs.txt, next to this script)
#
# Writes each package's verbose log to logs/, next to this script. The
# pass/fail/skip counts are top-level tests only: a top-level test that passes
# can still contain skipped subtests (e.g. per-source subtests for server
# engines without a database).
#
# Exits 0 if every package passes, 1 otherwise. See README.md.

set -u

here="$(cd "$(dirname "$0")" && pwd)"
root="$(cd "$here/../.." && pwd)"
if [ "$#" -gt 0 ]; then
  pkgs="$*"
elif [ -f "$here/pkgs.txt" ]; then
  pkgs="$(cat "$here/pkgs.txt")"
else
  echo "no pkgs.txt: run this from a bundle made by build-bundle.sh" >&2
  exit 2
fi
mkdir -p "$here/logs"

if command -v sw_vers > /dev/null 2>&1; then
  host="$(sw_vers -productName) $(sw_vers -productVersion)"
else
  host="$(uname -sr)"
fi
echo "host: $host ($(uname -m))"

overall=0
for p in $pkgs; do
  n="$(printf '%s' "$p" | tr / _)"
  log="$here/logs/$n.log"
  if [ ! -x "$root/$p/$n.test" ]; then
    printf '%-22s missing test binary %s\n' "$p" "$p/$n.test"
    overall=1
    continue
  fi
  start=$(date +%s)
  # stdin is /dev/null: some tests check how sq handles stdin, and over ssh
  # stdin is a pipe, which sq treats as data.
  (cd "$root/$p" && "./$n.test" -test.short -test.timeout 20m -test.v < /dev/null > "$log" 2>&1)
  rc=$?
  secs=$(($(date +%s) - start))
  npass=$(grep -c -- '^--- PASS' "$log")
  nfail=$(grep -c -- '^--- FAIL' "$log")
  nskip=$(grep -c -- '^--- SKIP' "$log")
  printf '%-22s rc=%-3s %4ss  pass=%-5s fail=%-4s skip=%s\n' "$p" "$rc" "$secs" "$npass" "$nfail" "$nskip"
  [ "$rc" -eq 0 ] || overall=1
  grep -- '^--- FAIL' "$log" | head -10 | sed 's/^/    /'
done
exit "$overall"
