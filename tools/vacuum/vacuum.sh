#!/usr/bin/env bash
# Run the Vacuum release pinned in go.mod, passing on all arguments.
#
# Downloads the prebuilt binary and caches it under cache/vacuum/. Building
# Vacuum from source instead takes about four minutes on a CI runner, for a lint
# that takes a second.
#
# go.mod is the version pin, so that Dependabot tracks it. When it bumps Vacuum,
# update the checksums below from the release's checksums.txt.

set -euo pipefail

root="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
modfile="$root/tools/vacuum/go.mod"

version="$(sed -nE 's|^[[:space:]]*(require )?github\.com/daveshanley/vacuum v([^ ]+).*|\2|p' "$modfile")"
if [[ -z "$version" ]]; then
  echo "Vacuum version not found in $modfile." >&2
  exit 1
fi

# SHA-256 digests of the v0.43.2 release archives.
case "$(uname -s):$(uname -m)" in
  Darwin:arm64)
    target=darwin_arm64
    checksum=6d72c950fc2e66002b8c8d2ecd99e4cb65caf4a0abcd8c01ecc30b0fc8dac279
    ;;
  Darwin:x86_64)
    target=darwin_x86_64
    checksum=0ff41193a3da000c8e4fa8d77b8e0e1546e768265529c6836e28603e0c6c8b5a
    ;;
  Linux:aarch64 | Linux:arm64)
    target=linux_arm64
    checksum=d78293cd4cc4a0aa63d3cb17ecb43b7d1c51870f880588206ed3f1c3c1711150
    ;;
  Linux:x86_64)
    target=linux_x86_64
    checksum=254ddc2bdf7a410d5db4956dcbba5c916bf14d6897d9788938de6d7ea2f8e2e9
    ;;
  *)
    # No pinned binary for this platform, so build from source.
    exec go tool -modfile="$modfile" vacuum "$@"
    ;;
esac

archive="vacuum_${version}_${target}.tar.gz"
# The checksum is in the path, so a changed pin never reuses an old binary.
bin_dir="$root/cache/vacuum/${version}/${target}-${checksum:0:12}"

if [[ ! -x "$bin_dir/vacuum" ]]; then
  mkdir -p "$bin_dir"
  # Keep the temporary binary on the same filesystem for an atomic rename.
  tmp_dir="$(mktemp -d "$bin_dir/install.XXXXXX")"
  trap 'rm -rf "$tmp_dir"' EXIT

  echo "Downloading Vacuum ${version} for ${target}." >&2
  curl -fsSL --retry 3 -o "$tmp_dir/$archive" \
    "https://github.com/daveshanley/vacuum/releases/download/v${version}/${archive}"

  if command -v sha256sum >/dev/null 2>&1; then
    actual="$(sha256sum < "$tmp_dir/$archive")"
  else
    actual="$(shasum -a 256 < "$tmp_dir/$archive")"
  fi
  if [[ "${actual%% *}" != "$checksum" ]]; then
    echo "Vacuum checksum mismatch for ${archive}: got ${actual%% *}, want ${checksum}." >&2
    echo "If go.mod has a new Vacuum version, update the checksums in tools/vacuum/vacuum.sh." >&2
    exit 1
  fi

  tar -xzf "$tmp_dir/$archive" -C "$tmp_dir" vacuum
  chmod +x "$tmp_dir/vacuum"
  mv -f "$tmp_dir/vacuum" "$bin_dir/vacuum"
  rm -rf "$tmp_dir"
  trap - EXIT
fi

exec "$bin_dir/vacuum" "$@"
