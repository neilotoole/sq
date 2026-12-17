#!/usr/bin/env bash
# Run the same ShellCheck release locally, in CI, and in the dev container.

set -euo pipefail

version=0.12.0
platform="$(uname -s):$(uname -m)"
binary=shellcheck

# SHA-256 digests of the assets on the upstream GitHub release.
case "$platform" in
  Darwin:arm64)
    target=darwin.aarch64
    checksum=c014f7e5f766d68c9ce6f2cd322f8c2b7e531dc7ad7f008b30ec76b6d606a307
    ;;
  Darwin:x86_64)
    target=darwin.x86_64
    checksum=5d7d970bb3b1f4bbc085bb832931732628969873df9e13678cd0204ab540fc65
    ;;
  Linux:aarch64 | Linux:arm64)
    target=linux.aarch64
    checksum=67c620344c90f87fe229844d537bc45499c9e6bb93efeb136d0ccf05b6f51aed
    ;;
  Linux:x86_64)
    target=linux.x86_64
    checksum=11b3672390576d2dc9d7172d52d51a90f917100b07e0f840a1a96bcc6bc9294e
    ;;
  MINGW*:x86_64 | MSYS*:x86_64 | UCRT*:x86_64)
    target=windows.x86_64
    checksum=42c9b96f4fe8a066c2895af28eb6ddfc95cc90ec17d0b7ddb8ced40237418507
    binary=shellcheck.exe
    ;;
  *)
    echo "No pinned ShellCheck binary for $platform." >&2
    exit 1
    ;;
esac

release="shellcheck-v${version}"
cache_dir="${SQ_SHELLCHECK_CACHE_DIR:-$(dirname "${BASH_SOURCE[0]}")/../cache/shellcheck}"
bin_dir="${cache_dir}/${release}/${target}"

if [[ ! -x "${bin_dir}/${binary}" ]]; then
  if [[ "$target" == windows.* ]]; then
    archive="${release}.zip"
  else
    archive="${release}.${target}.tar.gz"
  fi

  mkdir -p "$bin_dir"
  # Keep the temporary binary on the same filesystem for an atomic rename.
  tmp_dir="$(mktemp -d "${bin_dir}/install.XXXXXX")"
  trap 'rm -rf "$tmp_dir"' EXIT

  echo "Downloading ShellCheck ${version} for ${target}." >&2
  curl -fsSL --retry 3 -o "${tmp_dir}/${archive}" \
    "https://github.com/koalaman/shellcheck/releases/download/v${version}/${archive}"

  # Read from stdin so checksum output is independent of the archive path.
  if command -v sha256sum >/dev/null 2>&1; then
    actual_checksum="$(sha256sum < "${tmp_dir}/${archive}")"
  else
    actual_checksum="$(shasum -a 256 < "${tmp_dir}/${archive}")"
  fi
  if [[ "${actual_checksum%% *}" != "$checksum" ]]; then
    echo "ShellCheck checksum mismatch for ${archive}." >&2
    exit 1
  fi

  if [[ "$target" == windows.* ]]; then
    unzip -p "${tmp_dir}/${archive}" "$binary" > "${tmp_dir}/${binary}"
  else
    tar -xOzf "${tmp_dir}/${archive}" "${release}/${binary}" > "${tmp_dir}/${binary}"
  fi
  chmod +x "${tmp_dir}/${binary}"
  mv -f "${tmp_dir}/${binary}" "${bin_dir}/${binary}"
  rm -rf "$tmp_dir"
  trap - EXIT
fi

if [[ "${1:-}" == --print-path ]]; then
  if [[ "$target" == windows.* ]]; then
    cygpath -am "${bin_dir}/${binary}"
  else
    bin_dir="$(cd "$bin_dir" && pwd)"
    printf '%s/%s\n' "$bin_dir" "$binary"
  fi
  exit
fi

exec "${bin_dir}/${binary}" "$@"
