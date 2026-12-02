#!/usr/bin/env bash
# Verify that sq's macOS builds declare Go's minimum macOS version as their
# minimum OS version (the "minos" field of the LC_BUILD_VERSION load command).
#
# Usage:
#   check-darwin-minos.sh <binary>...
#       Check that each built binary's minos equals Go's minimum, for every
#       architecture in the binary. Run by the binaries-darwin release job on
#       the GoReleaser output.
#   check-darwin-minos.sh --config <goreleaser-config>
#       Check the pins in the config without building sq: CGO_CFLAGS,
#       CGO_CXXFLAGS and CGO_LDFLAGS must each be set on an uncommented env
#       line with -mmacosx-version-min equal to Go's minimum, and CGO_LDFLAGS
#       must carry -Wl,-fatal_warnings. Cheap enough to run on every PR, so a
#       Go upgrade that raises Go's minimum fails its own PR instead of the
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

# minos prints the minos value of each architecture in the binary at $1, one
# per line. A universal binary has one LC_BUILD_VERSION per architecture.
minos() {
  otool -arch all -l "$1" | awk '/cmd LC_BUILD_VERSION/ {found=1} found && $1 == "minos" {print $2; found=0}'
}

# Build the probe with the toolchain this repo selects (go.mod), which may
# differ from the one GOTOOLCHAIN=auto would pick in the temp dir.
goversion="$(go env GOVERSION)"

tmp="$(mktemp -d)"
trap 'rm -rf "$tmp"' EXIT

cat > "$tmp/main.go" << 'EOF'
package main

func main() {}
EOF
if ! out="$(cd "$tmp" && go mod init minos-probe 2>&1 \
  && GOTOOLCHAIN="$goversion" CGO_ENABLED=0 GOOS=darwin go build -o probe . 2>&1)"; then
  echo "error: failed to build pure Go probe binary:" >&2
  echo "$out" >&2
  exit 1
fi

want="$(minos "$tmp/probe" | head -n 1)"
if [ -z "$want" ]; then
  echo "error: could not read minos from pure Go probe binary" >&2
  exit 1
fi
echo "Go $goversion minimum macOS version: $want"

fail=0

if [ -n "$config" ]; then
  for envar in CGO_CFLAGS CGO_CXXFLAGS CGO_LDFLAGS; do
    # Only uncommented YAML list items, e.g. "      - CGO_CFLAGS=...".
    lines="$(grep -E "^[[:space:]]*-[[:space:]]*${envar}=" "$config" || true)"
    if [ -z "$lines" ]; then
      echo "::error::$config: no uncommented ${envar}= env entry found"
      fail=1
      continue
    fi
    while IFS= read -r line; do
      pin="$(printf '%s\n' "$line" | grep -o -- '-mmacosx-version-min=[0-9.]*' | cut -d= -f2 || true)"
      if [ "$pin" != "$want" ]; then
        echo "::error::$config: ${envar} has -mmacosx-version-min='${pin}', want '${want}' (Go's minimum macOS version, written exactly)"
        fail=1
        continue
      fi
      if [ "$envar" = "CGO_LDFLAGS" ] && [[ "$line" != *"-Wl,-fatal_warnings"* ]]; then
        echo "::error::$config: CGO_LDFLAGS lacks -Wl,-fatal_warnings"
        fail=1
        continue
      fi
      echo "ok: $config: ${envar} -mmacosx-version-min=$pin"
    done <<< "$lines"
  done
  exit "$fail"
fi

for bin in "$@"; do
  if ! got="$(minos "$bin")" || [ -z "$got" ]; then
    echo "::error::$bin: could not read minos"
    fail=1
    continue
  fi
  while IFS= read -r v; do
    if [ "$v" = "$want" ]; then
      echo "ok: $bin: minos $v"
    else
      echo "::error::$bin: minos is '${v}', want '${want}' (see .goreleaser-darwin.yml)"
      fail=1
    fi
  done <<< "$got"
done

exit "$fail"
