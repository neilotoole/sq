#!/usr/bin/env bash
# Verify that .rpm packages are signed with sq's package signing key. See "The
# .rpm signing key" in docs/RELEASING.md.
#
# Usage:
#   check-rpm-signature.sh [--key FILE FINGERPRINT] <package>...
#
#   --key  check against another key, for testing
#
# GoReleaser runs this on each .rpm before it publishes anything
# (before_publish in .goreleaser.yml), because it doesn't sign, and doesn't
# fail, if the key is missing. check-pkg-repos.sh runs it on the newest .rpm in
# our yum repo.
#
# Needs gpg and rpmkeys (from rpm). The keys on this machine aren't used.
set -euo pipefail

usage() {
  echo "usage: ${0##*/} [--key FILE FINGERPRINT] <package>..." >&2
  exit 2
}

# The key that we publish at https://sq.io/package-signing-key.asc. Its
# fingerprint is also here, so that replacing the file by mistake fails the
# release.
key="$(cd "$(dirname "$0")/.." && pwd)/site/static/package-signing-key.asc"
fingerprint=0F498F79EAE1DCC08BAE025F2EED1528503DD05F

if [ "${1:-}" = --key ]; then
  [ "$#" -ge 3 ] || usage
  key="$2" fingerprint="$3"
  shift 3
fi
[ "$#" -gt 0 ] || usage

for cmd in gpg rpmkeys; do
  command -v "$cmd" >/dev/null || {
    echo "::error::$cmd isn't installed"
    exit 1
  }
done

tmp="$(mktemp -d)"
trap 'rm -rf "$tmp"' EXIT
mkdir -m 700 "$tmp/gnupg" "$tmp/rpmdb"

# One line per primary key in the file, so a second key also fails this.
got="$(gpg --homedir "$tmp/gnupg" --batch --show-keys --with-colons "$key" \
  | awk -F: '$1 == "pub" { pub = 1 } $1 == "fpr" && pub { print $10; pub = 0 }')"
if [ "$got" != "$fingerprint" ]; then
  echo "::error::$key has key ${got//$'\n'/, }, not $fingerprint"
  exit 1
fi
rpmkeys --dbpath "$tmp/rpmdb" --import "$key"

fail=0
for pkg in "$@"; do
  # The database has only our key. At the level "all", rpmkeys also fails if
  # there's no signature, which most versions of rpm otherwise accept.
  if out="$(rpmkeys --dbpath "$tmp/rpmdb" --define '_pkgverify_level all' --checksig -v "$pkg" 2>&1)"; then
    echo "ok: $pkg: signed with $fingerprint"
  else
    echo "$out"
    echo "::error::$pkg isn't signed with $fingerprint"
    fail=1
  fi
done

exit "$fail"
