#!/usr/bin/env bash
# Verify that sq's macOS builds declare Go's minimum macOS version as their
# minimum OS version (the "minos" field of the LC_BUILD_VERSION load command).
#
# Usage:
#   check-darwin-minos.sh <binary>...
#       Check that each built binary's minos equals Go's minimum. Run by the
#       binaries-darwin release job on the GoReleaser output.
#   check-darwin-minos.sh --config <goreleaser-config>
#       Check that every -mmacosx-version-min=<ver> pin in the config equals
#       Go's minimum, without building sq. Cheap enough to run on every PR, so
#       a Go upgrade that raises Go's minimum fails its own PR instead of the
#       next release.
#
# sq is a cgo binary, so its final link is done by clang, which records the
# build machine's OS version as minos unless told otherwise. That silently
# raised the declared minimum of the release binaries to the runner's macOS
# version (#1435). .goreleaser-darwin.yml pins it with -mmacosx-version-min.
#
# The expected value is not hardcoded here. It is read from a pure Go binary
# built with the current toolchain: Go's own linker writes Go's minimum macOS
# version into that binary.
#
# Must run on macOS (needs otool and a Go toolchain).
set -euo pipefail

usage() {
  echo "usage: $0 <binary>... | $0 --config <goreleaser-config>" >&2
  exit 2
}

if [ "$#" -eq 0 ]; then
  usage
fi

config=""
if [ "$1" = "--config" ]; then
  if [ "$#" -ne 2 ]; then
    usage
  fi
  config="$2"
fi

# minos prints the minos value of the binary at $1.
minos() {
  otool -l "$1" | awk '/cmd LC_BUILD_VERSION/ {found=1} found && $1 == "minos" {print $2; exit}'
}

tmp="$(mktemp -d)"
trap 'rm -rf "$tmp"' EXIT

cat > "$tmp/main.go" << 'EOF'
package main

func main() {}
EOF
(cd "$tmp" && go mod init minos-probe > /dev/null 2>&1 && CGO_ENABLED=0 GOOS=darwin go build -o probe .)

want="$(minos "$tmp/probe")"
if [ -z "$want" ]; then
  echo "error: could not read minos from pure Go probe binary" >&2
  exit 1
fi
echo "Go $(go env GOVERSION) minimum macOS version: $want"

fail=0

if [ -n "$config" ]; then
  pins="$(grep -o -- '-mmacosx-version-min=[0-9.]*' "$config" | cut -d= -f2 || true)"
  if [ -z "$pins" ]; then
    echo "::error::$config: no -mmacosx-version-min pin found"
    exit 1
  fi
  while IFS= read -r pin; do
    if [ "$pin" = "$want" ]; then
      echo "ok: $config: -mmacosx-version-min=$pin"
    else
      echo "::error::$config: -mmacosx-version-min=$pin, want $want (Go's minimum macOS version)"
      fail=1
    fi
  done <<< "$pins"
  exit "$fail"
fi

for bin in "$@"; do
  got="$(minos "$bin")"
  if [ "$got" = "$want" ]; then
    echo "ok: $bin: minos $got"
  else
    echo "::error::$bin: minos is '${got}', want '${want}' (see .goreleaser-darwin.yml)"
    fail=1
  fi
done

exit "$fail"
