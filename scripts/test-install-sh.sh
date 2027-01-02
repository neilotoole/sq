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
# The cases install from the real package repos (pkg.sq.io, the AUR, the
# distros), so they test install.sh against the current state of those repos.
# Where we publish the repo (apt, yum, the AUR) or the package (apk), sq must
# report the latest release's version. Right after a release, until the repos
# have it, those cases fail. The Void, Nix and Homebrew cases only check that
# sq runs: those packages are updated by others, some time after a release.
#
# The apt cases are the exception. Most of them install from a local copy of our
# apt repo, which scripts/test-apt-repo/repo.py serves as pkg.sq.io, because
# they need the repo as it was before, during and after the .deb was renamed from
# sq to sqio. The cases that only install (apt-ubuntu*, apt-debian*) use the real
# repo, once the latest release is v0.63.0 or later. Before that, they use the
# local one too. Set SQ_TEST_IMAGE to run an apt case on another Debian or Ubuntu image.
#
# The Arch images are amd64 only. On an arm64 machine, Docker runs them under
# emulation, which sq doesn't support, so run those cases on amd64.
#
# Docker uses a cached image if there is one, so a local run can test an old
# ":latest". CI always pulls. Run "docker pull IMAGE" first for a current run.

# The scenarios are single-quoted: they expand in the container, not here.
# shellcheck disable=SC2016

set -euo pipefail

repo_root=$(cd "$(dirname "$0")/.." && pwd)

