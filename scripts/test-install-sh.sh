#!/usr/bin/env bash
# Runs a local install.sh in a container, for one test case, and checks the
# result. The test-install-sh workflow runs every case on PRs that change
# install.sh; see docs/CI.md.
#
# Usage:
#   scripts/test-install-sh.sh --list            # print the case names
#   scripts/test-install-sh.sh CASE [INSTALL_SH] # run one case
#
# INSTALL_SH defaults to the install.sh in the repo root. Docker is required.
# install.sh runs as it does for users, with /bin/sh -c "$(...)".
#
# The cases install from the real package repos (fury.io, the AUR, the
# distros), so they test install.sh against the current state of those repos.
# Where we publish the repo (apt, yum, the AUR) or the package (apk), sq must
# report the latest release's version. Right after a release, until the repos
# have it, those cases fail. The Void and Nix cases only check that sq runs:
# those packages are updated by others, some time after a release.
#
# The Arch images are amd64 only. On an arm64 machine, Docker runs them under
# emulation, which sq doesn't support, so run those cases on amd64.

# The scenarios are single-quoted: they expand in the container, not here.
# shellcheck disable=SC2016

set -euo pipefail

repo_root=$(cd "$(dirname "$0")/.." && pwd)

cases=(
  apt-ubuntu
  apt-ubuntu-22.04
  apt-debian
  apt-older-sq
  apt-newer-sq
  apt-other-sq
  apt-repo-down
  yum-fedora
  yum-rocky-9
  yum-rocky-8
  yum-amazonlinux
  yum-other-sq
  yum-repo-down
  apk-alpine
  pacman-arch
  yay-arch
  xbps-void
  nix
)

if [ "${1:-}" = "--list" ]; then
  printf '%s\n' "${cases[@]}"
  exit 0
fi

if [ $# -lt 1 ] || [ $# -gt 2 ]; then
  echo "usage: $0 --list | CASE [INSTALL_SH]" >&2
  exit 2
fi

test_case=$1
install_sh=${2:-$repo_root/install.sh}
install_sh=$(cd "$(dirname "$install_sh")" && pwd)/$(basename "$install_sh")
[ -r "$install_sh" ] || {
  echo "not readable: $install_sh" >&2
  exit 2
}

# Shell functions for the scenarios, which run in the container's /bin/sh
# (busybox on Alpine). SQ_WANT is the version sq must report: a tag such as
# v0.56.0, or "any".
helpers='
set -eu
fail() { echo "FAIL: $*" >&2; exit 1; }
ok() { echo "OK: $*"; }

# Run install.sh as a user would, with /bin/sh -c "$(curl ...)".
run_install() { /bin/sh -c "$(cat /install.sh)" < /dev/null; }

check_sq() {
  out=$(sq version) || fail "sq version: exit $?"
  case "$SQ_WANT:$out" in
    "any:sq v"*) ;;
    "$SQ_WANT:sq $SQ_WANT" | "$SQ_WANT:sq $SQ_WANT "*) ;;
    *) fail "want sq $SQ_WANT, got: $out" ;;
  esac
  ok "$out"
}

# Install, check, then run install.sh again: a rerun must succeed and leave
# the same sq.
install_twice() {
  echo "--- install"
  run_install || fail "install.sh: exit $?"
  check_sq
  echo "--- rerun"
  run_install || fail "install.sh rerun: exit $?"
  check_sq
}

# install.sh must fail without installing anything.
install_must_fail() {
  echo "--- install (must fail)"
  if run_install; then
    fail "install.sh succeeded"
  fi
  ok "install.sh failed"
}
'

# The Arch cases: install.sh refuses to run as root, and makepkg needs sudo.
arch_user='
pacman -Syu --noconfirm --needed sudo base-devel > /dev/null
useradd -m moi
echo "moi ALL=(ALL) NOPASSWD: ALL" > /etc/sudoers.d/moi
run_install() { sudo -u moi /bin/sh -c "$(cat /install.sh)" < /dev/null; }
'

# The apt cases that install a release .deb first.
deb_helpers='
export DEBIAN_FRONTEND=noninteractive
apt-get update -qq && apt-get install -y -qq curl > /dev/null
# get_deb TAG FILE: download the release .deb for TAG.
get_deb() {
  curl -fsSL -o "$2" "https://github.com/neilotoole/sq/releases/download/$1/sq_${1#v}_linux_$(dpkg --print-architecture).deb"
}
'

docker_args=()
sq_want=any

# A different "sq" is a Sequoia package (an OpenPGP tool): Debian and Ubuntu
# call it sq, Fedora sequoia-sq. Each scenario sets image and script.
case "$test_case" in
  apt-ubuntu | apt-ubuntu-22.04 | apt-debian)
    case "$test_case" in
      apt-ubuntu) image=ubuntu:latest ;;
      apt-ubuntu-22.04) image=ubuntu:22.04 ;;
      apt-debian) image=debian:stable ;;
    esac
    sq_want=latest
    script='
install_twice
[ "$(dpkg-query -W -f="\${Homepage}" sq)" = "https://sq.io" ] || fail "sq package is not ours"
ok "installed from apt.fury.io"
'
    ;;
  apt-older-sq)
    # An older release's .deb, installed by hand: install.sh must upgrade it.
    image=debian:stable
    sq_want=latest
    script="$deb_helpers"'
