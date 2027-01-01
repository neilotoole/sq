#!/usr/bin/env bash
# Checks that pkg.sq.io, the address of our apt and yum repos, works: that its
# certificate isn't about to expire, that it serves the same packages and
# signing keys as Gemfury's own addresses, that the metadata is signed with that
# key, and that the newest .deb and .rpm can be downloaded. See "Package repos" in docs/CI.md.
#
# Usage: scripts/check-pkg-repos.sh
#
# Needs curl, gpg, gunzip, openssl and sha256sum or shasum. All requests are public.

set -euo pipefail

readonly host=pkg.sq.io
readonly apt_url=https://$host/apt yum_url=https://$host/yum
readonly apt_fury_url=https://apt.fury.io/neilotoole yum_fury_url=https://yum.fury.io/neilotoole

# Let's Encrypt certificates last 90 days or less, and are usually renewed with
# a third of that left. With less than this, renewal has probably failed.
readonly min_cert_days=14

tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT

failures=0
ok() { echo "OK: $*"; }
fail() {
  echo "FAIL: $*" >&2
  failures=$((failures + 1))
}

# get URL: -g because the path of the apt index has asterisks.
get() { curl -fsSL -g --retry 3 --retry-connrefused --max-time 60 "$1"; }

sha256() { if command -v sha256sum > /dev/null; then sha256sum; else shasum -a 256; fi | cut -d' ' -f1; }

# Download the list of packages to $tmp/NAME. Files, not variables, because the
# checksums need the exact bytes.
apt_index() { get "$1/dists/*/*/binary-$2/Packages" > "$tmp/$3"; } # URL ARCH NAME
yum_index() { # URL NAME
  get "$1/repodata/primary.xml.gz" > "$tmp/$2.gz" && gunzip -c "$tmp/$2.gz" > "$tmp/$2"
}

# Print each package's checksum, sorted, so that the order doesn't matter.
apt_sums() { sed -n 's/^SHA256: //p' | sort; }
yum_sums() { grep -o '<checksum[^>]*>[^<]*' | sort; }

check_cert() {
  local cert
  cert=$(openssl s_client -connect "$host:443" -servername "$host" < /dev/null 2> /dev/null | openssl x509) || {
    fail "can't get the certificate of $host"
    return
  }
  local expires
  expires=$(openssl x509 -noout -enddate <<< "$cert" | cut -d= -f2)
  if openssl x509 -noout -checkend $((min_cert_days * 86400)) <<< "$cert" > /dev/null; then
    ok "certificate expires on $expires"
  else
    fail "certificate expires on $expires, in less than $min_cert_days days"
  fi
}

check_key() { # NAME URL FURY_URL
  if ! { get "$2/gpg.key" > "$tmp/$1.key" && get "$3/gpg.key" > "$tmp/$1-fury.key"; }; then
    fail "$1: can't download the signing key"
    return
  fi
  if cmp -s "$tmp/$1.key" "$tmp/$1-fury.key"; then ok "$1: same signing key"; else fail "$1: signing key differs from $3"; fi
}

# check_signature NAME GPG_ARGS...: run gpg with only the key that NAME serves. It
# fails if the signature isn't by that key, or if the key has expired.
check_signature() {
  local name=$1 home=$tmp/$1-gnupg status
  shift
  mkdir -m 700 "$home"
  if gpg --homedir "$home" --batch -q --import "$tmp/$name.key" 2> "$tmp/gpg.log" &&
    status=$(gpg --homedir "$home" --batch --status-fd 1 "$@" 2> "$tmp/gpg.log") &&
    grep -q '^\[GNUPG:\] GOODSIG ' <<< "$status"; then
    ok "$name: metadata signature"
  else
    fail "$name: metadata signature: $(cat "$tmp/gpg.log")"
    return 1
  fi
}

check_sum() { # NAME FILE WANT
  if [[ -n "$3" && "$(sha256 < "$tmp/$2")" == "$3" ]]; then
    ok "$1: package index matches the signed checksum"
  else
    fail "$1: package index doesn't match the signed checksum"
  fi
}