cases=(
  apt-ubuntu
  apt-ubuntu-22.04
  apt-debian
  apt-move-debian-12
  apt-move-debian-13
  apt-move-ubuntu-22.04
  apt-move-ubuntu-24.04
  apt-move-ubuntu-26.04
  apt-move-old-pin
  apt-move-install-sh
  apt-move-only-upgrade
  apt-deb-by-hand
  apt-older-sq
  apt-back-to-old
  apt-newer-sqio
  apt-other-sqio
  apt-held-sq
  apt-sequoia-after-debian-12
  apt-sequoia-after-debian-13
  apt-other-sq
  apt-other-sq-unpacked
  apt-repo-down
  apt-wrong-key
  apt-unusual-config
  apt-no-sqio
  apt-old-list
  apt-modernized
  apt-disk-full
  apt-interrupted
  yum-fedora
  yum-rocky-9
  yum-rocky-8
  yum-amazonlinux
  yum-amazonlinux-2
  yum-other-sq
  yum-repo-down
  yum-wrong-key
  yum-from-fury
  apk-alpine
  apk-other-sq
  apk-github-down
  pacman-arch
  pacman-other-sq
  yay-arch
  xbps-void
  xbps-other-sq
  nix
  brew-linux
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
# the same sq. The first run'"'"'s output is kept in /tmp/install.log.
install_twice() {
  echo "--- install"
  run_install > /tmp/install.log 2>&1 && st=0 || st=$?
  cat /tmp/install.log
  [ "$st" -eq 0 ] || fail "install.sh: exit $st"
  check_sq
  echo "--- rerun"
  run_install || fail "install.sh rerun: exit $?"
  check_sq
}

# install_must_fail PATTERN: install.sh must fail, with output matching the
# extended regex PATTERN, so that it fails for the reason the case is about.
install_must_fail() {
  echo "--- install (must fail)"
  run_install > /tmp/install.log 2>&1 && st=0 || st=$?
  cat /tmp/install.log
  [ "$st" -ne 0 ] || fail "install.sh succeeded"
  grep -Eq "$1" /tmp/install.log || fail "install.sh failed, but its output doesn'"'"'t match: $1"
  ok "install.sh failed: $(grep -Eo "$1" /tmp/install.log | head -n 1)"
}

# Print the package repo config, and anything that install.sh left behind, to
# compare it before and after.
repo_config() {
  for f in /etc/apt/sources.list.d/* /etc/apt/preferences.d/* /usr/share/keyrings/* /etc/yum.repos.d/* \
    /etc/apt/sources.list.d/.sq* /etc/apt/preferences.d/.sq* /usr/share/keyrings/.sq* /etc/yum.repos.d/.sq* /tmp/sq-install.*; do
    if [ -e "$f" ]; then ls -ld "$f"; fi
    if [ -f "$f" ]; then cksum "$f"; fi
  done
}

# install_must_keep_config PATTERN: install.sh must fail, as for
# install_must_fail, and leave the package repo config as it was: a working
# setup must still work, and a first install must not leave a repo that breaks
# other package manager commands.
install_must_keep_config() {
  before=$(repo_config)
  install_must_fail "$1"
  [ "$(repo_config)" = "$before" ] || fail "the repo config changed: $(repo_config)"
  ok "the repo config is unchanged"
}

# apt can'"'"'t reach pkg.sq.io, but curl can: curl ignores an apt proxy, here on
# a closed port.
block_apt() { echo "Acquire::https::Proxy::pkg.sq.io \"http://127.0.0.1:9\";" > /etc/apt/apt.conf.d/99-block-pkg; }
unblock_apt() { rm /etc/apt/apt.conf.d/99-block-pkg; }

# Nothing can reach pkg.sq.io. Docker mounts /etc/hosts, so it can'"'"'t be
# replaced, only written to.
block_hosts() { cp /etc/hosts /tmp/hosts && echo "127.0.0.1 pkg.sq.io" >> /etc/hosts; }
unblock_hosts() { cat /tmp/hosts > /etc/hosts; }
'

# The Arch cases: install.sh refuses to run as root, and makepkg needs sudo.
arch_user='
pacman -Syu --noconfirm --needed sudo base-devel > /dev/null
useradd -m moi
echo "moi ALL=(ALL) NOPASSWD: ALL" > /etc/sudoers.d/moi
run_install() { sudo -u moi /bin/sh -c "$(cat /install.sh)" < /dev/null; }
'

# The yum case that starts with an install from yum.fury.io, which install.sh used
# before v0.62.0. That address still works, so a failure at this step may mean
# that it no longer does. The apt cases have their own, old_install.
fury_helpers='
install_from_fury() {
  curl -fsSL -o /tmp/install-old.sh https://github.com/neilotoole/sq/releases/download/v0.61.0/install.sh
  /bin/sh -c "$(cat /tmp/install-old.sh)" < /dev/null > /tmp/install-old.log 2>&1 || { cat /tmp/install-old.log; fail "v0.61.0 install.sh: exit $?"; }
  check_sq
  ok "installed from fury.io"
}
'

# The apt cases. old_tag is the last release whose .deb is called sq, and fury_tag
# is the last one whose install.sh uses apt.fury.io. Before v0.58.0, install.sh
# wrote a different pin. The local repo has the .deb from old_tag, whichever
# install.sh installs it.
old_tag=v0.62.0
fury_tag=v0.61.0
install_sh_tags="v0.57.0 $fury_tag"
[ "$old_tag" = "$fury_tag" ] || install_sh_tags="$install_sh_tags $old_tag"
apt_helpers='
export DEBIAN_FRONTEND=noninteractive
old_version='"${old_tag#v}"'
pin=/etc/apt/preferences.d/sq
sqio_pin=/etc/apt/preferences.d/sqio

# state NAME: switch the local repo to a state (see scripts/test-apt-repo/repo.py).
state() {
  curl -fsS "https://pkg.sq.io/state/$1"
  apt-get update -qq
  echo "--- repo state: $1"
}
need_curl() { apt-get update -qq && apt-get install -y -qq curl > /dev/null 2>&1; }

# debs: the installed sq and sqio packages, as "sq=1.2.3 sqio=1.2.3".
debs() {
  dpkg-query -W -f="\${db:Status-Status} \${Package}=\${Version}\n" sq sqio 2> /dev/null |
    sed -n "s/^installed //p" | sort | tr "\n" " " | sed "s/ \$//"
}
want_debs() { [ "$(debs)" = "$1" ] || fail "want packages: $1; got: $(debs)"; ok "packages: $1"; }
want_sq() {
  out=$(sq version) || fail "sq version: exit $?"
  case "$out" in "sq v$1" | "sq v$1 "*) ok "$out" ;; *) fail "want sq v$1, got: $out" ;; esac
}
want_sequoia() {
  [ "$(dpkg-query -W -f="\${db:Status-Status} \${Homepage}" sq)" = "installed https://sequoia-pgp.org/" ] ||
    fail "Sequoia is not installed: $(debs)"
  # Older versions of Sequoia only have --version, and newer ones only "version".
  { sq version || sq --version; } 2>&1 | grep -qi sequoia || fail "sq is not Sequoia"
  if dpkg-query -W -f="\${db:Status-Status}" sqio 2> /dev/null | grep -qx installed; then fail "sqio is still installed"; fi
  ok "Sequoia is installed: $(debs)"
}

# want_moved VERSION: what install.sh must leave behind. A cleanup or a full
# upgrade must then change nothing.
want_moved() {
  want_debs "sqio=$1"
  apt-mark showmanual | grep -qx sqio || fail "sqio is not marked as manually installed"
  printf "Package: sq\nPin: origin %s\nPin-Priority: -2\n\n" pkg.sq.io apt.fury.io | sed "\$d" > /tmp/want_pin
  grep -v "^Explanation:" "$pin" | cmp -s - /tmp/want_pin || fail "unexpected pin: $(cat "$pin")"
  printf "Package: sqio\nPin: origin %s\nPin-Priority: 501\n\n" pkg.sq.io apt.fury.io | sed "\$d" > /tmp/want_pin
  grep -v "^Explanation:" "$sqio_pin" | cmp -s - /tmp/want_pin || fail "unexpected pin: $(cat "$sqio_pin")"
  apt-get update > /tmp/update.log 2>&1 || { cat /tmp/update.log; fail "apt-get update"; }
  grep -q "https://pkg.sq.io/apt " /tmp/update.log || { cat /tmp/update.log; fail "apt does not use pkg.sq.io"; }
  if grep -Eq "fury\.io|configured multiple times" /tmp/update.log; then cat /tmp/update.log; fail "apt still uses the old address, or has our repo twice"; fi
  upgrade_all
  apt-get autoremove -y -qq > /dev/null
  want_debs "sqio=$1"
}

# apt upgrade, which can install new packages, and then a full upgrade, which
# can also remove them.
upgrade_all() {
  apt upgrade -y > /tmp/upgrade.log 2>&1 || { cat /tmp/upgrade.log; fail "apt upgrade"; }
  apt-get dist-upgrade -y > /tmp/upgrade.log 2>&1 || { cat /tmp/upgrade.log; fail "apt-get dist-upgrade"; }
}

# install.sh must succeed, without the message about the new package name.
apt_install() {
  run_install > /tmp/install.log 2>&1 && st=0 || st=$?
  cat /tmp/install.log
  [ "$st" -eq 0 ] || fail "install.sh: exit $st"
  no_message
}
no_message() {
  if grep -q "The apt package for sq" /tmp/install.log; then fail "unexpected message about the new name"; fi
  ok "no message about the new name"
}

# Our old package is installed: install.sh must only say how to switch to sqio. The
# message goes to stderr, so that it shows when stdout is sent elsewhere.
must_stop() {
  before=$(repo_config; debs)
  echo "--- install (must stop)"
  run_install > /tmp/install.out 2> /tmp/install.log && st=0 || st=$?
  cat /tmp/install.out /tmp/install.log
  [ "$st" -eq 1 ] || fail "install.sh: exit $st, want 1"
  while read -r line; do
    grep -qxF "$line" /tmp/install.log || grep -qxF "     $line" /tmp/install.log || fail "not in the message: $line"
  done <<"EOF"
The apt package for sq, the data wrangler from https://sq.io, is now
sudo apt remove sq
sudo /bin/sh -c "$(curl -fsSL https://sq.io/install.sh)"
More: https://sq.io/docs/install/other#sqio
EOF
  if grep -q "$(printf "\033")" /tmp/install.log; then fail "color codes in output that isn'"'"'t a terminal"; fi
  [ "$(repo_config; debs)" = "$before" ] || fail "the config or the packages changed: $(repo_config; debs)"
  ok "stopped, and left sq and the config alone"
}

# switch_to_sqio VERSION: follow the steps in the message.
switch_to_sqio() {
  must_stop
  apt remove -y sq
  apt_install
  want_moved "$1"
}

# old_install TAG: install sq with that release'"'"'s own install.sh.
old_install() {
  /bin/sh -c "$(cat "/old/install-$1.sh")" < /dev/null > /tmp/old-install.log 2>&1 ||
    { cat /tmp/old-install.log; fail "install.sh from $1: exit $?"; }
  want_debs "sq=$old_version"
  ok "installed with install.sh from $1"
}
'

# apt_repo is the repo that an apt case uses: "local", or empty for the real one.
# apt_state is the local repo's first state. A case can switch to another.
apt_repo=""
apt_state=old
latest_tag() {
  # The tag that releases/latest redirects to. This needs no API token, so it
  # isn't rate limited.
  local url
  url=$(curl -fsSI -o /dev/null -w '%{redirect_url}' https://github.com/neilotoole/sq/releases/latest)
  case "${url##*/}" in
    v[0-9]*) printf '%s\n' "${url##*/}" ;;
    *)
      echo "can't find the latest release: $url" >&2
      return 1
      ;;
  esac
}