get_deb v0.55.0 /tmp/sq.deb
apt-get install -y -qq /tmp/sq.deb > /dev/null
ok "installed sq $(dpkg-query -W -f="\${Version}" sq)"
install_twice
apt-get upgrade -y -qq > /dev/null
check_sq
ok "apt-get upgrade kept sq"
'
    ;;
  apt-newer-sq)
    # Our .deb with a version newer than our repo's, as when a release .deb is
    # installed before the repo has it. install.sh must keep it, and a later
    # apt-get upgrade must not replace it with Sequoia, whose version (1.3.1
    # on Debian 13) is higher still. Hence 0.99.0, between the two.
    image=debian:stable
    sq_want=latest
    script="$deb_helpers"'
get_deb "$SQ_WANT" /tmp/sq.deb
dpkg-deb -R /tmp/sq.deb /tmp/deb
sed -i "s/^Version: .*/Version: 0.99.0/" /tmp/deb/DEBIAN/control
dpkg-deb -b /tmp/deb /tmp/sq-0.99.deb > /dev/null
apt-get install -y -qq /tmp/sq-0.99.deb > /dev/null
install_twice
apt-get upgrade -y -qq > /dev/null
got=$(dpkg-query -W -f="\${Version} \${Homepage}" sq)
[ "$got" = "0.99.0 https://sq.io" ] || fail "after apt-get upgrade, sq is: $got"
ok "apt-get upgrade kept sq $got"
'
    ;;
  apt-other-sq)
    image=debian:stable
    script='
export DEBIAN_FRONTEND=noninteractive
apt-get update -qq && apt-get install -y -qq sq > /dev/null
before=$(dpkg-query -W -f="\${Version} \${Homepage}" sq)
install_must_fail
[ "$(dpkg-query -W -f="\${Version} \${Homepage}" sq)" = "$before" ] || fail "Sequoia changed"
[ ! -e /etc/apt/sources.list.d/sq.list ] || fail "sq.list was written"
[ ! -e /etc/apt/preferences.d/sq ] || fail "apt pin was written"
ok "Sequoia $before kept, apt config unchanged"
'
    ;;
  apt-repo-down)
    image=debian:stable
    docker_args=(--add-host apt.fury.io:127.0.0.1)
    script='
install_must_fail
if [ "$(dpkg-query -W -f="\${db:Status-Status}" sq 2> /dev/null || true)" = installed ]; then
  fail "an sq package was installed"
fi
ok "no sq package installed"
'
    ;;
  yum-fedora | yum-rocky-9 | yum-rocky-8 | yum-amazonlinux)
    case "$test_case" in
      yum-fedora) image=fedora:latest ;;
      yum-rocky-9) image=rockylinux/rockylinux:9 ;;
      yum-rocky-8) image=rockylinux/rockylinux:8 ;;
      yum-amazonlinux) image=amazonlinux:2023 ;;
    esac
    sq_want=latest
    script='
install_twice
if rpm -q sequoia-sq > /dev/null; then fail "sequoia-sq was installed"; fi
ok "$(rpm -q sq) installed"
'
    ;;
  yum-other-sq)
    image=fedora:latest
    script='
dnf install -y -q sequoia-sq > /dev/null
before=$(rpm -q sequoia-sq)
install_must_fail
[ "$(rpm -q sequoia-sq)" = "$before" ] || fail "sequoia-sq changed"
ok "$before kept"
'
    ;;
  yum-repo-down)
    image=fedora:latest
    docker_args=(--add-host yum.fury.io:127.0.0.1)
    script='
install_must_fail
for p in sq sequoia-sq; do
  if rpm -q "$p" > /dev/null; then fail "$p was installed"; fi
done
ok "no sq package installed"
'
    ;;
  apk-alpine)
    image=alpine:latest
    sq_want=latest
    script='install_twice'
    ;;
  pacman-arch)
    image=archlinux:latest
    sq_want=latest
    script="$arch_user"'
install_twice
'
    ;;
  yay-arch)
    image=archlinux:latest
    sq_want=latest
    script="$arch_user"'
cd /tmp
curl -fsSLO https://aur.archlinux.org/cgit/aur.git/snapshot/yay-bin.tar.gz
tar -xf yay-bin.tar.gz
chown -R moi yay-bin
(cd yay-bin && sudo -u moi makepkg -si --noconfirm > /dev/null)
install_twice
'
    ;;
  xbps-void)
    image=ghcr.io/void-linux/void-glibc:latest
    script='install_twice'
    ;;
  nix)
    # A classic Nix install, with a nixpkgs channel and a nix-env profile, so
    # install.sh takes the nix-env path.
    image=nixos/nix:latest
    script='install_twice'
    ;;
  *)
    echo "unknown case: $test_case (see --list)" >&2
    exit 2
    ;;
esac

if [ "$sq_want" = latest ]; then
  # The tag that releases/latest redirects to. This needs no API token, so it
  # isn't rate limited.
  url=$(curl -fsSI -o /dev/null -w '%{redirect_url}' https://github.com/neilotoole/sq/releases/latest)
  sq_want=${url##*/}
  case "$sq_want" in
    v[0-9]*) ;;
    *)
      echo "can't find the latest release: $url" >&2
      exit 1
      ;;
  esac
fi

echo "=== $test_case: $image, want sq $sq_want"
docker run --rm ${docker_args[@]+"${docker_args[@]}"} \
  -v "$install_sh:/install.sh:ro" \
  -e SQ_WANT="$sq_want" \
  "$image" /bin/sh -c "$helpers$script"
echo "=== $test_case: PASS"
