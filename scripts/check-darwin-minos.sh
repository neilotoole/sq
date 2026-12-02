#!/usr/bin/env bash
# Verify that sq's macOS builds declare Go's minimum macOS version as their
# minimum OS version (the "minos" field of the LC_BUILD_VERSION load command).
#
# Usage:
#   check-darwin-minos.sh <binary>...
#       Check that each built binary's minimum macOS version equals Go's
#       minimum, for every architecture slice in the binary. Run by the
#       binaries-darwin release job on the GoReleaser output.
#   check-darwin-minos.sh --config <goreleaser-config>
#       Check the pins in the config without building sq: CGO_CFLAGS,
#       CGO_CXXFLAGS and CGO_LDFLAGS must each be assigned exactly once in the
#       file, as a plain env list entry ("- CGO_CFLAGS=..."), with
#       -mmacosx-version-min equal to Go's minimum, and CGO_LDFLAGS must carry
#       -Wl,-fatal_warnings. Flags in comments don't count. A second
#       assignment anywhere (e.g. a top-level env plus a build-level override,
#       or a quoted entry) fails, since GoReleaser may use either.
#       Cheap enough to run on every PR, so a Go upgrade that raises Go's
#       minimum fails its own PR instead of the next release.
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
# Must run on macOS (needs otool, lipo and a Go toolchain).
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
  if [ ! -r "$config" ] || [ ! -f "$config" ]; then
    echo "::error::$config: not a readable file"
    exit 1
  fi
fi

# archs prints the architectures in the Mach-O binary at $1, one per line.
archs() {
  lipo -archs "$1" | tr ' ' '\n' | grep -v '^$'
}

# minos prints the minimum macOS version of the $2 architecture slice of the
# binary at $1, or nothing if the slice declares none. Current toolchains
# record it as "minos" in LC_BUILD_VERSION; older ones as "version" in
# LC_VERSION_MIN_MACOSX. awk reads all of otool's output rather than exiting
# early, which could kill otool with SIGPIPE and fail the pipeline.
minos() {
  otool -arch "$2" -l "$1" | awk '
    /^ *cmd / { mode = "" }
    /^ *cmd LC_BUILD_VERSION$/ { mode = "build" }
    /^ *cmd LC_VERSION_MIN_MACOSX$/ { mode = "legacy" }
    v == "" && mode == "build" && $1 == "minos" { v = $2 }
    v == "" && mode == "legacy" && $1 == "version" { v = $2 }
    END { if (v != "") print v }
  '
}

# Build the probe with the toolchain this repo selects (go.mod), which may
# differ from the one GOTOOLCHAIN=auto would pick in the temp dir: resolve it
# here, then run that toolchain's go binary directly with GOTOOLCHAIN=local.
gobin="$(go env GOROOT)/bin/go"
goversion="$("$gobin" env GOVERSION)"

tmp="$(mktemp -d)"
trap 'rm -rf "$tmp"' EXIT

cat > "$tmp/main.go" << 'EOF'
package main

func main() {}
EOF
if ! out="$(cd "$tmp" && GOTOOLCHAIN=local "$gobin" mod init minos-probe 2>&1 \
  && GOTOOLCHAIN=local CGO_ENABLED=0 GOOS=darwin "$gobin" build -o probe . 2>&1)"; then
  echo "error: failed to build pure Go probe binary:" >&2
  echo "$out" >&2
  exit 1
fi

want="$(minos "$tmp/probe" "$(archs "$tmp/probe" | head -n 1)")"
if [ -z "$want" ]; then
  echo "error: could not read minos from pure Go probe binary" >&2
  exit 1
fi
echo "Go $goversion minimum macOS version: $want"

fail=0

if [ -n "$config" ]; then
  # The config with comments removed: whole-line comments, then inline
  # " # ..." comments. A flag that only appears in a comment doesn't count.
  stripped="$(sed -E '/^[[:space:]]*#/d; s/[[:space:]]#.*$//' "$config")"
  for envar in CGO_CFLAGS CGO_CXXFLAGS CGO_LDFLAGS; do
    # Every assignment of the envar, in any form: "- X=...", '- "X=..."',
    # or a "X: ..." mapping. There must be exactly one.
    re="(^|[^A-Za-z0-9_])${envar}[\"']?[[:space:]]*[=:]"
    all="$(printf '%s\n' "$stripped" | grep -E "$re" || true)"
    count=0
    [ -z "$all" ] || count="$(printf '%s\n' "$all" | wc -l | tr -d ' ')"
    if [ "$count" -ne 1 ]; then
      echo "::error::$config: ${envar} is assigned ${count} times, want exactly 1"
      fail=1
      continue
    fi
    # And it must be a plain list entry, e.g. "      - CGO_CFLAGS=...".
    lines="$(printf '%s\n' "$all" | grep -E "^[[:space:]]*-[[:space:]]*${envar}=" || true)"
    if [ -z "$lines" ]; then
      echo "::error::$config: ${envar} must be a plain env list entry (- ${envar}=...), got: $(printf '%s' "$all" | sed -E 's/^[[:space:]]+//')"
      fail=1
      continue
    fi
    while IFS= read -r line; do
      # Compare whole whitespace-separated flags (comments already removed).
      value="${line#*=}"
      read -r -a flags <<< "$value"
      pin=""
      fatal=false
      for flag in ${flags[@]+"${flags[@]}"}; do
        case "$flag" in
          -mmacosx-version-min=*) pin="${flag#*=}" ;;
          -Wl,-fatal_warnings) fatal=true ;;
        esac
      done
      if [ "$pin" != "$want" ]; then
        echo "::error::$config: ${envar} has -mmacosx-version-min='${pin}', want '${want}' (Go's minimum macOS version, written exactly)"
        fail=1
        continue
      fi
      if [ "$envar" = "CGO_LDFLAGS" ] && [ "$fatal" != true ]; then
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
  if ! bin_archs="$(archs "$bin" 2> /dev/null)" || [ -z "$bin_archs" ]; then
    echo "::error::$bin: not a readable Mach-O binary"
    fail=1
    continue
  fi
  # Every architecture slice must declare a minimum, and it must match.
  while IFS= read -r arch; do
    v="$(minos "$bin" "$arch" || true)"
    if [ "$v" = "$want" ]; then
      echo "ok: $bin ($arch): minos $v"
    else
      echo "::error::$bin ($arch): minimum macOS version is '${v}', want '${want}' (see .goreleaser-darwin.yml)"
      fail=1
    fi
  done <<< "$bin_archs"
done

exit "$fail"