docker_args=()
sq_want=any

# A different "sq" is a Sequoia package (an OpenPGP tool): Debian and Ubuntu
# call it sq, the others sequoia-sq. Each scenario sets image and script.
case "$test_case" in
  apt-ubuntu | apt-ubuntu-22.04 | apt-debian)
    case "$test_case" in
      apt-ubuntu) image=ubuntu:latest ;;
      apt-ubuntu-22.04) image=ubuntu:22.04 ;;
      apt-debian) image=debian:stable ;;
    esac
    tag=$(latest_tag)
    if [ "$(printf '%s\n' v0.63.0 "$tag" | sort -V | head -n 1)" = v0.63.0 ]; then
      sq_want=$tag
    else
      echo "$tag is from before the sqio .deb, so this uses the local apt repo"
      apt_repo=local
      apt_state=later
      sq_want=v0.64.0
    fi
    script="$apt_helpers"'
install_twice
no_message
want_moved "${SQ_WANT#v}"
'
    ;;
  apt-move-debian-12 | apt-move-debian-13 | apt-move-ubuntu-22.04 | apt-move-ubuntu-24.04 | apt-move-ubuntu-26.04)
    # An install from our repo, from before the .deb was renamed, through every
    # state of the repo. First apt moves it to sqio, and then the user switches.
    # On Debian 13 and Ubuntu 26.04, Sequoia has a higher version than ours.
    # Most people have an install from fury_tag or before, so most cases do too.
    case "$test_case" in
      apt-move-debian-13 | apt-move-ubuntu-24.04) from_tag=$old_tag ;;
      *) from_tag=$fury_tag ;;
    esac
    image=${test_case#apt-move-}
    image=${image%-*}:${image##*-}
    apt_repo=local
    script="$apt_helpers"'
need_curl
state old
old_install '"$from_tag"'
state gap
upgrade_all
want_debs "sq=$old_version"
state new
apt-get upgrade -y -qq > /dev/null
want_debs "sq=$old_version"
apt upgrade -y
want_debs "sq=0.63.0 sqio=0.63.0"
want_sq 0.63.0
upgrade_all
want_debs "sq=0.63.0 sqio=0.63.0"
state later
upgrade_all
want_debs "sq=0.63.0 sqio=0.64.0"
want_sq 0.64.0
switch_to_sqio 0.64.0
want_sq 0.64.0
apt_install
'
    ;;
  apt-move-old-pin)
    # Before v0.58.0, install.sh wrote a pin that only prefers our repo.
    image=debian:stable
    apt_repo=local
    script="$apt_helpers"'
need_curl
state old
old_install v0.57.0
state new
upgrade_all
want_debs "sq=0.63.0 sqio=0.63.0"
want_sq 0.63.0
# In a terminal, the message has red text. NO_COLOR turns that off.
red=$(printf "\033\[1;31m")
if script -qec "/bin/sh /install.sh" /dev/null < /dev/null > /tmp/tty.log; then fail "install.sh succeeded"; fi
for text in "The apt package for sq" "This installer has stopped"; do
  grep -q "^$red$text" /tmp/tty.log || { cat /tmp/tty.log; fail "not red in a terminal: $text"; }
done
if NO_COLOR=1 script -qec "/bin/sh /install.sh" /dev/null < /dev/null > /tmp/tty.log; then fail "install.sh succeeded"; fi
grep -q "^The apt package for sq" /tmp/tty.log || fail "no message"
if grep -q "$red" /tmp/tty.log; then fail "red in spite of NO_COLOR"; fi
ok "the message is red only in a terminal, and not with NO_COLOR"
switch_to_sqio 0.63.0
'
    ;;
  apt-move-install-sh)
    # An older install, from each install.sh whose config differs, can switch both
    # before the empty sq is published and after.
    image=debian:stable
    apt_repo=local
    script="$apt_helpers"'
need_curl
for s in gap new; do
  for tag in '"$install_sh_tags"'; do
    state old
    old_install "$tag"
    state "$s"
    switch_to_sqio 0.63.0
    want_sq 0.63.0
    apt-get purge -y -qq sqio > /dev/null
    rm -f "$pin" /etc/apt/sources.list.d/sq.list /usr/share/keyrings/sq.gpg "$sqio_pin" /var/lib/apt/lists/pkg.sq.io* /var/lib/apt/lists/apt.fury.io*
  done
done
'
    ;;
  apt-move-only-upgrade)
    # The command in the update notice of the last releases before the rename.
    image=debian:stable
    apt_repo=local
    script="$apt_helpers"'
need_curl
state old
old_install '"$old_tag"'
state new
apt update && apt install -y --only-upgrade sq
want_debs "sq=0.63.0 sqio=0.63.0"
want_sq 0.63.0
'
    ;;
  apt-deb-by-hand)
    # The .deb without our repo: it replaces our old .deb, with apt or dpkg. An
    # upgrade then keeps it. apt asks before it replaces Sequoia, and dpkg refuses
    # to replace a newer one.
    image=debian:stable
    apt_repo=local
    script="$apt_helpers"'
