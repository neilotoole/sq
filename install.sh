#!/usr/bin/env sh
# This script attempts to install sq via xbps, apt, yum, apk, pacman, brew,
# or nix.
# Parts of the script are inspired by the get-docker.sh
# script at https://get.docker.com


get_distribution() {
	lsb_dist=""
	# Every Linux system that we officially support has /etc/os-release
	if [ -r /etc/os-release ]; then
	  # shellcheck disable=SC1091
		lsb_dist="$(. /etc/os-release && echo "$ID")"
	fi
	# Returning an empty string here should be alright since the
	# case statements don't act unless you provide an actual value
	echo "$lsb_dist"
}

# Use command exists to test if a command is present on the system. E.g.
#
#   if command_exists lsb_release; then
command_exists() {
	command -v "$@" > /dev/null 2>&1
}

# Stop if another package owns /usr/bin/sq, such as Sequoia (an OpenPGP tool),
# which most distros call sequoia-sq. Call this before changing anything: the
# package manager would refuse to replace the file, but only after we've added
# our repo, and apk would be left with a half-installed sq. $1 is the name of
# the package that owns the file, or empty if there isn't one. Ours is sq, or
# sq-bin in the AUR. On Debian and Ubuntu, Sequoia's package is called sq too,
# so apt has its own check.
fail_if_other_sq_owner() {
  case "$1" in
    "" | sq | sq-bin) return 0 ;;
  esac
  printf "A different sq package is installed: %s\n" "$1" >&2
  exit 1
}

# Make a temporary directory, $tmp, that's removed when the script ends. apt
# downloads as another user, who must be able to read the directory, so don't use
# $TMPDIR, which can be private.
make_tmp() {
  umask 022
  tmp=$(mktemp -d /tmp/sq-install.XXXXXX)
  trap 'rm -rf "$tmp"' EXIT
  chmod 0755 "$tmp"
}

# replace_file SRC DEST copies SRC next to DEST, then moves it into place, so that
# a full disk or an interruption can't leave a damaged file. apt and yum ignore
# the temporary name.
replace_file() {
  new="$(dirname "$2")/.$(basename "$2").new"
  if ! { cp "$1" "$new" && mv -f "$new" "$2"; }; then
    rm -f "$new"
    return 1
  fi
}

get_distribution

# Void Linux / xbps
if command_exists xbps-install; then
  set -e
  printf "Using xbps-install to install sq...\n\n"

  # Prints e.g. "sequoia-sq-1.5.1_1: /usr/bin/sq (regular file)".
  fail_if_other_sq_owner "$(xbps-query -o /usr/bin/sq 2>/dev/null | sed -n '1s/-[0-9].*//p')"

  (xbps-install -Syu || true) && xbps-install -yu xbps
  xbps-install -yu sq
  exit
fi

