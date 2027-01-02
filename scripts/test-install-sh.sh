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
  apt-older-sq
  apt-newer-sq
  apt-other-sq
  apt-other-sq-unpacked
  apt-repo-down
  apt-wrong-key
  apt-unusual-config
  apt-old-list
  apt-from-fury
  apt-from-fury-modernized
  apt-from-fury-disk-full
  apt-from-fury-interrupted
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

# The apt cases that install a release .deb first.
deb_helpers='
export DEBIAN_FRONTEND=noninteractive
apt-get update -qq && apt-get install -y -qq curl > /dev/null
# get_deb TAG FILE: download the release .deb for TAG.
get_deb() {
  curl -fsSL -o "$2" "https://github.com/neilotoole/sq/releases/download/$1/sq_${1#v}_linux_$(dpkg --print-architecture).deb"
}
'

# The cases that start with an install from apt.fury.io or yum.fury.io, which
# install.sh used before v0.62.0. Those addresses still work, so a case that
# fails at this step may mean that they no longer do.
fury_helpers='
install_from_fury() {
  command -v curl > /dev/null || { apt-get update -qq && apt-get install -y -qq curl > /dev/null; }
  curl -fsSL -o /tmp/install-old.sh https://github.com/neilotoole/sq/releases/download/v0.61.0/install.sh
  /bin/sh -c "$(cat /tmp/install-old.sh)" < /dev/null > /tmp/install-old.log 2>&1 || { cat /tmp/install-old.log; fail "v0.61.0 install.sh: exit $?"; }
  check_sq
  ok "installed from fury.io"
}
'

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
    sq_want=latest
    script='
install_twice
[ "$(dpkg-query -W -f="\${Homepage}" sq)" = "https://sq.io" ] || fail "sq package is not ours"
apt-cache policy sq | grep -q "https://pkg.sq.io/apt " || fail "sq isn'"'"'t from pkg.sq.io"
ok "installed from pkg.sq.io"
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
    # apt-get upgrade must not replace it with Sequoia. That needs Sequoia's
    # version to be higher than ours too (1.3.1 on Debian 13), else apt has
    # nothing to upgrade to and the case tests nothing, so check that first.
    # The relabeled version, e.g. 0.56.0+test1, is just above the release.
    image=debian:stable
    sq_want=latest
    script="$deb_helpers"'
ver="${SQ_WANT#v}+test1"
seq_ver=$(apt-cache policy sq | awk "/Candidate:/ { print \$2 }")
dpkg --compare-versions "$seq_ver" gt "$ver" || fail "Sequoia ($seq_ver) is not newer than $ver"
get_deb "$SQ_WANT" /tmp/sq.deb
dpkg-deb -R /tmp/sq.deb /tmp/deb
sed -i "s/^Version: .*/Version: $ver/" /tmp/deb/DEBIAN/control
dpkg-deb -b /tmp/deb /tmp/sq-relabeled.deb > /dev/null
apt-get install -y -qq /tmp/sq-relabeled.deb > /dev/null
ok "installed sq $ver; Sequoia is $seq_ver"
install_twice
apt-get upgrade -y -qq > /dev/null
got=$(dpkg-query -W -f="\${Version} \${Homepage}" sq)
[ "$got" = "$ver https://sq.io" ] || fail "after apt-get upgrade, sq is: $got"
ok "apt-get upgrade kept sq $got"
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
for f in /etc/apt/sources.list.d/sq.list /etc/apt/preferences.d/sq /usr/share/keyrings/sq.gpg; do
  [ ! -e "$f" ] || fail "$f was written"
done
ok "Sequoia kept, apt config unchanged"
'
    ;;
  apt-repo-down)
    # apt can't reach our repo: apt update then only warns, and Debian's own
    # sq (Sequoia) is still installable.
    image=debian:stable
    script='
block_apt
install_must_keep_config "The sq package isn.t available from https://pkg.sq.io/apt"
if [ "$(dpkg-query -W -f="\${db:Status-Status}" sq 2> /dev/null || true)" = installed ]; then
  fail "an sq package was installed: $(dpkg-query -W -f="\${Version} \${Homepage}" sq)"
fi
ok "no sq package installed"
'
    ;;
  apt-wrong-key)
    # Our repo, checked against the wrong key: apt must reject it, and later apt
    # commands must still work. install.sh is run with a throwaway key in place
    # of the one it downloads; nothing else changes.
    image=debian:stable
    script='
