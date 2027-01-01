#!/usr/bin/env bash
# Checks that pkg.sq.io, the address of our apt and yum repos, works: that its
# certificate isn't about to expire, that it serves the same packages and
# signing keys as Gemfury's own addresses, and that the newest .deb and .rpm can
# be downloaded. See "Package repos" in docs/CI.md.
#
# Usage: scripts/check-pkg-repos.sh
#
# Needs curl, gunzip, openssl and sha256sum or shasum. All requests are public.

set -euo pipefail

readonly host=pkg.sq.io
readonly apt_url=https://$host/apt yum_url=https://$host/yum
readonly apt_fury_url=https://apt.fury.io/neilotoole yum_fury_url=https://yum.fury.io/neilotoole

# Let's Encrypt certificates last 90 days or less, and are usually renewed with
# a third of that left. With less than this, renewal has probably failed.
readonly min_cert_days=14

failures=0
ok() { echo "OK: $*"; }
fail() {
  echo "FAIL: $*" >&2
  failures=$((failures + 1))
}

# get URL: -g because the path of the apt index has asterisks.
get() { curl -fsSL -g --retry 3 --max-time 60 "$1"; }

sha256() { if command -v sha256sum > /dev/null; then sha256sum; else shasum -a 256; fi | cut -d' ' -f1; }

# apt_index URL ARCH, yum_index URL: print the list of packages.
apt_index() { get "$1/dists/*/*/binary-$2/Packages"; }
yum_index() {
  local path
  path=$(get "$1/repodata/repomd.xml" | sed -n 's/.*href="\([^"]*primary\.xml\.gz\)".*/\1/p')
  get "$1/$path" | gunzip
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
  local key fury_key
  if ! { key=$(get "$2/gpg.key") && fury_key=$(get "$3/gpg.key"); }; then
    fail "$1: can't download the signing key"
    return
  fi
  if [[ "$key" == "$fury_key" ]]; then ok "$1: same signing key"; else fail "$1: signing key differs from $3"; fi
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

check_apt() { # ARCH
  local index fury_index newest
  if ! { index=$(apt_index "$apt_url" "$1") && fury_index=$(apt_index "$apt_fury_url" "$1"); }; then
    fail "apt $1: can't download the package index"
    return
  fi
  check_same "apt $1" "$(apt_sums <<< "$index")" "$(apt_sums <<< "$fury_index")"

  # The newest version's path and checksum.
  newest=$(awk '
    /^Version: / { ver = $2 } /^Filename: / { file = $2 } /^SHA256: / { sum = $2 }
    /^$/ { if (ver) print ver, file, sum; ver = "" }
    END { if (ver) print ver, file, sum }' <<< "$index" | sort -V | tail -n 1)
  check_download "apt $1" "$apt_url/$(cut -d' ' -f2 <<< "$newest")" "$(cut -d' ' -f3 <<< "$newest")"
}

check_yum() {
  local index fury_index newest
  if ! { index=$(yum_index "$yum_url") && fury_index=$(yum_index "$yum_fury_url"); }; then
    fail "yum: can't download the package index"
    return
  fi
  check_same yum "$(yum_sums <<< "$index")" "$(yum_sums <<< "$fury_index")"

  newest=$(awk -F'"' '
    /<location / { file = $2 } /<version / { ver = $2 }
    /<checksum / { sum = $0; gsub(/.*<checksum[^>]*>|<.*/, "", sum) }
    /<\/package>/ { print ver, file, sum }' <<< "$index" | sort -V | tail -n 1)
  check_download yum "$yum_url/$(cut -d' ' -f2 <<< "$newest")" "$(cut -d' ' -f3 <<< "$newest")"
}

check_cert
check_key apt "$apt_url" "$apt_fury_url"
check_key yum "$yum_url" "$yum_fury_url"
check_apt amd64
check_apt arm64
check_yum

if ((failures > 0)); then
  echo "$failures checks failed" >&2
  exit 1
fi
echo "All checks passed"
