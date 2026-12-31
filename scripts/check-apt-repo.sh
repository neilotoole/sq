#!/usr/bin/env bash
# Check that anyone can install the sqio package from our apt repo, on each
# architecture. Gemfury makes a new package private, so if sqio is deleted or was
# never made public, a release would leave install.sh with nothing to install on
# Debian and Ubuntu. See "The sqio .deb" in docs/RELEASING.md.

set -euo pipefail

for arch in amd64 arm64; do
  index="https://apt.fury.io/neilotoole/dists/*/*/binary-$arch/Packages"
  packages=$(curl -fsSL -g --retry 3 "$index") || {
    echo "can't read our apt repo: $index" >&2
    exit 1
  }
  grep -qx 'Package: sqio' <<< "$packages" || {
    echo "our apt repo has no public sqio package for $arch: $index" >&2
    exit 1
  }
done
