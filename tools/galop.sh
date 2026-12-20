#!/usr/bin/env bash
# Run the pinned galop release, which generates the SQLite DDL parser that sq uses
# (drivers/sqlite3/sqlparser/sqlite/sqlite_galop_*.go) from the same grammar as ANTLR. On the
# first run it downloads the release binary for this platform from GitHub with curl and caches it
# under cache/galop/ at the repo root. Every run verifies the binary's SHA-256, and a cached binary
# that doesn't match is downloaded again. Arguments are passed to galop.
#
# To change the version, update it and the checksums below (from the release's
# checksums-sha256.txt) and regenerate the parsers with make gen.

set -euo pipefail

version=0.16.0
platform="$(uname -s):$(uname -m)"

# SHA-256 digests of the assets on the upstream GitHub release.
case "$platform" in
  Darwin:arm64)
    asset=galop-darwin-arm64
    checksum=3bff8a334fd64c3f9ee027714cc5417e45d549464187d83357015dda109c21c5
    ;;
  Darwin:x86_64)
    asset=galop-darwin-amd64
    checksum=30574dfeff29cf326b47fb9187865b2f6de34a0a9644b3619ca6979a19ac121f
    ;;
  Linux:aarch64 | Linux:arm64)
    asset=galop-linux-arm64
    checksum=1625e33aabe7f74511a499067b5628f07fc53fb86606b416da6fd88bad84fa8f
    ;;
  Linux:x86_64)
    asset=galop-linux-amd64
    checksum=ee3f480bcf84165ef9bb41c0a4b7e586fc3608d9c6a87af754dd532d81532469
    ;;
  MINGW*:x86_64 | MSYS*:x86_64 | CYGWIN*:x86_64)
    asset=galop-windows-amd64.exe
    checksum=1369971e0b928d4e1bca8c5aa3f6944556bd3e0ff8732d98ce5356731ee2236f
    ;;
  *)
    echo "No pinned galop binary for $platform." >&2
    exit 1
    ;;
esac

cache_dir="$(dirname "${BASH_SOURCE[0]}")/../cache/galop/${version}"
bin="${cache_dir}/${asset}"

if command -v sha256sum >/dev/null 2>&1; then
  sha256_cmd=(sha256sum)
elif command -v shasum >/dev/null 2>&1; then
  sha256_cmd=(shasum -a 256)
else
  echo "Verifying the galop binary needs sha256sum or shasum, and neither is on PATH." >&2
  exit 1
fi

# Print the SHA-256 of a file, or nothing if it can't be read. Read from stdin so the output
# doesn't include the path.
sha256() {
  local sum
  sum="$("${sha256_cmd[@]}" < "$1")" || return
  printf '%s\n' "${sum%% *}"
}

if [[ ! -f "$bin" || "$(sha256 "$bin")" != "$checksum" ]]; then
  mkdir -p "$cache_dir"
  # Keep the temporary file on the same filesystem for an atomic rename.
  tmp_dir="$(mktemp -d "${cache_dir}/install.XXXXXX")"
  trap 'rm -rf "$tmp_dir"' EXIT

  echo "Downloading galop ${version} for ${platform}." >&2
  curl -fsSL --retry 3 -o "${tmp_dir}/${asset}" \
    "https://github.com/martianoff/galop/releases/download/${version}/${asset}"

  if ! actual_checksum="$(sha256 "${tmp_dir}/${asset}")"; then
    echo "Couldn't compute the SHA-256 of ${asset}." >&2
    exit 1
  fi
  if [[ "$actual_checksum" != "$checksum" ]]; then
    echo "galop checksum mismatch for ${asset}." >&2
    exit 1
  fi

  chmod +x "${tmp_dir}/${asset}"
  mv -f "${tmp_dir}/${asset}" "$bin"
  rm -rf "$tmp_dir"
  trap - EXIT
fi

exec "$bin" "$@"
