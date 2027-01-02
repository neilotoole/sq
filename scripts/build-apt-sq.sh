#!/usr/bin/env bash
# Build the empty sq .deb that moves older installs to sqio, from
# packages/apt/sq/control. It only builds the file, for the tests. We published it
# once, by hand, for v0.63.0: see "The sqio .deb" in docs/RELEASING.md.
#
# Usage: scripts/build-apt-sq.sh [OUT_DIR]   (default: dist-apt)
#
# Uses dpkg-deb if there is one, or else a Debian container.

set -euo pipefail

repo_root=$(cd "$(dirname "$0")/.." && pwd)
out_dir=${1:-$repo_root/dist-apt}
mkdir -p "$out_dir"
out_dir=$(cd "$out_dir" && pwd)

if ! command -v dpkg-deb > /dev/null; then
  exec docker run --rm --user "$(id -u):$(id -g)" \
    -v "$repo_root/scripts:/sq/scripts:ro" \
    -v "$repo_root/packages/apt:/sq/packages/apt:ro" \
    -v "$out_dir:/out" \
    debian:stable-slim bash /sq/scripts/build-apt-sq.sh /out
fi

root=$(mktemp -d)
trap 'rm -rf "$root"' EXIT
chmod 0755 "$root"
install -d -m 0755 "$root/DEBIAN"
install -m 0644 "$repo_root/packages/apt/sq/control" "$root/DEBIAN/control"

version=$(sed -n 's/^Version: //p' "$root/DEBIAN/control")
deb="$out_dir/sq_${version}_all.deb"
dpkg-deb --root-owner-group -Zxz --build "$root" "$deb" > /dev/null

dpkg-deb --field "$deb"
echo
(cd "$out_dir" && sha256sum "$(basename "$deb")")