apt-get update -qq && apt-get install -y -qq gpg > /dev/null 2>&1
export GNUPGHOME=/tmp/gnupg
mkdir -m 700 "$GNUPGHOME"
gpg -q --batch --pinentry-mode loopback --passphrase "" --quick-gen-key "wrong key <wrong@example.com>" default default never
gpg -q --armor --export > /tmp/wrong.key
sed "s|^  curl .* https://pkg.sq.io/apt/gpg.key\$|  cp /tmp/wrong.key \"\$tmp/key\"|" /install.sh > /tmp/install-wrong-key.sh
grep -q "^  cp /tmp/wrong.key" /tmp/install-wrong-key.sh || fail "can'"'"'t find the line in install.sh that downloads the key"
run_install() { /bin/sh -c "$(cat /tmp/install-wrong-key.sh)" < /dev/null; }
install_must_keep_config "https://pkg.sq.io/apt .* is not signed"
apt-get update -qq || fail "apt-get update: exit $?"
ok "apt-get update still works"
'
    ;;
  apt-unusual-config)
    # Settings and problems on the user's system that are nothing to do with us:
    # apt doesn't install recommended packages, such as the certificates that curl
    # needs, a repo that isn't ours is broken, and new files are private.
    image=debian:stable
    sq_want=latest
    script='
echo "APT::Install-Recommends \"false\";" > /etc/apt/apt.conf.d/99-no-recommends
echo "deb [trusted=yes] http://deb.debian.org/no-such-repo stable main" > /etc/apt/sources.list.d/broken.list
if apt-get update > /dev/null 2>&1; then fail "the broken repo is not broken, so the case tests nothing"; fi
umask 077
install_twice
if grep -q "unsandboxed" /tmp/install.log; then fail "apt could not use its own user"; fi
for f in /etc/apt/sources.list.d/sq.list /etc/apt/preferences.d/sq /usr/share/keyrings/sq.gpg; do
  [ "$(stat -c %a "$f")" = 644 ] || fail "$f is not readable by everyone"
done
ok "installed in spite of it"
'
    ;;
  apt-old-list)
    # A new release is out, but apt update fails, as it does while another program
    # has the lock, and apt's package list is from before the release. install.sh
    # must not succeed with the old version.
    image=debian:stable
    sq_want=latest
    script='