need_curl
state new
files=https://pkg.sq.io/apt/files
curl -fsS -o /tmp/old.deb "$files/old.deb"
curl -fsS -o /tmp/sqio.deb "$files/sqio_0.63.0.deb"
dpkg -i /tmp/old.deb
want_debs "sq=$old_version"
apt install -y /tmp/sqio.deb
want_debs "sqio=0.63.0"
apt-get purge -y -qq sqio > /dev/null
dpkg -i /tmp/old.deb
dpkg -i /tmp/sqio.deb
want_debs "sqio=0.63.0"
upgrade_all
want_debs "sqio=0.63.0"
want_sq 0.63.0
if dpkg -i /tmp/old.deb; then fail "installed the old .deb over sqio"; fi
want_debs "sqio=0.63.0"
apt-get remove -y -qq sqio > /dev/null
apt-get install -y -qq sq > /dev/null
want_sequoia
if dpkg -i /tmp/sqio.deb; then fail "installed sqio over Sequoia"; fi
want_sequoia
if apt install /tmp/sqio.deb < /dev/null > /tmp/apt.log 2>&1; then fail "apt replaced Sequoia without asking"; fi
grep -q "Continue?" /tmp/apt.log || { cat /tmp/apt.log; fail "apt did not ask"; }
want_sequoia
'
    ;;
  apt-older-sq)
    # An older release's .deb, installed by hand. On Ubuntu 26.04,
    # software-properties-common needs "gpg | sq". Without gpg, our old sq is what
    # it uses, so neither must go when sq is removed.
    image=ubuntu:26.04
    apt_repo=local
    script="$apt_helpers"'
need_curl
curl -fsSL -o /tmp/sq.deb "https://github.com/neilotoole/sq/releases/download/v0.55.0/sq_0.55.0_linux_$(dpkg --print-architecture).deb"
dpkg -i /tmp/sq.deb
want_debs "sq=0.55.0"
apt-get install -y -qq --no-install-recommends software-properties-common > /dev/null
if command -v gpg; then fail "gpg is installed, so the case does not test that"; fi
state later
switch_to_sqio 0.64.0
want_sq 0.64.0
dpkg-query -W -f="\${db:Status-Status}" software-properties-common | grep -qx installed || fail "software-properties-common was removed"
'
    ;;
  apt-back-to-old)
    # Going back from sqio to an older version, in both ways that the install docs
    # give. A hold must keep it through upgrades, and the user can then switch to
    # sqio again.
    image=debian:stable
    apt_repo=local
    script="$apt_helpers"'
need_curl
state new
curl -fsS -o /tmp/old.deb https://pkg.sq.io/apt/files/old.deb
apt_install
want_debs "sqio=0.63.0"
for pkg in /tmp/old.deb "sq=$old_version"; do
  apt install -y "$pkg"
  apt-mark hold sq
  upgrade_all
  want_debs "sq=$old_version"
  want_sq "$old_version"
  apt-mark unhold sq
  switch_to_sqio 0.63.0
done
'
    ;;
  apt-newer-sqio)
    # Our .deb with a version newer than our repo's, as when a release .deb is
    # installed before the repo has it: install.sh must keep it. sqio 0.64.0 is
    # in the later state, but not in the new one.
    image=debian:stable
    apt_repo=local
    script="$apt_helpers"'
need_curl
state later
curl -fsS -o /tmp/sqio.deb https://pkg.sq.io/apt/files/sqio_0.64.0.deb
dpkg -i /tmp/sqio.deb
curl -fsS https://pkg.sq.io/state/new
apt_install
[ "$(apt-cache madison sqio | grep -c .)" = 1 ] || fail "the repo has more than one sqio: $(apt-cache madison sqio)"
want_sq 0.64.0
want_moved 0.64.0
'
    ;;
  apt-other-sqio)
    # Another repo, as Debian might one day, has its own sqio, with a higher
    # version and no sq command. install.sh and upgrades must use ours, both for
    # an older install and for a new one. Without the pin, apt takes the other.
    image=debian:stable
    apt_repo=local
    script="$apt_helpers"'
need_curl
other=/tmp/other
mkdir -p "$other/tree/DEBIAN" "$other/tree/usr/bin"
printf "#!/bin/sh\n" > "$other/tree/usr/bin/sqio"
chmod +x "$other/tree/usr/bin/sqio"
printf "Package: sqio\nVersion: 0.70.0-1\nArchitecture: all\nMaintainer: Test <test@example.com>\nDescription: another sqio\n" \
  > "$other/tree/DEBIAN/control"
dpkg-deb -b "$other/tree" "$other/sqio.deb"
{
  cat "$other/tree/DEBIAN/control"
  printf "Filename: ./sqio.deb\nSize: %s\nSHA256: %s\n" "$(stat -c %s "$other/sqio.deb")" "$(sha256sum "$other/sqio.deb" | cut -d " " -f 1)"
} > "$other/Packages"
old_install '"$old_tag"'
echo "deb [trusted=yes] file:$other ./" > /etc/apt/sources.list.d/other.list
state new
apt-cache madison sqio | grep -q "0\.70\.0-1" || fail "the other sqio is not available"
switch_to_sqio 0.63.0
want_sq 0.63.0
apt-get purge -y -qq sqio > /dev/null
rm "$pin" "$sqio_pin"
apt_install
want_moved 0.63.0
state later
upgrade_all
want_debs "sqio=0.64.0"
want_sq 0.64.0
rm "$sqio_pin"
upgrade_all
want_debs "sqio=0.70.0-1"
'
    ;;
  apt-held-sq)
    # A hold on our old package changes nothing in install.sh. "apt remove" asks
    # the user to confirm that a held package can go, which -y alone does not do.
    image=debian:stable
    apt_repo=local
    script="$apt_helpers"'
