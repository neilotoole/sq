#!/usr/bin/env bash
# Exit 0 if version $1 is at least $2, comparing major and minor only.
# Usage: check-min-version.sh 1.4.5 1.4

set -euo pipefail

if [[ $# -ne 2 ]]; then
  echo "usage: $0 VERSION MIN_VERSION" >&2
  exit 2
fi

IFS=. read -r have_major have_minor _ <<<"$1"
IFS=. read -r want_major want_minor _ <<<"$2"

have_major=${have_major:-0}
have_minor=${have_minor:-0}
want_major=${want_major:-0}
want_minor=${want_minor:-0}

if ((10#$have_major != 10#$want_major)); then
  ((10#$have_major > 10#$want_major))
  exit
fi
((10#$have_minor >= 10#$want_minor))