# apt / deb
if [ -r /etc/debian_version ] && command_exists apt; then
  set -e
  printf "Using apt to install sq...\n\n"

  # Our package is called sqio, because Debian and Ubuntu have their own "sq"
  # (Sequoia, an OpenPGP tool). Before v0.63.0, ours was called sq too.

  # Whether a package is installed, even partly (e.g. an interrupted install).
  has_deb() {
    # shellcheck disable=SC2016 # dpkg-query format fields, not shell variables
    case "$(dpkg-query -W -f='${db:Status-Status}' "$1" 2>/dev/null || true)" in
      "" | not-installed | config-files) return 1 ;;
    esac
  }

  # Stop if Sequoia is installed, because installing sqio would remove it.
  # shellcheck disable=SC2016 # dpkg-query format fields, not shell variables
  fail_if_other_sq() {
    has_deb sq || return 0
    if [ "$(dpkg-query -W -f='${Homepage}' sq)" != "https://sq.io" ]; then
      printf "A different sq package is installed: %s\n" "$(dpkg-query -W -f='${Package} ${Version} (${Homepage})' sq)" >&2
      exit 1
    fi
  }
  fail_if_other_sq

  # Explain the new name of our package to people who have the old one.
  print_rename_message() {
    bold="" reset=""
    if [ -t 2 ] && [ -z "${NO_COLOR:-}" ]; then
      bold=$(printf '\033[1;31m') reset=$(printf '\033[0m')
    fi
    cat <<EOF

${bold}The apt package for sq, the data wrangler from https://sq.io, is now
called "sqio". The command is still "sq".${reset}

Why? Debian and Ubuntu have an unrelated package called "sq" (Sequoia
PGP, an encryption tool), and "apt upgrade" could replace ours with it.

${bold}This installer has stopped.${reset} Your current sq hasn't been changed, and
still works.

To switch to the new package:

1. Remove the old package. Your sq config and data sources won't be
   touched.

     sudo apt remove sq

2. Run the install command again:

     sudo /bin/sh -c "\$(curl -fsSL https://sq.io/install.sh)"

After you switch:

  Package name, for apt:  sqio
  Command you run:        sq, as before

Sequoia PGP's command is also called "sq", so you can't have both
packages. "apt install sq" would remove sqio, and install Sequoia PGP.

More: https://sq.io/docs/install/other#sqio

EOF
  }

  # apt update also fails if another repo on this system is broken. Go on, because
  # apt can still install from the others.
  apt update -y || true
  apt install -y --no-upgrade ca-certificates curl gpg

  # pkg.sq.io is our own name for our repos, which Gemfury hosts. Before
  # v0.62.0, we used Gemfury's names, apt.fury.io and yum.fury.io. A rerun moves
  # older installs to ours.
  #
  # First, try our repo with a temporary config, and change nothing if that fails.
  # A rerun must not break a setup that works, and a first install must not leave
  # a repo that makes every apt update fail.
  make_tmp
  mkdir -p "$tmp/lists/partial"
  curl -fsSL -o "$tmp/key" https://pkg.sq.io/apt/gpg.key
  gpg --dearmor < "$tmp/key" > "$tmp/sq.gpg"
  echo "deb [signed-by=$tmp/sq.gpg] https://pkg.sq.io/apt/ * *" > "$tmp/try.list"

  # Run an apt command with only our repo, and without what apt has cached.
  try_apt() {
    try_cmd=$1
    shift
    "$try_cmd" -o Dir::Etc::SourceList="$tmp/try.list" -o Dir::Etc::SourceParts=/dev/null \
      -o Dir::State::Lists="$tmp/lists" -o Dir::Cache::pkgcache= -o Dir::Cache::srcpkgcache= "$@"
  }

  # This fails if the signature is wrong, but only warns if the repo can't be
  # reached, so check that it has a release of sqio. sqio_version is the newest
  # one. Version 0.0.1 is an empty package, without an sq command, that reserved the
  # name before the first release, v0.63.0.
  try_apt apt-get update
  sqio_version=$(try_apt apt-cache madison sqio | awk -F'|' 'NR == 1 { gsub(/ /, "", $2); print $2 }')
  if [ -z "$sqio_version" ] || dpkg --compare-versions "$sqio_version" lt 0.63.0; then
    printf "The sqio package isn't available from https://pkg.sq.io/apt\n" >&2
    exit 1
  fi

  # Don't replace our old package. That would take more steps, each of which could
  # go wrong, so leave it to the user. Only say so once we know that sqio is
  # available, so that they can't end up without either. This includes the empty sq
  # package, from "apt upgrade", which moved older installs to sqio.
  fail_if_other_sq
  if has_deb sq; then
    print_rename_message >&2
    exit 1
  fi

  echo "deb [signed-by=/usr/share/keyrings/sq.gpg] https://pkg.sq.io/apt/ * *" > "$tmp/sq.list"

  # If Debian or Ubuntu ever has its own sqio, the higher version would win, so an
  # upgrade could replace ours. The default priority is 500.
  cat <<EOF > "$tmp/sqio-pin"
Explanation: Prefer the sqio package from https://sq.io to any other.
Package: sqio
Pin: origin pkg.sq.io
Pin-Priority: 501

Package: sqio
Pin: origin apt.fury.io
Pin-Priority: 501
EOF

  # Our repo also has packages called sq: the older releases, and an empty one
  # that moves older installs to sqio. On older Debian and Ubuntu releases, their
  # versions are higher than Sequoia's, so without this pin, apt could replace
  # Sequoia with ours. The priority is -2 because sq v0.59.0 to v0.62.0 looks for
  # "Pin-Priority: -1" in this file, which meant that Sequoia was blocked. If
  # someone goes back to one of those, its upgrade advice must not suggest apt.
  cat <<EOF > "$tmp/sq-pin"
Explanation: The package for https://sq.io is called sqio. The sq package is
Explanation: Sequoia (an OpenPGP tool), so never install it from our repo.
Package: sq
Pin: origin pkg.sq.io
Pin-Priority: -2

