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

# Back up the package repo config files that we're about to write, given as
# arguments. If the script then fails, restore_repo_config puts them back, so
# that a failed rerun doesn't break a setup that works.
backup_repo_config() {
  repo_config_files="$*"
  repo_config_backup=$(mktemp -d)
  for f in $repo_config_files; do
    if [ -e "$f" ]; then cp -p "$f" "$repo_config_backup/"; fi
  done
  # Some shells don't run the EXIT trap after Ctrl-C.
  trap 'exit 130' INT
  trap 'exit 143' TERM
}

# Put the files back as they were, and remove the ones that are new. Without an
# earlier setup there's nothing to go back to, so then it changes nothing. Call
# this from an EXIT trap.
# shellcheck disable=SC2329 # the traps call it
restore_repo_config() {
  if [ -z "$repo_config_backup" ]; then return 0; fi
  if [ -n "$(ls -A "$repo_config_backup")" ]; then
    for f in $repo_config_files; do
      backup="$repo_config_backup/$(basename "$f")"
      if [ -e "$backup" ]; then cp -p "$backup" "$f"; else rm -f "$f"; fi
    done
    printf "\nThe install failed. Your earlier package repository setup for sq is unchanged.\n" >&2
  fi
  discard_repo_config_backup
}

# Keep the new config. Call this once sq is installed.
discard_repo_config_backup() {
  rm -rf "$repo_config_backup"
  repo_config_backup=""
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

  # apt won't replace a package that's on hold. Stop before changing anything.
  # shellcheck disable=SC2016 # dpkg-query format fields, not shell variables
  if has_deb sq && [ "$(dpkg-query -W -f='${db:Status-Want}' sq)" = "hold" ]; then
    printf "The sq package is on hold, so it can't be replaced with sqio, its new name\n" >&2
    exit 1
  fi

  apt update -y && apt install -y --no-upgrade curl gpg

  # pkg.sq.io is our own name for our repos, which Gemfury hosts. Before
  # v0.62.0, we used Gemfury's names, apt.fury.io and yum.fury.io. A rerun moves
  # older installs to ours.

  # Fetch and dearmor the key into temporary files, and replace the keyring
  # only once both steps succeed: on a rerun, a failed download must not leave
  # an empty keyring, which would break apt update for our repo. The keyring
  # must be readable by apt (0644); mv within the directory is atomic.
  key_tmp=$(mktemp)
  keyring_tmp=$(mktemp /usr/share/keyrings/.sq.gpg.XXXXXX)
  repo_config_backup=""
  trap 'rm -f "$key_tmp" "$keyring_tmp"; restore_repo_config' EXIT
  backup_repo_config /usr/share/keyrings/sq.gpg \
    /etc/apt/preferences.d/sq /etc/apt/preferences.d/sqio \
    /etc/apt/sources.list.d/sq.list /etc/apt/sources.list.d/sq.sources
  curl -fsSL -o "$key_tmp" https://pkg.sq.io/apt/gpg.key
  gpg --dearmor < "$key_tmp" > "$keyring_tmp"
  chmod 0644 "$keyring_tmp"
  mv -f "$keyring_tmp" /usr/share/keyrings/sq.gpg

  echo "deb [signed-by=/usr/share/keyrings/sq.gpg] https://pkg.sq.io/apt/ * *" > /etc/apt/sources.list.d/sq.list

  # "apt modernize-sources" converts sq.list to sq.sources. Don't leave both, or
  # apt would also keep using the old address.
  rm -f /etc/apt/sources.list.d/sq.sources

  # The pins below also name the old address, in case something else, such as a
  # config management tool, sets it up again.

  # If Debian or Ubuntu ever has its own sqio, the higher version would win, so an
  # upgrade could replace ours. The default priority is 500. This has its own
  # file, because it must be in place before we install sqio, and the pin for sq
  # sometimes can't be written until after that.
  cat <<EOF > /etc/apt/preferences.d/sqio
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
  # Sequoia with ours. The priority is -2 because sq v0.58.1 to v0.62.0 looks for
  # "Pin-Priority: -1" in this file, which meant that Sequoia was blocked. If
  # someone goes back to one of those, its update notice must not suggest apt.
  write_pin() {
    cat <<EOF > /etc/apt/preferences.d/sq
Explanation: The package for https://sq.io is called sqio. The sq package is
Explanation: Sequoia (an OpenPGP tool), so never install it from our repo.
Package: sq
Pin: origin pkg.sq.io
Pin-Priority: -2

Package: sq
Pin: origin apt.fury.io
Pin-Priority: -2
EOF
  }

  # Tell people who had our old sq package about the new name. The notice doesn't
  # mention Sequoia, because that's better known as a version of macOS.
  print_rename_notice() {
    bold="" reset=""
    if [ -t 1 ] && [ -z "${NO_COLOR:-}" ]; then
      bold=$(printf '\033[1;33m') reset=$(printf '\033[0m')
    fi
    rule="========================================================================"
    printf "%s\n" "$bold$rule" '  NOTICE: The apt package for sq is now called "sqio"' "$rule$reset"
    cat <<'EOF'

  sq is installed, and works as before. The command is still "sq", and
  your sq config and data sources haven't changed.

  Only the name of the apt package is new. Debian and Ubuntu have their
  own package called "sq": an encryption tool that has nothing to do
  with this project (https://sq.io). apt could confuse the two, so we
  renamed ours. The other program has NOT been installed.

  From now on, use the new name with apt:

    Upgrade:  sudo apt update && sudo apt install --only-upgrade sqio
    Remove:   sudo apt remove sqio

  Don't run "apt install sq". It would replace this program with the
  unrelated encryption tool.

  More about this change: https://sq.io/docs/install/other#sqio

EOF
    printf "%s\n\n" "$bold$rule$reset"
  }

  # If our old sq is installed, keep its pin until sqio has replaced it. That pin
  # stops apt from replacing it with Sequoia, and this script could still fail.
  renamed=""
  if has_deb sq; then renamed=true; else write_pin; fi

  # Separate commands, so set -e stops with apt's error if our repo fails
  # its signature check, instead of going on to "sqio: not found".
  apt update -y

  # apt update only warns if pkg.sq.io was unreachable, so check that our repo
  # has a release of sqio. Version 0.0.1 is an empty package that reserved the
  # name before the first release, v0.63.0: installing that would remove sq.
  sqio_version=$(apt-cache madison sqio | awk -F'|' '$3 ~ /pkg\.sq\.io/ { gsub(/ /, "", $2); print $2; exit }')
  if [ -z "$sqio_version" ] || dpkg --compare-versions "$sqio_version" lt 0.63.0; then
    printf "The sqio package isn't available from https://pkg.sq.io/apt\n" >&2
    exit 1
  fi

  # Install sqio, and remove our old sq, if it's installed. Naming both in one
  # command also marks sqio as manually installed, so that apt autoremove keeps
  # it. If sqio is already installed and is newer than our repo's, such as a
  # release .deb, apt keeps it. Check for Sequoia again, because "sq-" would
  # remove it.
  fail_if_other_sq
  apt install -y sqio sq-
  write_pin
  discard_repo_config_backup

  printf "\n"
  sq version
  printf "\n"
  # Last, so that it isn't lost in apt's output.
  if [ -n "$renamed" ]; then print_rename_notice; fi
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

  repo_config_backup=""
  trap restore_repo_config EXIT
  backup_repo_config /etc/yum.repos.d/sq.repo

  # Gemfury signs the repo metadata, which repo_gpgcheck verifies. The
  # packages themselves aren't signed, so gpgcheck stays off.
  cat <<EOF > /etc/yum.repos.d/sq.repo
[sq]
name=sq
baseurl=https://pkg.sq.io/yum/
enabled=1
gpgcheck=0
repo_gpgcheck=1
gpgkey=https://pkg.sq.io/yum/gpg.key
EOF

  # Install only from our repo. Fedora's own "sq" (sequoia-sq, an OpenPGP
  # tool) would otherwise be installed if our repo is unreachable or fails
  # its signature check. Our package has no dependencies.
  # Fedora skips a repo that's unreachable, and if sq is already installed, yum
  # would then succeed: skip_if_unavailable=0 makes it fail instead.
  yum install -y --disablerepo="*" --enablerepo=sq --setopt=sq.skip_if_unavailable=0 sq
  discard_repo_config_backup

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