check_same() { # NAME SUMS FURY_SUMS
  if [[ -z "$2" ]]; then
    fail "$1: no packages"
  elif [[ "$2" == "$3" ]]; then
    ok "$1: same $(wc -l <<< "$2" | tr -d ' ') packages"
  else
    fail "$1: packages differ from Gemfury's own address"
  fi
}

check_download() { # NAME URL SHA256
  local got
  got=$(get "$2" | sha256) || {
    fail "$1: can't download $2"
    return
  }
  if [[ "$got" == "$3" ]]; then ok "$1: downloaded ${2##*/}"; else fail "$1: wrong checksum for $2"; fi
}

# InRelease has the checksums of the package indexes, and is signed.
check_apt_release() {
  if ! get "$apt_url/dists/*/InRelease" > "$tmp/InRelease"; then
    fail "apt: can't download InRelease"
    return
  fi
  check_signature apt --output "$tmp/Release" --decrypt "$tmp/InRelease" || true
}

check_apt() { # ARCH
  if ! { apt_index "$apt_url" "$1" "apt-$1" && apt_index "$apt_fury_url" "$1" "apt-$1-fury"; }; then
    fail "apt $1: can't download the package index"
    return
  fi
  local want newest
  want=$(awk -v path="*/binary-$1/Packages" '
    /^[^ ]/ { sha256 = ($1 == "SHA256:") } sha256 && $3 == path { print $1 }' "$tmp/Release" || true)
  check_sum "apt $1" "apt-$1" "$want"
  check_same "apt $1" "$(apt_sums < "$tmp/apt-$1")" "$(apt_sums < "$tmp/apt-$1-fury")"

  # The newest version's path and checksum.
  newest=$(awk '
    /^Version: / { ver = $2 } /^Filename: / { file = $2 } /^SHA256: / { sum = $2 }
    /^$/ { if (ver) print ver, file, sum; ver = "" }
    END { if (ver) print ver, file, sum }' "$tmp/apt-$1" | sort -V | tail -n 1)
  check_download "apt $1" "$apt_url/$(cut -d' ' -f2 <<< "$newest")" "$(cut -d' ' -f3 <<< "$newest")"
}

# repomd.xml has the checksum of the package index, and is signed.
check_yum() {
  if ! { get "$yum_url/repodata/repomd.xml" > "$tmp/repomd.xml" &&
    get "$yum_url/repodata/repomd.xml.asc" > "$tmp/repomd.xml.asc" &&
    yum_index "$yum_url" yum-index && yum_index "$yum_fury_url" yum-index-fury; }; then
    fail "yum: can't download the repo metadata"
    return
  fi
  check_signature yum --verify "$tmp/repomd.xml.asc" "$tmp/repomd.xml" || true
  local want arch newest
  want=$(awk -F'[<>]' '
    /<data / { primary = /type="primary"/ } primary && /<checksum type="sha256">/ { print $3 }' "$tmp/repomd.xml")
  check_sum yum yum-index.gz "$want"
  check_same yum "$(yum_sums < "$tmp/yum-index")" "$(yum_sums < "$tmp/yum-index-fury")"

  for arch in x86_64 aarch64; do
    newest=$(awk -F'"' -v arch="$arch" '
      /<location / { file = $2 } /<version / { ver = $2 }
      /<arch>/ { a = $0; gsub(/.*<arch>|<.*/, "", a) }
      /<checksum / { sum = $0; gsub(/.*<checksum[^>]*>|<.*/, "", sum) }
      /<\/package>/ { if (a == arch) print ver, file, sum }' "$tmp/yum-index" | sort -V | tail -n 1)
    check_download "yum $arch" "$yum_url/$(cut -d' ' -f2 <<< "$newest")" "$(cut -d' ' -f3 <<< "$newest")"
  done
}

check_cert
check_key apt "$apt_url" "$apt_fury_url"
check_key yum "$yum_url" "$yum_fury_url"
check_apt_release
check_apt amd64
check_apt arm64
check_yum

if ((failures > 0)); then
  echo "$failures checks failed" >&2
  exit 1
fi
echo "All checks passed"