need_curl
state old
old_install '"$old_tag"'
state new
apt-mark hold sq
must_stop
[ "$(apt-mark showhold)" = sq ] || fail "the hold is gone"
apt remove -y --allow-change-held-packages sq
apt_install
want_moved 0.63.0
[ -z "$(apt-mark showhold)" ] || fail "still on hold: $(apt-mark showhold)"
'
    ;;
  apt-sequoia-after-debian-12 | apt-sequoia-after-debian-13)
    # After install.sh, "apt install sq" installs Sequoia, and our repo must never
    # replace it, even where our versions are higher (Debian 12).
    image=debian:${test_case##*-}
    apt_repo=local
    script="$apt_helpers"'
need_curl
state new
apt_install
want_moved 0.63.0
apt-get install -y sq
want_sequoia
state later
upgrade_all
want_sequoia
install_must_fail "A different sq package is installed"
want_sequoia
'
    ;;
  apt-other-sq | apt-other-sq-unpacked)
    # Sequoia installed, or only unpacked (as after an interrupted install):
    # install.sh must stop before it changes any apt config.
    image=debian:stable
    if [ "$test_case" = apt-other-sq ]; then
      setup='apt-get install -y -qq sq > /dev/null'
    else
      setup='(cd /tmp && apt-get download -qq sq && dpkg --unpack sq_*.deb > /dev/null)'
    fi
    script='
export DEBIAN_FRONTEND=noninteractive
apt-get update -qq
'"$setup"'
before=$(dpkg-query -W -f="\${db:Status-Status} \${Version} \${Homepage}" sq)
ok "Sequoia: $before"
install_must_fail "A different sq package is installed"
[ "$(dpkg-query -W -f="\${db:Status-Status} \${Version} \${Homepage}" sq)" = "$before" ] || fail "Sequoia changed"
for f in /etc/apt/sources.list.d/sq.list /etc/apt/preferences.d/sq /etc/apt/preferences.d/sqio /usr/share/keyrings/sq.gpg; do
  [ ! -e "$f" ] || fail "$f was written"
done
ok "Sequoia kept, apt config unchanged"
'
    ;;
  apt-repo-down)
    # apt can't reach our repo: apt update then only warns. A new install must add
    # nothing, and an older one must keep the setup that works, also once apt has
    # a copy of the package list.
    image=debian:stable
    apt_repo=local
    script="$apt_helpers"'
need_curl
down="The sqio package isn.t available from https://pkg.sq.io/apt"
block_apt
install_must_keep_config "$down"
want_debs ""
old_install '"$fury_tag"'
install_must_keep_config "$down"
no_message
want_debs "sq=$old_version"
apt-get update -qq
apt-cache policy sq | grep -q "https://apt.fury.io/neilotoole " || fail "the old address no longer works"
ok "the old address still works"
unblock_apt
state new
switch_to_sqio 0.63.0
block_apt
install_must_keep_config "$down"
want_debs "sqio=0.63.0"
'
    ;;
  apt-wrong-key)
    # Our repo, checked against the wrong key: apt must reject it, and later apt
    # commands must still work. install.sh is run with a throwaway key in place
    # of the one it downloads; nothing else changes.
    image=debian:stable
    apt_repo=local
    script="$apt_helpers"'
need_curl
apt-get install -y -qq gpg > /dev/null 2>&1
export GNUPGHOME=/tmp/gnupg
mkdir -m 700 "$GNUPGHOME"
gpg -q --batch --pinentry-mode loopback --passphrase "" --quick-gen-key "wrong key <wrong@example.com>" default default never
gpg -q --armor --export > /tmp/wrong.key
sed "s|^  curl .* https://pkg.sq.io/apt/gpg.key\$|  cp /tmp/wrong.key \"\$tmp/key\"|" /install.sh > /tmp/install-wrong-key.sh
grep -q "^  cp /tmp/wrong.key" /tmp/install-wrong-key.sh || fail "can'"'"'t find the line in install.sh that downloads the key"
run_install() { /bin/sh -c "$(cat /tmp/install-wrong-key.sh)" < /dev/null; }
state new
install_must_keep_config "https://pkg.sq.io/apt .* is not signed"
want_debs ""
apt-get update -qq || fail "apt-get update: exit $?"
state old
old_install '"$old_tag"'
state new
install_must_keep_config "https://pkg.sq.io/apt .* is not signed"
want_debs "sq=$old_version"
'
    ;;
  apt-unusual-config)
    # Settings and problems on the user's system that are nothing to do with us:
    # apt doesn't install recommended packages, such as the certificates that curl
    # needs, a repo that isn't ours is broken, and new files are private.
    image=debian:stable
    apt_repo=local
    apt_state=new
    sq_want=v0.63.0
    script="$apt_helpers"'
echo "APT::Install-Recommends \"false\";" > /etc/apt/apt.conf.d/99-no-recommends
echo "deb [trusted=yes] http://deb.debian.org/no-such-repo stable main" > /etc/apt/sources.list.d/broken.list
if apt-get update > /dev/null 2>&1; then fail "the broken repo is not broken, so the case tests nothing"; fi
umask 077
install_twice
if grep -q "unsandboxed" /tmp/install.log; then fail "apt could not use its own user"; fi
for f in /etc/apt/sources.list.d/sq.list /etc/apt/preferences.d/sq /etc/apt/preferences.d/sqio /usr/share/keyrings/sq.gpg; do
  [ "$(stat -c %a "$f")" = 644 ] || fail "$f is not readable by everyone"
done
ok "installed in spite of it"
'
    ;;
  apt-no-sqio)
    # Our repo has no release of sqio, only the empty package that reserved the
    # name. install.sh must leave an older install as it is, with the pin that
    # stops apt from replacing it with Sequoia.
    image=debian:stable
    apt_repo=local
    script="$apt_helpers"'
need_curl
state old
old_install '"$old_tag"'
apt-cache madison sqio | grep -q " 0\.0\.1 " || fail "no placeholder, so the case tests nothing"
install_must_keep_config "The sqio package isn.t available from https://pkg.sq.io/apt"
no_message
upgrade_all
want_debs "sq=$old_version"
want_sq "$old_version"
'
    ;;
  apt-old-list)
    # apt update fails, as it does while another program has the lock, and apt's
    # package list is old. First, it's from when our repo only had the empty sqio,
    # which install.sh must not install. Then it's from before a new release, and
    # install.sh must not succeed with the old version.
    image=debian:stable
    apt_repo=local
    script="$apt_helpers"'
