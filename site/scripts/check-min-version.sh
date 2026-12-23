#!/usr/bin/env bash
# Exit 0 if version $1 is at least $2, comparing major and minor only.
# Exit 1 if it's older, and 2 for bad arguments or a version that isn't MAJOR or
# MAJOR.MINOR, optionally followed (after the minor) by a patch or pre-release suffix that
# starts with ".", "-" or "+". Each number has at most 9 digits.
# Usage: check-min-version.sh 1.4.5 1.4

set -euo pipefail

if [[ $# -ne 2 ]]; then
  echo "usage: $0 VERSION MIN_VERSION" >&2
  exit 2
fi

re='^([0-9]{1,9})(\.([0-9]{1,9})([.+-][0-9A-Za-z.+-]*)?)?$'

if ! [[ $1 =~ $re ]]; then
  echo "can't parse version: $1" >&2
  exit 2
fi
have_major=$((10#${BASH_REMATCH[1]}))
have_minor=$((10#${BASH_REMATCH[3]:-0}))

if ! [[ $2 =~ $re ]]; then
  echo "can't parse minimum version: $2" >&2
  exit 2
fi
want_major=$((10#${BASH_REMATCH[1]}))
want_minor=$((10#${BASH_REMATCH[3]:-0}))

if ((have_major != want_major)); then
  ((have_major > want_major)) && exit 0
  exit 1
fi
((have_minor >= want_minor)) && exit 0
exit 1
