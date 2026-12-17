#!/usr/bin/env bash
# Run the same ShellCheck release locally, in CI, and in the dev container.
# Keep this launcher in .devcontainer/ so the Dockerfile can COPY it from its build context.

set -euo pipefail

version=0.12.0
platform="$(uname -s):$(uname -m)"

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
  *)
    echo "No pinned ShellCheck binary for $platform." >&2
    exit 1
    ;;
esac

release="shellcheck-v${version}"
cache_dir="${SQ_SHELLCHECK_CACHE_DIR:-$(dirname "${BASH_SOURCE[0]}")/../cache/shellcheck}"
bin_dir="${cache_dir}/${release}/${target}"

if [[ ! -x "${bin_dir}/shellcheck" ]]; then
  archive="${release}.${target}.tar.gz"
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

  tar -xOzf "${tmp_dir}/${archive}" "${release}/shellcheck" > "${tmp_dir}/shellcheck"
  chmod +x "${tmp_dir}/shellcheck"
  mv -f "${tmp_dir}/shellcheck" "${bin_dir}/shellcheck"
  rm -rf "$tmp_dir"
  trap - EXIT
fi

if [[ "${1:-}" == --print-path ]]; then
  bin_dir="$(cd "$bin_dir" && pwd)"
  printf '%s/shellcheck\n' "$bin_dir"
  exit
fi

exec "${bin_dir}/shellcheck" "$@"