export DEBIAN_FRONTEND=noninteractive
install_twice
apt-get install -y -qq --allow-downgrades sq=0.60.1 > /dev/null
echo "Acquire::GzipIndexes \"false\";" > /etc/apt/apt.conf.d/zz-no-gzip
rm -rf /var/lib/apt/lists/*
apt-get update -qq
for f in /var/lib/apt/lists/pkg.sq.io_*_Packages; do
  awk -v RS= -v ORS="\n\n" -v new="\nVersion: ${SQ_WANT#v}\n" "!index(\$0, new)" "$f" > /tmp/packages
  cp /tmp/packages "$f"
done
rm -f /var/cache/apt/*.bin
if apt-cache madison sq | grep -q " ${SQ_WANT#v} "; then fail "the list has $SQ_WANT, so the case tests nothing"; fi
cat > /usr/local/bin/apt <<"EOF"
#!/bin/sh
[ "$1" != update ] || exit 100
exec /usr/bin/apt "$@"
EOF
chmod +x /usr/local/bin/apt
install_must_fail "Version .${SQ_WANT#v}. for .sq. was not found"
[ "$(dpkg-query -W -f="\${Version}" sq)" = 0.60.1 ] || fail "sq changed"
# apt does not download the edited list again, because the repo has not changed.
rm -rf /usr/local/bin/apt /var/lib/apt/lists/*
run_install || fail "install.sh: exit $?"
check_sq
'
    ;;
  apt-from-fury | apt-from-fury-modernized)
    # install.sh must move the install to pkg.sq.io, or change nothing if that
    # address doesn't work. After the move, nothing must use the old address, including the sq.sources that "apt modernize-sources"
    # makes from sq.list.
    # If the user added another repo to that file, it must stay.
    image=debian:stable
    sq_want=latest
    modernize="" after='[ ! -e /etc/apt/sources.list.d/sq.sources ] || fail "sq.sources is new"'
    if [ "$test_case" = apt-from-fury-modernized ]; then
      modernize='
apt modernize-sources -y > /dev/null 2>&1 || fail "apt modernize-sources: exit $?"
grep -q apt.fury.io /etc/apt/sources.list.d/sq.sources || fail "no sq.sources, so the case tests nothing"
printf "\n# Mine\nTypes: deb\nURIs: http://deb.debian.org/debian\nSuites: stable\nComponents: contrib\nSigned-By: /usr/share/keyrings/debian-archive-keyring.pgp\n" >> /etc/apt/sources.list.d/sq.sources
'
      after='
grep -q "^# Mine" /etc/apt/sources.list.d/sq.sources || fail "the other repo in sq.sources is gone"
apt-cache policy | grep -q "stable/contrib" || fail "apt does not use the other repo in sq.sources"
ok "kept the other repo in sq.sources"
'
    fi
    script="$fury_helpers"'
export DEBIAN_FRONTEND=noninteractive
install_from_fury
'"$modernize"'
echo "--- pkg.sq.io is down"
block_apt
install_must_keep_config "The sq package isn.t available from https://pkg.sq.io/apt"
check_sq
apt-get update -qq
apt-cache policy sq | grep -q "https://apt.fury.io/neilotoole " || fail "the old address no longer works"
ok "the old address still works"
unblock_apt
install_twice
apt-get update 2>&1 | tee /tmp/update.log
if grep -Eq "fury\.io|configured multiple times" /tmp/update.log; then fail "apt still uses the old address, or has our repo twice"; fi
apt-cache policy sq | grep -q "https://pkg.sq.io/apt " || fail "sq isn'"'"'t from pkg.sq.io"
apt-get upgrade -y -qq > /dev/null
check_sq
ok "moved to pkg.sq.io"
'"$after"'
echo "--- pkg.sq.io is down, but apt has a copy of its package list"
block_apt
install_must_keep_config "The sq package isn.t available from https://pkg.sq.io/apt"
check_sq
'
    ;;
  apt-from-fury-disk-full)
    # The disk is full when install.sh writes the config. The directory for the
    # pin is a tmpfs with room for one file, which v0.61.0's pin takes.
    image=debian:stable
    sq_want=latest
    docker_args=(--tmpfs /etc/apt/preferences.d:size=4k)
    script="$fury_helpers"'
install_from_fury
install_must_keep_config "cp: .*No space left on device"
check_sq
apt-get update -qq || fail "apt-get update: exit $?"
'
    ;;
  apt-from-fury-interrupted)
    # A signal at each step, such as HUP if an SSH connection is lost, or a
    # command that fails. The config can be the old one, the new one, or some of
    # each, but sq and apt must work, sq must still get updates from our repo, and
    # a rerun must finish the move. Wrappers for the commands that install.sh runs
    # count them. At the Nth, they signal the process group, as a terminal does,
    # or fail.
    image=debian:stable
    sq_want=latest
    script="$fury_helpers"'
install_from_fury
apt-get install -y -qq gpg > /dev/null 2>&1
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
}
for cmd in apt apt-get apt-cache curl gpg cp mv rm; do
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
run_interrupted 0 HUP
[ "$st" -eq 0 ] || { cat /tmp/install.log; fail "install.sh: exit $st"; }
steps=$(cat /run/n)
# Without the dates, as each run writes the files again.
undated() { repo_config | sed "s/ [A-Z][a-z][a-z] [ 0-9][0-9] [0-9:]* / /"; }
new=$(undated)
reset
old=$(undated)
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
    case "$got" in "$old") state=old ;; "$new") state=new ;; *) state=mixed ;; esac
    check_sq > /dev/null
    apt-get update -qq || fail "$step: apt-get update: exit $?"
    want=$(dpkg-query -W -f="\${Version}" sq)
    policy=$(apt-cache policy sq)
    [ "$(echo "$policy" | sed -n "s/^  Candidate: //p")" = "$want" ] || fail "$step: apt would install another sq: $policy"
    echo "$policy" | grep -A1 "\*\*\* $want 501" | grep -Eq "https://(pkg.sq.io/apt|apt.fury.io/neilotoole) " || fail "$step: no updates for sq: $policy"
    ok "$step: exit $st, $state config"
    if [ "$state" = mixed ]; then
      mixed=$((mixed + 1))
      run_install > /tmp/install.log 2>&1 || { cat /tmp/install.log; fail "$step: rerun: exit $?"; }
      [ "$(undated)" = "$new" ] || fail "$step: a rerun did not finish the move: $(undated)"
      ok "a rerun finished the move"
    fi
  done
  n=$((n + 1))
done
[ "$mixed" -gt 0 ] || fail "no step left a mixed config, so the case does not test that"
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
    # The packages aren't signed (gpgcheck=0), so yum imports our key only to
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