Package: sq
Pin: origin apt.fury.io
Pin-Priority: -2
EOF

  # The pins name both addresses, because the old one can still be in use, and come
  # first, so that apt never uses the new one without them. If the script stops
  # between any of these steps, apt still works, and a rerun finishes the job.
  replace_file "$tmp/sqio-pin" /etc/apt/preferences.d/sqio
  replace_file "$tmp/sq-pin" /etc/apt/preferences.d/sq
  replace_file "$tmp/sq.gpg" /usr/share/keyrings/sq.gpg
  replace_file "$tmp/sq.list" /etc/apt/sources.list.d/sq.list

  # "apt modernize-sources" converts sq.list to sq.sources. Don't leave our repo in
  # both, or apt would also keep using the old address. Keep any other repo that
  # the user added to the file.
  sources=/etc/apt/sources.list.d/sq.sources
  if [ -e "$sources" ]; then
    awk -v RS= -v ORS='\n\n' '
      !/(^|\n)[Uu][Rr][Ii][Ss]:[ \t]*https:\/\/(pkg\.sq\.io\/apt|apt\.fury\.io\/neilotoole)\/?[ \t]*(\n[^ \t]|$)/
    ' "$sources" > "$tmp/sq.sources"
    if grep -qi '^uris:' "$tmp/sq.sources"; then
      replace_file "$tmp/sq.sources" "$sources"
    else
      rm -f "$sources"
    fi
  fi

  # Go on if this fails, as above. Our repo works, so another one can be broken, or
  # another program can have the lock.
  apt update -y || true

  # If that failed, apt uses its old package list, which can lack the version that we
  # found, or only have the empty package. Check the version that apt would install,
  # or keep: if sqio is already installed, and is newer than our repo's, such as a
  # release .deb, apt keeps it. Without LC_ALL, apt translates "Candidate".
  candidate=$(LC_ALL=C apt-cache policy sqio | awk '$1 == "Candidate:" && $2 != "(none)" { print $2 }')
  if [ -z "$candidate" ] || dpkg --compare-versions "$candidate" lt "$sqio_version"; then
    printf "apt can't install sqio %s from https://pkg.sq.io/apt\n" "$sqio_version" >&2
    exit 1
  fi

  # Check for Sequoia again, because apt would remove it.
  fail_if_other_sq
  apt install -y sqio

  printf "\n"
  sq version
  printf "\n"
  exit
fi


# Yum / rpm
if command_exists yum; then
  set -e
  set +x
  printf "Using yum to install sq...\n\n"

  # If no package owns the file, rpm says so on stdout, and fails.
  sq_owner=$(rpm -qf --qf '%{NAME}\n' /usr/bin/sq 2>/dev/null) || sq_owner=""
  fail_if_other_sq_owner "$sq_owner"

  # Gemfury signs the repo metadata, which repo_gpgcheck verifies. gpgcheck, which
  # verifies the packages themselves, stays off for now: they're signed with
  # another key, and only since v0.64.0 (#2630).
  # skip_if_unavailable stops an outage of our repo from breaking every other dnf
  # command, which is the default on some distros.
  make_tmp
  mkdir "$tmp/repos"
  cat <<EOF > "$tmp/repos/sq.repo"
[sq]
name=sq
baseurl=https://pkg.sq.io/yum/
enabled=1
gpgcheck=0
repo_gpgcheck=1
gpgkey=https://pkg.sq.io/yum/gpg.key
skip_if_unavailable=1
EOF

  # Use only our repo. Fedora's own "sq" (sequoia-sq, an OpenPGP tool) would
  # otherwise be installed if our repo is unreachable or fails its signature
  # check. Our package has no dependencies.
  yum_sq() { yum "$@" -y --disablerepo="*" --enablerepo=sq --setopt=sq.skip_if_unavailable=0; }

  # First, try our repo with a temporary config, and change nothing if that fails.
  # A rerun must not break a setup that works. yum install can't tell: if sq is
  # already installed, it can succeed without reaching the repo.
  yum_sq makecache --setopt=reposdir="$tmp/repos" --setopt=cachedir="$tmp/cache"

  replace_file "$tmp/repos/sq.repo" /etc/yum.repos.d/sq.repo

  yum_sq install sq

  printf "\n"
  sq version
  printf "\n"
  exit
fi


# apk / alpine
if command_exists apk; then
  set -e
  printf "Using apk to install sq...\n\n"

  # Prints e.g. "/usr/bin/sq is owned by sequoia-sq-1.4.1-r0".
  fail_if_other_sq_owner "$(apk info --who-owns /usr/bin/sq 2>/dev/null | sed -n 's/.* is owned by //; 1s/-[0-9].*//p')"
  apk update

  # Our fury.io Alpine repo isn't signed yet (#1611), so we download the
  # release apk from GitHub, and execute "apk add" with the local apk file.

  # The latest release's tag, e.g. "v1.0.0", from the page that releases/latest
  # redirects to. GitHub's API has it too, but limits how often each IP address
  # can ask.
  latest_url="https://github.com/neilotoole/sq/releases/latest"
  latest_out=$(wget -S --spider "$latest_url" 2>&1) || true
  semver=$(printf "%s\n" "$latest_out" |
    sed -n 's|.*[Ll]ocation: .*/releases/tag/\(v[0-9][^[:space:]]*\).*|\1|p' | tail -n 1)
  if [ -z "$semver" ]; then
    printf "%s\n" "$latest_out" >&2
    printf "Can't find the latest sq release: %s\n" "$latest_url" >&2
    exit 1
  fi

  # e.g. "1.0.0"
  ver=$(echo "$semver" | sed -e "s/^v//")

  # Should be "x86_64" for amd64, and "aarch64" for arm64
  arch=$(uname -m)

  if [ "$arch" = "x86_64" ]; then
    arch="amd64"
  elif [ "$arch" = "aarch64" ]; then
    arch="arm64"
  else
    printf "sq install package not available for architecture: %s\n" "$arch"
    exit 1
  fi

  # e.g. "sq_0.18.1_linux_arm64.apk"
  file_name=$(printf "sq_%s_linux_%s.apk" "$ver" $arch)
  file_path="/tmp/$file_name"

  # https://github.com/neilotoole/sq/releases/download/v0.18.1/sq_0.18.1_linux_amd64.apk
  # https://github.com/neilotoole/sq/releases/download/v0.18.1/sq_0.18.1_linux_arm64.apk
  download_url=$(printf "https://github.com/neilotoole/sq/releases/download/%s/%s" "$semver" "$file_name")

  echo "Downloading apk from: $download_url"
  wget  "$download_url" -O "$file_path"

  apk add --allow-untrusted "$file_path"
  rm "$file_path"

  printf "\n"
  sq version
  printf "\n"
  exit
