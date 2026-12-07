#!/usr/bin/env bash
# Runs every Go fuzz target in libsq, one after another, each for FUZZTIME
# (gh #1537). `make fuzz` and the scheduled Fuzz workflow both call it.
#
# Usage: scripts/fuzz.sh [-t FUZZTIME] [-m REGEX] [PACKAGES...]
#
#   -t FUZZTIME  how long to fuzz each target, in `go test -fuzztime` form
#                (default 1m, or the FUZZTIME envar).
#   -m REGEX     fuzz only the targets whose name matches REGEX.
#   PACKAGES     the packages to search for targets (default ./libsq/...).
#
# BUILD_TAGS (envar) is passed to `go test -tags`.
#
# `go test -fuzz` accepts one package and one target per run, so the targets
# are discovered with `go test -list` and run in a loop. The fuzz target in
# the vendored go-udiff copy is skipped: it tests that library, not sq.
#
# When a target fails, Go writes the failing input to
# <package>/testdata/fuzz/<FuzzName>/ and the script carries on with the next
# target. It exits non-zero if any target failed, after listing them.
set -euo pipefail

fuzztime="${FUZZTIME:-1m}"
match="."
while getopts "t:m:" opt; do
  case "$opt" in
    t) fuzztime="$OPTARG" ;;
    m) match="$OPTARG" ;;
    *)
      echo "usage: $0 [-t FUZZTIME] [-m REGEX] [PACKAGES...]" >&2
      exit 2
      ;;
  esac
done
shift $((OPTIND - 1))
if [ "$#" -eq 0 ]; then
  set -- ./libsq/...
fi

tags="${BUILD_TAGS:-}"
skip_pkg_re='/internal/go-udiff$'

# `go test -list` prints a package's matching test names, then an
# "ok <package> <elapsed>" line. Pair each name with its package.
listing="$(go test -tags "$tags" -list '^Fuzz' "$@")"
targets="$(printf '%s\n' "$listing" | awk -v skip="$skip_pkg_re" -v match_re="$match" '
  /^Fuzz/ { names[n++] = $1; next }
  /^ok[ \t]/ {
    if ($2 !~ skip) {
      for (i = 0; i < n; i++) {
        if (names[i] ~ match_re) { print $2, names[i] }
      }
    }
    n = 0
  }
')"

if [ -z "$targets" ]; then
  echo "No fuzz targets found in: $*" >&2
  exit 1
fi

echo "Fuzzing each target for $fuzztime:"
printf '%s\n' "$targets" | sed 's/^/  /'

failed=()
while read -r pkg name; do
  echo
  echo "==> $name ($pkg)"
  if ! go test -tags "$tags" -run '^$' -fuzz "^${name}\$" -fuzztime "$fuzztime" "$pkg"; then
    failed+=("$name ($pkg)")
  fi
done <<<"$targets"

echo
if [ "${#failed[@]}" -gt 0 ]; then
  echo "Failed fuzz targets (inputs saved under each package's testdata/fuzz/):" >&2
  printf '  %s\n' "${failed[@]}" >&2
  exit 1
fi
echo "All fuzz targets passed."