need_curl
state new
apt_install
apt-get purge -y -qq sqio > /dev/null
rm -rf /var/lib/apt/lists/*
state old
apt-cache madison sqio | grep -q " 0\.0\.1 " || fail "no placeholder, so the case tests nothing"
curl -fsS https://pkg.sq.io/state/new
cat > /tmp/apt <<"EOF"
#!/bin/sh
[ "$1" != update ] || exit 100
exec /usr/bin/apt "$@"
EOF
chmod +x /tmp/apt
cp /tmp/apt /usr/local/bin/apt
install_must_fail "apt can.t install sqio 0\.63\.0 from"
want_debs ""
rm /usr/local/bin/apt
apt_install
want_moved 0.63.0
curl -fsS https://pkg.sq.io/state/later
cp /tmp/apt /usr/local/bin/apt
install_must_fail "apt can.t install sqio 0\.64\.0 from"
want_debs "sqio=0.63.0"
rm /usr/local/bin/apt
apt_install
want_moved 0.64.0
'
    ;;
  apt-modernized)
    # "apt modernize-sources" converts sq.list to sq.sources. install.sh must not
    # leave both, or the old address would stay in use. If the user added another
    # repo to that file, it must stay.
    image=debian:stable
    apt_repo=local
    script="$apt_helpers"'
need_curl
old_install '"$fury_tag"'
apt modernize-sources -y > /dev/null 2>&1 || fail "apt modernize-sources: exit $?"
grep -q apt.fury.io /etc/apt/sources.list.d/sq.sources || fail "no sq.sources, so the case tests nothing"
cp /etc/apt/sources.list.d/sq.sources /tmp/sq.sources
state new
switch_to_sqio 0.63.0
[ ! -e /etc/apt/sources.list.d/sq.sources ] || fail "sq.sources is still there"
apt-get purge -y -qq sqio > /dev/null
cp /tmp/sq.sources /etc/apt/sources.list.d/sq.sources
printf "\n# Mine\nTypes: deb\nURIs: http://deb.debian.org/debian\nSuites: stable\nComponents: contrib\nSigned-By: /usr/share/keyrings/debian-archive-keyring.pgp\n" >> /etc/apt/sources.list.d/sq.sources
apt_install
want_moved 0.63.0
grep -q "^# Mine" /etc/apt/sources.list.d/sq.sources || fail "the other repo in sq.sources is gone"
apt-cache policy | grep -q "stable/contrib" || fail "apt does not use the other repo in sq.sources"
ok "kept the other repo in sq.sources"
'
    ;;
  apt-disk-full)
    # The disk is full when install.sh writes the config. The directory for the
    # pins is a tmpfs with room for one file, which the old pin takes.
    image=debian:stable
    apt_repo=local
    docker_args=(--tmpfs /etc/apt/preferences.d:size=4k)
    script="$apt_helpers"'
need_curl
state old
old_install '"$old_tag"'
state new
must_stop
apt remove -y sq
install_must_keep_config "cp: .*No space left on device"
want_debs ""
apt-get update -qq || fail "apt-get update: exit $?"
'
    ;;
  apt-interrupted)
    # A signal at each step, such as HUP if an SSH connection is lost, or a
    # command that fails, after the user removed the old package. Its config is
    # still there, and so is sqio, if an upgrade had installed that. The config can
    # then be the old one, the new one, or some of each, but apt must work, an
    # installed sqio must stay and still get updates, and a rerun must finish the
    # job. Wrappers for the commands that install.sh runs count them. At the Nth,
    # they signal the process group, as a terminal does, or fail.
    image=debian:stable
    apt_repo=local
    script="$apt_helpers"'
need_curl
apt-get install -y -qq gpg > /dev/null 2>&1
state old
old_install '"$old_tag"'
state new
apt remove -y -qq sq
curl -fsS -o /tmp/sqio.deb https://pkg.sq.io/apt/files/sqio_0.63.0.deb
# Without the Debian repos, which play no part here, each run takes a second.
rm -f /etc/apt/sources.list.d/debian.sources
apt-get update -qq
mkdir /saved
cp -a /etc/apt /saved/apt
cp -a /usr/share/keyrings /saved/keyrings
reset() {
  rm -rf /etc/apt /usr/share/keyrings
  cp -a /saved/apt /etc/apt
  cp -a /saved/keyrings /usr/share/keyrings
  [ "$(debs)" = "$start" ] || if [ -n "$start" ]; then dpkg -i /tmp/sqio.deb; else dpkg -P sqio; fi > /tmp/reset.log 2>&1 || { cat /tmp/reset.log; fail "reset"; }
}
for cmd in apt apt-get apt-cache curl dpkg gpg cp mv rm; do
  real=$(command -v "$cmd")
  cat > "/usr/local/bin/$cmd" <<EOF
#!/bin/sh
if [ -s /run/signal ]; then
  n=\$((\$(cat /run/n) + 1))
  echo "\$n" > /run/n
  if [ "\$n" = "\$(cat /run/at)" ]; then
    echo "$cmd" > /run/hit
    case "\$(cat /run/signal)" in
      FAIL) exit 1 ;;
      *) kill -s "\$(cat /run/signal)" 0 ;;
    esac
  fi
fi
exec $real "\$@"
EOF
  chmod +x "/usr/local/bin/$cmd"
done

run_interrupted() { # N SIGNAL, or N FAIL
  echo 0 > /run/n; echo "$1" > /run/at; echo "$2" > /run/signal; rm -f /run/hit
  setsid -w /bin/sh -c "$(cat /install.sh)" < /dev/null > /tmp/install.log 2>&1 && st=0 || st=$?
  rm -f /run/signal
}
# Without the dates, as each run writes the files again.
undated() { repo_config | sed "s/ [A-Z][a-z][a-z] [ 0-9][0-9] [0-9:]* / /"; }
for start in "" "sqio=0.63.0"; do
  echo "--- before install.sh: ${start:-no package}"
  reset
  old=$(undated)
  run_interrupted 0 HUP
  [ "$st" -eq 0 ] || { cat /tmp/install.log; fail "install.sh: exit $st"; }
  steps=$(cat /run/n)
  new=$(undated)
  [ "$new" != "$old" ] || fail "install.sh changed nothing, so the case tests nothing"
  mixed=0
  n=1
  while [ "$n" -le "$steps" ]; do
    case $((n % 3)) in 0) sig=HUP ;; 1) sig=INT ;; 2) sig=TERM ;; esac
    for sig in "$sig" FAIL; do
      reset
      run_interrupted "$n" "$sig"
      # An interruption can leave this, which does no harm.
      rm -rf /tmp/sq-install.*
      step="$sig at command $n of $steps, $(cat /run/hit)"
      got=$(undated)
      case "$got" in "$old") state=old ;; "$new") state=new ;; *) state=mixed mixed=$((mixed + 1)) ;; esac
      apt-get update -qq || fail "$step: apt-get update: exit $?"
      got=$(debs)
      case "$got" in "$start" | "sqio=0.63.0") ;; *) fail "$step: packages: $got" ;; esac
      apt-cache policy sqio > /tmp/policy
      grep -q "^  Candidate: 0\.63\.0\$" /tmp/policy || fail "$step: no updates for sqio: $(cat /tmp/policy)"
      ok "$step: exit $st, $state config, packages: $got"
      if [ "$state" != new ] || [ -z "$got" ]; then
        run_install > /tmp/install.log 2>&1 || { cat /tmp/install.log; fail "$step: rerun: exit $?"; }
        [ "$(undated)" = "$new" ] || fail "$step: a rerun did not finish the config: $(undated)"
        [ "$(debs)" = "sqio=0.63.0" ] || fail "$step: a rerun did not install sqio: $(debs)"
      fi
    done
    n=$((n + 1))
  done
  [ "$mixed" -gt 0 ] || fail "no step left a mixed config, so the case does not test that"
done
ok "a rerun always finished the job"
'
    ;;
  yum-fedora | yum-rocky-9 | yum-rocky-8 | yum-amazonlinux | yum-amazonlinux-2)
    case "$test_case" in
      yum-fedora) image=fedora:latest ;;
      yum-rocky-9) image=rockylinux/rockylinux:9 ;;
      yum-rocky-8) image=rockylinux/rockylinux:8 ;;
      yum-amazonlinux) image=amazonlinux:2023 ;;
      yum-amazonlinux-2) image=amazonlinux:2 ;;
    esac
    sq_want=latest
    # yum doesn't check the packages (gpgcheck=0), so it imports our key only to
    # check the repo metadata's signature (repo_gpgcheck=1). The import shows
    # that check ran. Match the key's URL, not its ID, which can change.
    script='
install_twice
grep -Eq "From +: https://pkg\.sq\.io/yum/gpg\.key" /tmp/install.log || fail "yum didn'"'"'t import our key: repo metadata not verified"
ok "repo metadata verified with the key from pkg.sq.io"
if rpm -q sequoia-sq > /dev/null; then fail "sequoia-sq was installed"; fi
ok "$(rpm -q sq) installed"
echo "--- pkg.sq.io is down"
block_hosts
install_must_keep_config "pkg\.sq\.io"
check_sq
yum clean all > /dev/null
yum makecache || fail "yum makecache: exit $?"
ok "yum still works for other repos"
'
    ;;
  yum-other-sq)
    image=fedora:latest
    script='
dnf install -y -q sequoia-sq > /dev/null
before=$(rpm -q sequoia-sq)
install_must_fail "A different sq package is installed: sequoia-sq"
[ "$(rpm -q sequoia-sq)" = "$before" ] || fail "sequoia-sq changed"
[ ! -e /etc/yum.repos.d/sq.repo ] || fail "sq.repo was written"
ok "$before kept, yum config unchanged"
'
    ;;
  yum-repo-down)
    image=fedora:latest
    docker_args=(--add-host pkg.sq.io:127.0.0.1)
    script='
install_must_keep_config "pkg\.sq\.io"
for p in sq sequoia-sq; do
  if rpm -q "$p" > /dev/null; then fail "$p was installed"; fi
done
ok "no sq package installed"
'
    ;;
  yum-wrong-key)
    # Our repo's metadata, checked against the wrong key: yum must reject it,
    # and not fall back to Fedora's sequoia-sq. install.sh is run with its
    # gpgkey changed to a throwaway key; nothing else changes.
    image=fedora:latest
    script='
export GNUPGHOME=/tmp/gnupg
mkdir -m 700 "$GNUPGHOME"
gpg -q --batch --pinentry-mode loopback --passphrase "" --quick-gen-key "wrong key <wrong@example.com>" default default never
gpg -q --armor --export > /tmp/wrong.key
sed "s|^gpgkey=https://pkg.sq.io/yum/gpg.key\$|gpgkey=file:///tmp/wrong.key|" /install.sh > /tmp/install-wrong-key.sh
grep -q "^gpgkey=file:///tmp/wrong.key\$" /tmp/install-wrong-key.sh || fail "can'"'"'t find the gpgkey line in install.sh"
run_install() { /bin/sh -c "$(cat /tmp/install-wrong-key.sh)" < /dev/null; }
install_must_keep_config "repomd.xml GPG signature verification error"
for p in sq sequoia-sq; do
  if rpm -q "$p" > /dev/null; then fail "$p was installed"; fi
done
ok "no sq package installed"
'
    ;;
  yum-from-fury)
    # Fedora skips a repo that's unreachable. As sq is already installed, "yum
    # install sq" then succeeds, so install.sh must check the address first.
    image=fedora:latest
    sq_want=latest
    script="$fury_helpers"'
install_from_fury
echo "--- pkg.sq.io is down"
block_hosts
install_must_keep_config "pkg\.sq\.io"
check_sq
yum makecache --disablerepo="*" --enablerepo=sq --refresh --setopt=sq.skip_if_unavailable=0 || fail "the old address no longer works"
ok "the old address still works"
unblock_hosts
install_twice
if grep -r fury.io /etc/yum.repos.d; then fail "yum still uses the old address"; fi
yum upgrade -y --disablerepo="*" --enablerepo=sq --refresh sq || fail "yum upgrade: exit $?"
check_sq
ok "moved to pkg.sq.io"
'
    ;;
  apk-alpine)
    # GitHub's API is blocked, because it can refuse a request at any time: it
    # limits how often each IP address can ask.
    image=alpine:latest
    docker_args=(--add-host api.github.com:127.0.0.1)
    sq_want=latest
    script='install_twice'
    ;;
  apk-other-sq)
    # /etc/apk/world lists the packages that apk was asked to install. A failed
    # install of sq used to stay there, which made every later apk command fail.
    image=alpine:latest
    script='
apk add -q sequoia-sq
before=$(cat /etc/apk/world)
install_must_fail "A different sq package is installed: sequoia-sq"
[ "$(cat /etc/apk/world)" = "$before" ] || fail "/etc/apk/world changed"
apk info --who-owns /usr/bin/sq | grep -q sequoia-sq || fail "sequoia-sq changed"
ok "sequoia-sq kept, /etc/apk/world unchanged"
'
    ;;
  apk-github-down)
    image=alpine:latest
    docker_args=(--add-host github.com:127.0.0.1 --add-host api.github.com:127.0.0.1)
    script='
install_must_fail "Can.t find the latest sq release"
grep -q "Connection refused" /tmp/install.log || fail "wget'"'"'s own error isn'"'"'t in the output"
if grep -q "Downloading apk" /tmp/install.log; then fail "tried to download an apk"; fi
if apk info -e sq > /dev/null; then fail "sq was installed"; fi
ok "no sq package installed"
'
    ;;
  pacman-arch)
    image=archlinux:latest
    sq_want=latest
    script="$arch_user"'
install_twice
'
    ;;
  pacman-other-sq)
    image=archlinux:latest
    script="$arch_user"'
pacman -S --noconfirm sequoia-sq > /dev/null
before=$(pacman -Q sequoia-sq)
install_must_fail "A different sq package is installed: sequoia-sq"
[ "$(pacman -Q sequoia-sq)" = "$before" ] || fail "sequoia-sq changed"
for f in /tmp/sq-bin*; do
  [ ! -e "$f" ] || fail "$f was downloaded"
done
ok "$before kept, nothing downloaded"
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
  xbps-other-sq)
    # install.sh updates the system before it installs sq, so it must check
    # first. The image is older than the repo, so an update changes the list of
    # installed packages.
    image=ghcr.io/void-linux/void-glibc:latest
    script='
xbps-install -Syu xbps > /dev/null
xbps-install -y sequoia-sq > /dev/null
before=$(xbps-query -l)
install_must_fail "A different sq package is installed: sequoia-sq"
[ "$(xbps-query -l)" = "$before" ] || fail "the installed packages changed"
ok "$(xbps-query -p pkgver sequoia-sq) kept, no packages changed"
'
    ;;
  nix)
    # A classic Nix install, with a nixpkgs channel and a nix-env profile, so
    # install.sh takes the nix-env path.
    image=nixos/nix:latest
    script='install_twice'
    ;;
  brew-linux)
    # Homebrew on Linux, the path for a distro install.sh has no package
    # manager for (openSUSE's zypper, for one). The image is Ubuntu, so hide
    # /etc/debian_version, or install.sh takes the apt path. Brew refuses to
    # run as root, so install.sh runs as the image's linuxbrew user. The
    # formula is bumped by Homebrew's maintainers, so any version.
    image=homebrew/brew:latest
    docker_args=(--user root)
    script='
mv /etc/debian_version /etc/debian_version.hidden
run_install() { sudo -u linuxbrew env PATH="$PATH" HOME=/home/linuxbrew /bin/sh -c "$(cat /install.sh)" < /dev/null; }
install_twice
grep -q "Using brew to install sq" /tmp/install.log || fail "install.sh didn'"'"'t take the brew path"
ok "installed with brew"
'
    ;;
  *)
    echo "unknown case: $test_case (see --list)" >&2
    exit 2
    ;;
esac

if [ "$sq_want" = latest ]; then
  sq_want=$(latest_tag)
fi

case "$test_case" in
  apt-*) image=${SQ_TEST_IMAGE:-$image} ;;
esac

if [ "$apt_repo" = local ]; then
  # Serve the local apt repo as pkg.sq.io and apt.fury.io, on its own network. The test
  # container trusts its certificate once ca-certificates is installed, which
  # curl brings in.
  tmp=$(mktemp -d)
  name=sq-test-apt-repo-$$
  # shellcheck disable=SC2329 # Used by trap.
  cleanup() {
    docker rm -f "$name" > /dev/null 2>&1 || true
    docker network rm "$name" > /dev/null 2>&1 || true
    rm -rf "$tmp"
  }
  trap cleanup EXIT

  docker build -q -t sq-test-apt-repo "$repo_root/scripts/test-apt-repo" > /dev/null
  arch=$(docker run --rm sq-test-apt-repo dpkg --print-architecture)
  mkdir "$tmp/old" "$tmp/out"
  curl -fsSL -o "$tmp/old.deb" \
    "https://github.com/neilotoole/sq/releases/download/$old_tag/sq_${old_tag#v}_linux_$arch.deb"
  for tag in $install_sh_tags; do
    curl -fsSL -o "$tmp/old/install-$tag.sh" "https://raw.githubusercontent.com/neilotoole/sq/$tag/install.sh"
  done

  docker network create "$name" > /dev/null
  docker run -d --name "$name" --network "$name" --network-alias pkg.sq.io --network-alias apt.fury.io \
    -v "$repo_root:/sq:ro" -v "$tmp/old.deb:/old.deb:ro" -v "$tmp/out:/out" \
    sq-test-apt-repo python3 /sq/scripts/test-apt-repo/repo.py "$apt_state" > /dev/null
  for ((i = 0; i < 120; i++)); do
    [ ! -e "$tmp/out/ca.crt" ] || break
    [ "$(docker inspect -f '{{.State.Running}}' "$name")" = true ] || break
    sleep 1
  done
  [ -e "$tmp/out/ca.crt" ] || {
    echo "the local apt repo didn't start:" >&2
    docker logs "$name" >&2
    exit 1
  }
  docker_args+=(
    --network "$name"
    -v "$tmp/out/ca.crt:/usr/local/share/ca-certificates/sq-test.crt:ro"
    -v "$tmp/old:/old:ro"
  )
fi

echo "=== $test_case: $image, want sq $sq_want${apt_repo:+, $apt_repo apt repo}"
docker run --rm ${docker_args[@]+"${docker_args[@]}"} \
  -v "$install_sh:/install.sh:ro" \
  -e SQ_WANT="$sq_want" \
  "$image" /bin/sh -c "$helpers$script"
echo "=== $test_case: PASS"
