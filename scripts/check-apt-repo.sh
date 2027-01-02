#!/usr/bin/env bash
# Check that anyone can install the sqio package from our apt repo, on each
# architecture. Gemfury makes a new package private, so if sqio is deleted or was
# never made public, a release would leave install.sh with nothing to install on
# Debian and Ubuntu. See "The sqio .deb" in docs/RELEASING.md.

set -euo pipefail

# Print the list of packages for an architecture.
packages() {
  local index="https://pkg.sq.io/apt/dists/*/*/binary-$1/Packages"
  curl -fsSL -g --retry 3 "$index" || {
    echo "can't read our apt repo: $index" >&2
    return 1
  }
}

# apt also reads the list for "all", where a repo can put the packages that suit
# every architecture. The empty sqio 0.0.1 is one of those.
all=$(packages all)
for arch in amd64 arm64; do
  list=$(packages "$arch")
  grep -qx 'Package: sqio' <<< "$list"$'\n'"$all" || {
    echo "our apt repo has no public sqio package for $arch" >&2
    exit 1
  }
done
