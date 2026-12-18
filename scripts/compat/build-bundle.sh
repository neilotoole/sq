#!/usr/bin/env bash
#
# Build a self-contained bundle for checking sq on a machine that has no Go
# toolchain (an older macOS, a VM): an sq binary and sq's Go test binaries,
# built with the macOS release build settings, inside a copy of the source
# tree.
#
# Usage: build-bundle.sh <outdir> [pkg...]
#
# Run on macOS, from anywhere in the repo. The cgo flags and build tags are
# read from .goreleaser-darwin.yml, so the binaries are built the way the
# release binaries are. Other Go envars (e.g. GOARCH=amd64 for an Intel
# target) pass through to go build / go test -c.
#
# The default test packages are the cgo-heavy ones: SQLite, DuckDB, the
# document drivers and the CLI. Server-backed driver tests need a database
# and skip without one.
#
# Output is <outdir>/tree: "git archive HEAD" (tests read testdata relative to
# their package dir), plus tree/sq, each test binary in its package dir, and
# tree/scripts/compat/pkgs.txt. Build logs go in <outdir>. Copy tree to the
# target, then run there:
#
#   tree/scripts/compat/features.sh tree/sq
#   tree/scripts/compat/run-gotests.sh
#
# See README.md.

set -euo pipefail

if [ "$#" -lt 1 ]; then
  echo "usage: $0 <outdir> [pkg...]" >&2
  exit 2
fi
out="$1"
shift

here="$(cd "$(dirname "$0")" && pwd)"
root="$(git -C "$here" rev-parse --show-toplevel)"
config="$root/.goreleaser-darwin.yml"

if [ "$#" -gt 0 ]; then
  pkgs="$*"
else
  pkgs="drivers/sqlite3 drivers/duckdb drivers/csv drivers/json drivers/xlsx libsq libsq/driver libsq/source/mdcache testh/typetest cli cli/diff test/smoke"
fi

# Strip YAML comments, then pull the CGO_*FLAGS entries from the env list.
stripped="$(sed -E '/^[[:space:]]*#/d; s/[[:space:]]#.*$//' "$config")"
for envar in CGO_CFLAGS CGO_CXXFLAGS CGO_LDFLAGS; do
  line="$(printf '%s\n' "$stripped" | grep -E "^[[:space:]]*-[[:space:]]*${envar}=" || true)"
  if [ "$(printf '%s\n' "$line" | grep -c .)" -ne 1 ]; then
    echo "$config: expected exactly one $envar entry" >&2
    exit 1
  fi
  export "$envar=${line#*=}"
  echo "$envar=${line#*=}"
done
export CGO_ENABLED=1

# The build tags: the list items under "tags:".
tags="$(printf '%s\n' "$stripped" | awk '
  /^[[:space:]]*tags:[[:space:]]*$/ { intags = 1; next }
  intags && /^[[:space:]]*-[[:space:]]*/ { sub(/^[[:space:]]*-[[:space:]]*/, ""); printf "%s ", $0; next }
  intags { exit }
')"
tags="${tags% }"
if [ -z "$tags" ]; then
  echo "$config: no build tags found" >&2
  exit 1
fi
echo "tags: $tags"

if [ -n "$(git -C "$root" status --porcelain)" ]; then
  echo "warning: uncommitted changes. The binaries are built from the working tree, but the" >&2
  echo "         bundled tree (testdata, these scripts) comes from HEAD." >&2
fi

mkdir -p "$out"
out="$(cd "$out" && pwd)"
tree="$out/tree"
if [ -e "$tree" ]; then
  echo "$tree already exists" >&2
  exit 1
fi
mkdir "$tree"
git -C "$root" archive HEAD | tar -x -C "$tree"
printf '%s\n' "$pkgs" > "$tree/scripts/compat/pkgs.txt"

# minos prints the LC_BUILD_VERSION minos of the Mach-O binary $1.
minos() {
  otool -l "$1" | awk '/LC_BUILD_VERSION/ { f = 1 } f && $1 == "minos" { print $2; exit }'
}

failed=0

if (cd "$root" && go build -trimpath -tags "$tags" -ldflags "-s -w" -o "$tree/sq" .) > "$out/sq.build.log" 2>&1; then
  echo "built sq (minos $(minos "$tree/sq"))"
else
  echo "BUILD FAILED sq (see $out/sq.build.log)"
  tail -3 "$out/sq.build.log" | sed 's/^/    /'
  failed=1
fi

for p in $pkgs; do
  n="$(printf '%s' "$p" | tr / _)"
  log="$out/$n.build.log"
  if (cd "$root" && go test -c -tags "$tags" -o "$tree/$p/$n.test" "./$p") > "$log" 2>&1; then
    echo "built $p (minos $(minos "$tree/$p/$n.test"))"
  else
    echo "BUILD FAILED $p (see $log)"
    tail -3 "$log" | sed 's/^/    /'
    failed=1
  fi
done

du -sh "$tree"
exit "$failed"