fi

# Arch Linux
if command_exists pacman; then
    if [ "$(id -u)" -eq 0 ]; then
        echo "AUR packages shouldn't be installed as root"
        exit 1
    fi

    fail_if_other_sq_owner "$(pacman -Qoq /usr/bin/sq 2>/dev/null || true)"

    # First check if there's an AUR helper available instead
    # of downloading and using pacman

    if command_exists yay; then
        echo "Installing via yay..."
        yay -S --noconfirm sq-bin
        exit
    fi

    if command_exists paru; then
        echo "Installing via paru..."
        paru -S --noconfirm sq-bin
        exit
    fi

    # Fall back to pacman
    echo "Installing via pacman..."
    cd /tmp
    curl -sO https://aur.archlinux.org/cgit/aur.git/snapshot/sq-bin.tar.gz
    tar -xf sq-bin.tar.gz
    cd sq-bin
    makepkg -sri --noconfirm
    rm -rf /tmp/sq-bin*
    exit
fi


# brew
if command_exists brew; then
  set -e
  printf "Using brew to install sq...\n\n"

  # sq is now a core brew formula ("brew install sq"). If it's already installed
  # via the old neilotoole/sq tap, uninstall that first.
  brew uninstall neilotoole/sq/sq 2> /dev/null || true

  brew install sq

  printf "\n"
  sq version
  printf "\n"
  exit
fi

# nix
if command_exists nix; then
  set -e
  printf "Using nix to install sq...\n\n"

  nix_cmd() {
    nix --extra-experimental-features "nix-command flakes" "$@"
  }

  # A Nix profile is managed either by nix-env or by "nix profile". "nix
  # profile install" converts a nix-env profile, after which nix-env refuses
  # to use it, so match the command to the profile. Ask nix-env rather than
  # look for the profile ourselves: Nix resolves its location from
  # use-xdg-base-directories, XDG_STATE_HOME and NIX_STATE_HOME.
  #
  # - nix-env lists packages or generations: it's a nix-env profile, so use
  #   nix-env. Without a nixpkgs channel nix-env fails, leaving the profile
  #   as it is.
  # - nix-env lists neither: there's no profile yet. Use nix-env if a
  #   nixpkgs channel is available (classic installs, NixOS), else "nix
  #   profile" (flake-only installs, such as Determinate Nix).
  # - nix-env refuses a "nix profile" profile: use "nix profile".
  # - nix-env fails for any other reason: show its error and stop, rather
  #   than guess.
  if nix_pkgs="$(nix-env -q 2> /dev/null)"; then
    if [ -n "$nix_pkgs" ] || [ -n "$(nix-env --list-generations 2> /dev/null)" ] \
      || nix-instantiate --find-file nixpkgs > /dev/null 2>&1; then
      nix-env -f '<nixpkgs>' -iA sq
    else
      nix_cmd profile install nixpkgs#sq
    fi
  elif nix-env -q 2>&1 | grep -q "incompatible with 'nix-env'"; then
    nix_cmd profile install nixpkgs#sq
  else
    nix-env -q > /dev/null || exit
    exit 1
  fi

  printf "\n"
  # Nix has reported the install, so this check is informational: a profile
  # created by this install may not be on PATH until a new shell, and a
  # different sq may be earlier on PATH.
  if command_exists sq; then
    sq version || true
  else
    printf "sq is installed, but isn't on PATH in this shell. Open a new shell to use it.\n"
  fi
  printf "\n"
  exit
fi

printf "\nCould not find a suitable install mechanism to install sq.\n"
printf "\nVisit https://github.com/neilotoole/sq for more installation options.\n"
exit 1




